package runtime

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SinkAgente representa a entrega efetiva ao agente final atrás do receptor dedicado.
// Deve devolver evidência atribuível à operação e à instância final (A2 / R2 #2);
// erro encapsulando ErrPreEnvio indica falha comprovadamente anterior ao agente;
// qualquer outro erro ou ausência de evidência deixa a operação em estado "incerta".
type SinkAgente interface {
	EntregarAoAgente(ctx context.Context, chaveOperacao, instanciaID, texto string) (evidencia string, err error)
}

// EstadoRecibo representa o estado durável no log local do receptor (A2 / R2 #2).
type EstadoRecibo struct {
	ChaveOperacao string `json:"chave_operacao"`
	TipoOperacao  string `json:"tipo_operacao"`
	Estado        string `json:"estado"` // pendente | entregue | incerta | falha_pre_envio
	ReciboID      string `json:"recibo_id,omitempty"`
	InstanciaID   string `json:"instancia_id"`
	Evidencia     string `json:"evidencia,omitempty"`
	Motivo        string `json:"motivo,omitempty"`
	AtualizadoEm  string `json:"atualizado_em"`
}

// RequisicaoReceptor trafega pelo canal exclusivo Unix socket do receptor da instância.
type RequisicaoReceptor struct {
	Acao                string        `json:"acao,omitempty"` // entregar (padrão) | consultar
	InstanciaReceptorID string        `json:"instancia_receptor_id"`
	VinculoInstanciaID  int64         `json:"vinculo_instancia_id,omitempty"`
	ChaveOperacao       string        `json:"chave_operacao"`
	ChavesItens         []string      `json:"chaves_itens,omitempty"` // S12: deduplicação por item/versão
	Itens               []ItemEntrega `json:"itens,omitempty"`        // S12: texto individual por item
	TipoOperacao        string        `json:"tipo_operacao"`
	Texto               string        `json:"texto"`
	TentativaID         string        `json:"tentativa_id,omitempty"` // sonda de coerência opcional com orq.tentativa_id
}

// RespostaReceptor é devolvida pelo receptor no canal exclusivo.
type RespostaReceptor struct {
	Estado    string                  `json:"estado"` // entregue | falha_pre_envio | incerta | ok
	ReciboID  string                  `json:"recibo_id,omitempty"`
	Evidencia string                  `json:"evidencia,omitempty"`
	Motivo    string                  `json:"motivo,omitempty"`
	Recibos   map[string]EstadoRecibo `json:"recibos,omitempty"` // preenchido em acao="consultar"
}

// Receptor é o servidor de canal exclusivo vinculado a uma única instância autorizada
// (worker ou coordenador). Garante:
//  1. Validação da instância no destino por canal exclusivo (A1);
//  2. Admissão durável com estado "pendente" em disco antes de liberar ao agente (A2);
//  3. Confirmação final somente após evidência atribuível à operação e à instância final,
//     recuperando recibo persistido em caso de retry sem repetir o efeito (A2 / R2 #2).
type Receptor struct {
	InstanciaID        string
	VinculoInstanciaID int64
	TentativaID        string // opcional: orq.tentativa_id esperado quando informado na sonda
	DirEstado          string
	SocketPath         string
	Sink               SinkAgente
	// SimularQuedaAntesLiberacao (só para testes): interrompe após gravar admissão "pendente"
	// e antes de entregar ao agente final (0 recebimentos -> 0 confirmações).
	SimularQuedaAntesLiberacao bool

	mu      sync.Mutex
	recibos map[string]EstadoRecibo
	ln      net.Listener
	done    chan struct{}
	connsWG sync.WaitGroup

	connsMu sync.Mutex
	ociosas map[net.Conn]struct{}

	lockFile *os.File
	sockInfo os.FileInfo
}

// GerarInstanciaID cria um identificador aleatório opaco para o receptor da instância.
func GerarInstanciaID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return "rcp-" + hex.EncodeToString(b[:])
}

// CaminhoSocketReceptor retorna o caminho do socket Unix exclusivo de uma instância.
func CaminhoSocketReceptor(dirEstado, instanciaID string) string {
	return filepath.Join(dirEstado, "receptores", instanciaID+".sock")
}

func (r *Receptor) caminhoLog() string {
	return filepath.Join(r.DirEstado, "receptores", r.InstanciaID+".recibos.json")
}

// Iniciar abre o socket Unix exclusivo (0600), carrega recibos persistidos e passa a atender.
// Toma antes um flock exclusivo não bloqueante da instância para impedir sobreposição de um
// sucessor com o mesmo ID enquanto este receptor ainda drena (B4 R6/R7).
func (r *Receptor) Iniciar() error {
	if strings.TrimSpace(r.InstanciaID) == "" {
		return errors.New("instancia_id obrigatório no receptor")
	}
	if strings.TrimSpace(r.DirEstado) == "" {
		return errors.New("dir_estado obrigatório no receptor")
	}
	if r.Sink == nil {
		return errors.New("sink obrigatório no receptor")
	}
	if r.SocketPath == "" {
		r.SocketPath = CaminhoSocketReceptor(r.DirEstado, r.InstanciaID)
	}
	if err := os.MkdirAll(filepath.Dir(r.SocketPath), 0o700); err != nil {
		return err
	}
	lockPath := r.SocketPath + ".lock"
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("abrir trava de posse do receptor %s: %w", lockPath, err)
	}
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lf.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return fmt.Errorf("receptor já ativo para instância %s (%s)", r.InstanciaID, lockPath)
		}
		return fmt.Errorf("travar posse do receptor %s: %w", lockPath, err)
	}
	r.lockFile = lf
	falhar := func(err error) error {
		r.liberarLock()
		return err
	}
	if err := r.carregarRecibos(); err != nil {
		return falhar(err)
	}
	// Somente sob posse exclusiva remove eventual socket órfão anterior.
	_ = os.Remove(r.SocketPath)
	ln, err := net.Listen("unix", r.SocketPath)
	if err != nil {
		return falhar(err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		// O caminho do socket deve permanecer no disco durante todo o dreno de Fechar().
		ul.SetUnlinkOnClose(false)
	}
	_ = os.Chmod(r.SocketPath, 0o600)
	r.sockInfo, _ = os.Lstat(r.SocketPath)
	r.ln = ln
	r.done = make(chan struct{})
	r.connsMu.Lock()
	if r.ociosas == nil {
		r.ociosas = map[net.Conn]struct{}{}
	}
	r.connsMu.Unlock()
	go r.servir()
	return nil
}

func (r *Receptor) liberarLock() {
	if r.lockFile == nil {
		return
	}
	_ = syscall.Flock(int(r.lockFile.Fd()), syscall.LOCK_UN)
	_ = r.lockFile.Close()
	r.lockFile = nil
}

// Fechar encerra o listener (preservando o caminho do socket), interrompe conexões ociosas sem
// pedido, aguarda as conexões ativas concluírem recibo e resposta JSON, remove o socket apenas
// se ainda for o mesmo inode que este receptor criou e libera o flock de posse por último
// (preservando o log de recibos) (B4 R6/R7).
func (r *Receptor) Fechar() error {
	if r.ln == nil {
		return nil
	}
	err := r.ln.Close()
	<-r.done
	r.connsMu.Lock()
	for c := range r.ociosas {
		_ = c.SetReadDeadline(time.Now())
	}
	r.connsMu.Unlock()
	r.connsWG.Wait()
	if r.sockInfo != nil {
		if cur, lerr := os.Lstat(r.SocketPath); lerr == nil && os.SameFile(cur, r.sockInfo) {
			_ = os.Remove(r.SocketPath)
		}
	}
	r.liberarLock()
	r.ln = nil
	return err
}

func (r *Receptor) servir() {
	defer close(r.done)
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		// Deadline inicial definido antes de marcar como ociosa, para que Fechar possa
		// interromper a espera do primeiro pedido sem corrida com o SetDeadline da conexão.
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		r.connsWG.Add(1)
		r.connsMu.Lock()
		if r.ociosas == nil {
			r.ociosas = map[net.Conn]struct{}{}
		}
		r.ociosas[conn] = struct{}{}
		r.connsMu.Unlock()
		go func(c net.Conn) {
			defer r.connsWG.Done()
			r.tratarConexao(c)
		}(conn)
	}
}

func (r *Receptor) removerOciosa(conn net.Conn) {
	r.connsMu.Lock()
	delete(r.ociosas, conn)
	r.connsMu.Unlock()
}

func (r *Receptor) tratarConexao(conn net.Conn) {
	defer conn.Close()
	defer r.removerOciosa(conn)
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		return
	}
	// Primeira linha recebida: a conexão deixa de ser "ociosa sem pedido" e pode drenar.
	r.removerOciosa(conn)
	var req RequisicaoReceptor
	if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
		_ = escreverJSONLinha(conn, RespostaReceptor{Estado: EntregaFalhaPre, Motivo: "requisição inválida"})
		return
	}
	resp := r.Processar(context.Background(), req)
	_ = escreverJSONLinha(conn, resp)
}

// Processar executa as 3 etapas obrigatórias: validação de instância -> admissão durável
// "pendente" (pré-liberação) -> liberação única ao agente final + confirmação final separada.
func (r *Receptor) Processar(ctx context.Context, req RequisicaoReceptor) RespostaReceptor {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Etapa 1: validação estrita da instância autorizada no canal exclusivo (A1).
	if req.InstanciaReceptorID != r.InstanciaID {
		return RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: "instancia_divergente: receptor não corresponde à instância autorizada",
		}
	}
	if r.VinculoInstanciaID > 0 && req.VinculoInstanciaID > 0 && req.VinculoInstanciaID != r.VinculoInstanciaID {
		return RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: fmt.Sprintf("vinculo_instancia_divergente: esperado %d, recebido %d", r.VinculoInstanciaID, req.VinculoInstanciaID),
		}
	}
	if strings.TrimSpace(r.TentativaID) != "" && strings.TrimSpace(req.TentativaID) != "" &&
		strings.TrimSpace(req.TentativaID) != strings.TrimSpace(r.TentativaID) {
		return RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: fmt.Sprintf("tentativa_divergente: esperado %s, recebido %s", strings.TrimSpace(r.TentativaID), strings.TrimSpace(req.TentativaID)),
		}
	}

	// S12: consulta de recibos persistidos sem executar efeito.
	if req.Acao == "consultar" {
		chaves := req.ChavesItens
		if len(chaves) == 0 && strings.TrimSpace(req.ChaveOperacao) != "" {
			chaves = []string{strings.TrimSpace(req.ChaveOperacao)}
		}
		achados := make(map[string]EstadoRecibo, len(chaves))
		for _, ch := range chaves {
			if ex, ok := r.recibos[ch]; ok {
				achados[ch] = ex
			}
		}
		return RespostaReceptor{Estado: "ok", Recibos: achados}
	}

	// Lista de chaves unitárias e mapa opcional de texto por item (S12: lotes reagrupados A+B -> A+C).
	chaves := make([]string, 0, len(req.Itens)+len(req.ChavesItens)+1)
	textoPorChave := make(map[string]string, len(req.Itens))
	for _, it := range req.Itens {
		c := strings.TrimSpace(it.Chave)
		if c == "" {
			continue
		}
		if _, dup := textoPorChave[c]; !dup {
			chaves = append(chaves, c)
		}
		textoPorChave[c] = it.Texto
	}
	if len(chaves) == 0 {
		for _, c := range req.ChavesItens {
			if c = strings.TrimSpace(c); c != "" {
				chaves = append(chaves, c)
			}
		}
	}
	if len(chaves) == 0 {
		ch := strings.TrimSpace(req.ChaveOperacao)
		if ch == "" {
			return RespostaReceptor{Estado: EntregaFalhaPre, Motivo: "chave_operacao obrigatória"}
		}
		chaves = []string{ch}
	}

	// Etapa 2: deduplicação durável por item/versão e recuperação de recibo persistido (A2 / S12).
	var pendentes []string
	var primeiroRecibo EstadoRecibo
	for _, ch := range chaves {
		if ex, ok := r.recibos[ch]; ok {
			switch ex.Estado {
			case EntregaEntregue:
				if primeiroRecibo.ReciboID == "" {
					primeiroRecibo = ex
				}
				continue
			case "pendente", EntregaIncerta:
				// Admissão pendente sem recibo ou efeito incerto: NUNCA confirma nem repete.
				return RespostaReceptor{
					Estado: EntregaIncerta,
					Motivo: "operação já admitida anteriormente sem recibo final atribuível: " + ch,
				}
			case EntregaFalhaPre:
				pendentes = append(pendentes, ch)
			}
		} else {
			pendentes = append(pendentes, ch)
		}
	}
	if len(pendentes) == 0 {
		// Todos os itens já possuem recibo final persistido: devolve sem repetir efeito!
		return RespostaReceptor{
			Estado:    EntregaEntregue,
			ReciboID:  primeiroRecibo.ReciboID,
			Evidencia: primeiroRecibo.Evidencia,
		}
	}

	// S12: se o lote foi reagrupado e trouxe texto por item, envia ao consumidor final
	// EXCLUSIVAMENTE o texto dos itens ainda não entregues (nunca reenvia req.Texto com itens já entregues).
	textoEntrega := req.Texto
	if len(textoPorChave) > 0 {
		partes := make([]string, 0, len(pendentes))
		for _, ch := range pendentes {
			partes = append(partes, textoPorChave[ch])
		}
		textoEntrega = strings.Join(partes, "\n")
	}

	// Grava admissão durável com estado "pendente" para cada item ANTES de liberar ao agente final.
	// Esta gravação NÃO confirma entrega à Central.
	agora := time.Now().UTC().Format(time.RFC3339Nano)
	for _, ch := range pendentes {
		r.recibos[ch] = EstadoRecibo{
			ChaveOperacao: ch,
			TipoOperacao:  req.TipoOperacao,
			Estado:        "pendente",
			InstanciaID:   r.InstanciaID,
			AtualizadoEm:  agora,
		}
	}
	if err := r.salvarRecibos(); err != nil {
		for _, ch := range pendentes {
			delete(r.recibos, ch)
		}
		return RespostaReceptor{Estado: EntregaFalhaPre, Motivo: "falha ao persistir admissão durável: " + err.Error()}
	}

	// Hook determinístico de teste: queda após admissão e antes da liberação ao agente.
	if r.SimularQuedaAntesLiberacao {
		return RespostaReceptor{
			Estado: EntregaIncerta,
			Motivo: "queda simulada após admissão pendente e antes da liberação ao agente final",
		}
	}

	// Etapa 3: liberação única ao agente final e confirmação final apenas com evidência atribuível.
	chaveSink := strings.Join(pendentes, "|")
	evidencia, err := r.Sink.EntregarAoAgente(ctx, chaveSink, r.InstanciaID, textoEntrega)
	if err != nil {
		estado := EntregaIncerta
		if errors.Is(err, ErrPreEnvio) {
			estado = EntregaFalhaPre
		}
		ts := time.Now().UTC().Format(time.RFC3339Nano)
		for _, ch := range pendentes {
			rec := r.recibos[ch]
			rec.Estado = estado
			rec.Motivo = err.Error()
			rec.AtualizadoEm = ts
			r.recibos[ch] = rec
		}
		_ = r.salvarRecibos()
		return RespostaReceptor{Estado: estado, Motivo: err.Error()}
	}
	if strings.TrimSpace(evidencia) == "" {
		motivo := "agente final não devolveu evidência atribuível à operação e à instância"
		ts := time.Now().UTC().Format(time.RFC3339Nano)
		for _, ch := range pendentes {
			rec := r.recibos[ch]
			rec.Estado = EntregaIncerta
			rec.Motivo = motivo
			rec.AtualizadoEm = ts
			r.recibos[ch] = rec
		}
		_ = r.salvarRecibos()
		return RespostaReceptor{Estado: EntregaIncerta, Motivo: motivo}
	}

	// Recibo final persistido por item/versão após evidência atribuível; nunca ignorar erro de disco (S12).
	reciboID := fmt.Sprintf("rec-%s-%d", r.InstanciaID, time.Now().UnixNano())
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	for _, ch := range pendentes {
		rec := r.recibos[ch]
		rec.Estado = EntregaEntregue
		rec.ReciboID = reciboID
		rec.Evidencia = evidencia
		rec.AtualizadoEm = ts
		r.recibos[ch] = rec
	}
	if err := r.salvarRecibos(); err != nil {
		return RespostaReceptor{
			Estado: EntregaIncerta,
			Motivo: "falha ao persistir recibo final em disco (sem confirmar): " + err.Error(),
		}
	}

	return RespostaReceptor{
		Estado:    EntregaEntregue,
		ReciboID:  reciboID,
		Evidencia: evidencia,
	}
}

func (r *Receptor) carregarRecibos() error {
	r.recibos = map[string]EstadoRecibo{}
	b, err := os.ReadFile(r.caminhoLog())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, &r.recibos)
}

func (r *Receptor) salvarRecibos() error {
	b, err := json.MarshalIndent(r.recibos, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.caminhoLog() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, r.caminhoLog())
}

// EnviarParaReceptor fala com o canal exclusivo de uma instância autorizada.
// Sem socket disponível, devolve ErrSemReceptor (bloqueio incondicional — A1) com orientação
// sanitizada de causa e recuperação, sem expor o caminho do socket em disco (US #180 / CA3).
func EnviarParaReceptor(ctx context.Context, socketPath string, req RequisicaoReceptor) (RespostaReceptor, error) {
	if strings.TrimSpace(socketPath) == "" {
		motivo := "receptor dedicado indisponível: canal exclusivo não configurado; prepare o receptor com `orq runtime receptor` antes de criar a onda"
		return RespostaReceptor{Estado: EntregaIndisponivel, Motivo: motivo}, fmt.Errorf("%w: %s", ErrSemReceptor, motivo)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		motivo := "receptor dedicado da instância indisponível (socket inativo); reconecte a instância original no mesmo diretório de estado ou registre novo vínculo para futuras ondas"
		return RespostaReceptor{Estado: EntregaIndisponivel, Motivo: motivo}, fmt.Errorf("%w: %s", ErrSemReceptor, motivo)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	if err := escreverJSONLinha(conn, req); err != nil {
		return RespostaReceptor{Estado: EntregaFalhaPre, Motivo: err.Error()}, fmt.Errorf("%w: %v", ErrPreEnvio, err)
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		// Conexão fechou depois de enviar o pedido ao receptor: resultado incerto!
		return RespostaReceptor{Estado: EntregaIncerta, Motivo: "resposta perdida após envio ao receptor"}, ErrEntregaIncerta
	}
	var resp RespostaReceptor
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return RespostaReceptor{Estado: EntregaIncerta, Motivo: "resposta inválida do receptor: " + err.Error()}, ErrEntregaIncerta
	}
	return resp, nil
}

// SondarReceptor faz uma sonda viva real no socket Unix exclusivo do receptor da instância
// (net.Dial com prazo de 500ms + ação leve "consultar" confirmando estado=="ok" e a mesma
// instância), para nunca aceitar um arquivo .sock morto/órfão como receptor disponível (B3 R5).
func SondarReceptor(ctx context.Context, dirEstado, instanciaID string) error {
	return SondarReceptorTentativa(ctx, dirEstado, instanciaID, "")
}

// SondarReceptorTentativa é SondarReceptor com verificação opcional de coerência de
// orq.tentativa_id quando o receptor a conhece (B3 R5).
func SondarReceptorTentativa(ctx context.Context, dirEstado, instanciaID, tentativaID string) error {
	inst := strings.TrimSpace(instanciaID)
	if inst == "" || strings.TrimSpace(dirEstado) == "" {
		return fmt.Errorf("%w: instância ou diretório de estado ausente na sonda", ErrSemReceptor)
	}
	sock := CaminhoSocketReceptor(dirEstado, inst)
	dctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(dctx, "unix", sock)
	if err != nil {
		return fmt.Errorf("%w: sonda do receptor %s: %v", ErrSemReceptor, inst, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	req := RequisicaoReceptor{
		Acao:                "consultar",
		InstanciaReceptorID: inst,
		ChaveOperacao:       "sonda",
		ChavesItens:         []string{"sonda"},
		TipoOperacao:        "sonda",
		TentativaID:         strings.TrimSpace(tentativaID),
	}
	if err := escreverJSONLinha(conn, req); err != nil {
		return fmt.Errorf("%w: sonda de %s falhou ao escrever: %v", ErrSemReceptor, inst, err)
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		return fmt.Errorf("%w: sonda de %s sem resposta do receptor", ErrSemReceptor, inst)
	}
	var resp RespostaReceptor
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return fmt.Errorf("%w: sonda de %s com resposta inválida: %v", ErrSemReceptor, inst, err)
	}
	if resp.Estado != "ok" {
		return fmt.Errorf("%w: sonda de %s recusada pelo receptor: estado=%q motivo=%q", ErrSemReceptor, inst, resp.Estado, resp.Motivo)
	}
	return nil
}

// ConsultarRecibosReceptor consulta os recibos persistidos no receptor dedicado por item/versão
// sem executar nenhum efeito no agente final (S12: reconciliação após queda).
func ConsultarRecibosReceptor(ctx context.Context, socketPath, instanciaID string, vinculoID int64, chaves []string) (map[string]EstadoRecibo, error) {
	resp, err := EnviarParaReceptor(ctx, socketPath, RequisicaoReceptor{
		Acao:                "consultar",
		InstanciaReceptorID: instanciaID,
		VinculoInstanciaID:  vinculoID,
		ChavesItens:         chaves,
	})
	if err != nil {
		return nil, err
	}
	return resp.Recibos, nil
}

func escreverJSONLinha(w net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}
