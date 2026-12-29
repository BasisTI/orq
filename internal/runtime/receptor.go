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

	"github.com/BasisTI/orq/internal/central"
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

// VersaoProvaReceptor é a versão mínima da prova de identidade exigida para despacho (US #180 P2).
const VersaoProvaReceptor = 2

// Papéis válidos de um receptor dedicado.
const (
	PapelReceptorWorker      = "worker"
	PapelReceptorCoordenador = "coordenador"
)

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
	TentativaID         string        `json:"tentativa_id,omitempty"`     // obrigatório para despacho/sonda de worker (US #180 P2)
	IdInicializacao     string        `json:"id_inicializacao,omitempty"` // vincula entrega à inicialização específica do receptor
	CoreID              string        `json:"core_id,omitempty"`          // conferência física quando o receptor conhece seu terminal no hc
	PaneID              string        `json:"pane_id,omitempty"`          // conferência física do endereço do terminal no hc
	TerminalPID         int64         `json:"terminal_pid,omitempty"`     // conferência física do PID do terminal no hc
	TerminalCreatedMs   int64         `json:"terminal_created_ms,omitempty"`
}

// RespostaReceptor é devolvida pelo receptor no canal exclusivo.
type RespostaReceptor struct {
	Estado            string                  `json:"estado"` // entregue | falha_pre_envio | incerta | ok
	ReciboID          string                  `json:"recibo_id,omitempty"`
	Evidencia         string                  `json:"evidencia,omitempty"`
	Motivo            string                  `json:"motivo,omitempty"`
	Recibos           map[string]EstadoRecibo `json:"recibos,omitempty"` // preenchido em acao="consultar"
	VersaoProva       int                     `json:"versao_prova,omitempty"`
	Papel             string                  `json:"papel,omitempty"`
	TentativaID       string                  `json:"tentativa_id,omitempty"`
	IdInicializacao   string                  `json:"id_inicializacao,omitempty"`
	CoreID            string                  `json:"core_id,omitempty"`
	EnderecoHC        string                  `json:"endereco_hc,omitempty"`
	TerminalPID       int64                   `json:"terminal_pid,omitempty"`
	TerminalCreatedMs int64                   `json:"terminal_created_ms,omitempty"`
}

// ProvaReceptor encapsula a prova versionada devolvida pelo receptor na sonda (US #180 P2).
type ProvaReceptor struct {
	VersaoProva       int
	Papel             string
	TentativaID       string
	IdInicializacao   string
	CoreID            string
	EnderecoHC        string
	TerminalPID       int64
	TerminalCreatedMs int64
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
	Papel              string // worker | coordenador (vazio: worker se TentativaID != "", senão coordenador)
	TentativaID        string // obrigatório para workers; vazio para coordenadores
	CoreID             string // identidade física observada no hc (quando ativo)
	EnderecoHC         string // endereço do terminal no hc (quando ativo)
	TerminalPID        int64  // PID do terminal no hc (quando ativo)
	TerminalCreatedMs  int64  // created_ms do terminal no hc (quando ativo)
	DirEstado          string
	SocketPath         string
	Sink               SinkAgente
	// SimularQuedaAntesLiberacao (só para testes): interrompe após gravar admissão "pendente"
	// e antes de entregar ao agente final (0 recebimentos -> 0 confirmações).
	SimularQuedaAntesLiberacao bool

	idInicializacao string
	mu              sync.Mutex
	recibos         map[string]EstadoRecibo
	ln              net.Listener
	done            chan struct{}
	connsWG         sync.WaitGroup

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
	r.idInicializacao = GerarInstanciaID()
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

// ConfigurarIdentidadeTeste atualiza sob lock os metadados de identidade de um Receptor
// em memória em testes com hcfalso (onde terminal.run não executa o binário filho).
func (r *Receptor) ConfigurarIdentidadeTeste(tentativaID, coreID, enderecoHC string, pid, createdMs int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Papel = PapelReceptorWorker
	r.TentativaID = strings.TrimSpace(tentativaID)
	r.CoreID = strings.TrimSpace(coreID)
	r.EnderecoHC = strings.TrimSpace(enderecoHC)
	r.TerminalPID = pid
	r.TerminalCreatedMs = createdMs
}

func (r *Receptor) papelEfetivo() string {
	if p := strings.TrimSpace(r.Papel); p != "" {
		return p
	}
	if strings.TrimSpace(r.TentativaID) != "" {
		return PapelReceptorWorker
	}
	return PapelReceptorCoordenador
}

func (r *Receptor) preencherProva(resp RespostaReceptor) RespostaReceptor {
	resp.VersaoProva = VersaoProvaReceptor
	resp.Papel = r.papelEfetivo()
	resp.TentativaID = strings.TrimSpace(r.TentativaID)
	resp.IdInicializacao = r.idInicializacao
	resp.CoreID = strings.TrimSpace(r.CoreID)
	resp.EnderecoHC = strings.TrimSpace(r.EnderecoHC)
	resp.TerminalPID = r.TerminalPID
	resp.TerminalCreatedMs = r.TerminalCreatedMs
	return resp
}

// Processar executa as 3 etapas obrigatórias: validação de instância -> admissão durável
// "pendente" (pré-liberação) -> liberação única ao agente final + confirmação final separada.
func (r *Receptor) Processar(ctx context.Context, req RequisicaoReceptor) RespostaReceptor {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.idInicializacao == "" {
		r.idInicializacao = GerarInstanciaID()
	}

	// Etapa 1: validação estrita da instância, papel, tentativa, inicialização e identidade física (A1 / US #180 P2).
	if req.InstanciaReceptorID != r.InstanciaID {
		return r.preencherProva(RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: "instancia_divergente: receptor não corresponde à instância autorizada",
		})
	}
	if r.VinculoInstanciaID > 0 && req.VinculoInstanciaID > 0 && req.VinculoInstanciaID != r.VinculoInstanciaID {
		return r.preencherProva(RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: fmt.Sprintf("vinculo_instancia_divergente: esperado %d, recebido %d", r.VinculoInstanciaID, req.VinculoInstanciaID),
		})
	}
	if idReq := strings.TrimSpace(req.IdInicializacao); idReq != "" && idReq != r.idInicializacao {
		return r.preencherProva(RespostaReceptor{
			Estado: EntregaFalhaPre,
			Motivo: "instancia_reiniciada_divergente: receptor foi substituído entre a sonda e a entrega",
		})
	}

	papel := r.papelEfetivo()
	reqTent := strings.TrimSpace(req.TentativaID)
	meuTent := strings.TrimSpace(r.TentativaID)
	tipoOp := strings.TrimSpace(req.TipoOperacao)

	if papel == PapelReceptorCoordenador {
		// Coordenador recusa todo despacho (inclusive sem tentativa) e toda requisição com tentativa de worker.
		if tipoOp == "despacho" || reqTent != "" {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "papel_divergente: receptor de coordenador recusa despacho ou tentativa de worker",
			})
		}
	} else {
		// Worker recusa avisos de coordenador e operações desconhecidas; exige tentativa exata.
		if tipoOp == "aviso_pendencia" || tipoOp == "aviso_ci" || tipoOp == "mensagem" {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "papel_divergente: receptor de worker recusa aviso destinado a coordenador",
			})
		}
		if req.Acao != "consultar" && tipoOp != "despacho" {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("operacao_invalida: receptor de worker não aceita tipo_operacao=%q", tipoOp),
			})
		}
		if reqTent == "" || meuTent == "" || reqTent != meuTent {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("tentativa_divergente: esperado %q, recebido %q", meuTent, reqTent),
			})
		}
	}

	// US #180 R5/R6: na entrega de despacho para worker, exige identificador de inicialização
	// sondado (IdInicializacao) e prova física completa e independente dos 4 campos
	// (core_id, pane_id, terminal_pid, terminal_created_ms) presentes e idênticos nos dois lados
	// (receptor e requisição), sem exceção. Sonda, consulta de recibos e avisos preservados.
	if papel == PapelReceptorWorker && req.Acao != "consultar" {
		idReq := strings.TrimSpace(req.IdInicializacao)
		idMeu := strings.TrimSpace(r.idInicializacao)
		if idMeu == "" || idReq == "" {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "instancia_inicializacao_ausente: requisição de despacho sem id_inicializacao sondado",
			})
		}
		if idReq != idMeu {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "instancia_reiniciada_divergente: receptor foi substituído entre a sonda e a entrega",
			})
		}
		cMeu, cReq := strings.TrimSpace(r.CoreID), strings.TrimSpace(req.CoreID)
		pMeu, pReq := strings.TrimSpace(r.EnderecoHC), strings.TrimSpace(req.PaneID)
		if cMeu == "" || pMeu == "" || r.TerminalPID <= 0 || r.TerminalCreatedMs <= 0 {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "prova_fisica_incompleta: receptor de worker sem identidade física completa (core_id/pane/pid/created_ms)",
			})
		}
		if cReq == "" || pReq == "" || req.TerminalPID <= 0 || req.TerminalCreatedMs <= 0 {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "prova_fisica_incompleta: requisição de despacho sem identidade física completa",
			})
		}
		if cReq != cMeu {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("core_id_divergente: esperado %s, recebido %s", cMeu, cReq),
			})
		}
		if pReq != pMeu {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("pane_divergente: esperado %s, recebido %s", pMeu, pReq),
			})
		}
		if req.TerminalPID != r.TerminalPID {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("terminal_pid_divergente: esperado %d, recebido %d", r.TerminalPID, req.TerminalPID),
			})
		}
		if req.TerminalCreatedMs != r.TerminalCreatedMs {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "terminal_created_ms_divergente",
			})
		}
	} else {
		// Conferência física opcional para consultas ou coordenador quando informados.
		if cReq := strings.TrimSpace(req.CoreID); cReq != "" && strings.TrimSpace(r.CoreID) != "" && cReq != strings.TrimSpace(r.CoreID) {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("core_id_divergente: esperado %s, recebido %s", r.CoreID, cReq),
			})
		}
		if pReq := strings.TrimSpace(req.PaneID); pReq != "" && strings.TrimSpace(r.EnderecoHC) != "" && pReq != strings.TrimSpace(r.EnderecoHC) {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("pane_divergente: esperado %s, recebido %s", r.EnderecoHC, pReq),
			})
		}
		if req.TerminalPID > 0 && r.TerminalPID > 0 && req.TerminalPID != r.TerminalPID {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: fmt.Sprintf("terminal_pid_divergente: esperado %d, recebido %d", r.TerminalPID, req.TerminalPID),
			})
		}
		if req.TerminalCreatedMs > 0 && r.TerminalCreatedMs > 0 && req.TerminalCreatedMs != r.TerminalCreatedMs {
			return r.preencherProva(RespostaReceptor{
				Estado: EntregaFalhaPre,
				Motivo: "terminal_created_ms_divergente",
			})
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
		return r.preencherProva(RespostaReceptor{Estado: "ok", Recibos: achados})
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
		return r.preencherProva(RespostaReceptor{
			Estado:    EntregaEntregue,
			ReciboID:  primeiroRecibo.ReciboID,
			Evidencia: primeiroRecibo.Evidencia,
		})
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
	// Cada chave unitária recebe seu próprio ReciboID correlacionado à instância, ao vínculo e à chave (C8 R16).
	tsNano := time.Now().UnixNano()
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	primeiroReciboID := ""
	for _, ch := range pendentes {
		reciboID := fmt.Sprintf("rec-%s-%d", r.InstanciaID, tsNano)
		if tag := central.TagCorrelacaoRecibo(r.InstanciaID, r.VinculoInstanciaID, ch); tag != "" {
			reciboID = fmt.Sprintf("rec-%s-%s-%d", r.InstanciaID, tag, tsNano)
		}
		if primeiroReciboID == "" {
			primeiroReciboID = reciboID
		}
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

	return r.preencherProva(RespostaReceptor{
		Estado:    EntregaEntregue,
		ReciboID:  primeiroReciboID,
		Evidencia: evidencia,
	})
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

// SondarReceptorTentativa é SondarReceptor com verificação de coerência de
// orq.tentativa_id e prova versionada (B3 R5 / US #180 P2).
func SondarReceptorTentativa(ctx context.Context, dirEstado, instanciaID, tentativaID string) error {
	_, err := SondarReceptorProva(ctx, dirEstado, instanciaID, tentativaID)
	return err
}

// SondarReceptorProva executa sonda viva no socket exclusivo do receptor e devolve a prova
// versionada emitida pelo próprio processo receptor (US #180 P2).
func SondarReceptorProva(ctx context.Context, dirEstado, instanciaID, tentativaID string) (ProvaReceptor, error) {
	inst := strings.TrimSpace(instanciaID)
	if inst == "" || strings.TrimSpace(dirEstado) == "" {
		return ProvaReceptor{}, fmt.Errorf("%w: instância ou diretório de estado ausente na sonda", ErrSemReceptor)
	}
	sock := CaminhoSocketReceptor(dirEstado, inst)
	dctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(dctx, "unix", sock)
	if err != nil {
		return ProvaReceptor{}, fmt.Errorf("%w: sonda do receptor indisponível", ErrSemReceptor)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	tent := strings.TrimSpace(tentativaID)
	req := RequisicaoReceptor{
		Acao:                "consultar",
		InstanciaReceptorID: inst,
		ChaveOperacao:       "sonda",
		ChavesItens:         []string{"sonda"},
		TipoOperacao:        "sonda",
		TentativaID:         tent,
	}
	if err := escreverJSONLinha(conn, req); err != nil {
		return ProvaReceptor{}, fmt.Errorf("%w: sonda de %s falhou ao escrever: %v", ErrSemReceptor, inst, err)
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		return ProvaReceptor{}, fmt.Errorf("%w: sonda de %s sem resposta do receptor", ErrSemReceptor, inst)
	}
	var resp RespostaReceptor
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return ProvaReceptor{}, fmt.Errorf("%w: sonda de %s com resposta inválida: %v", ErrSemReceptor, inst, err)
	}
	if resp.Estado != "ok" {
		return ProvaReceptor{}, fmt.Errorf("%w: sonda de %s recusada pelo receptor: estado=%q motivo=%q", ErrSemReceptor, inst, resp.Estado, resp.Motivo)
	}
	if tent != "" {
		if resp.VersaoProva < VersaoProvaReceptor {
			return ProvaReceptor{}, fmt.Errorf("%w: receptor %s sem prova versionada compatível (versao=%d < %d)", ErrInstanciaDiverge, inst, resp.VersaoProva, VersaoProvaReceptor)
		}
		if resp.Papel != PapelReceptorWorker || strings.TrimSpace(resp.TentativaID) != tent || strings.TrimSpace(resp.IdInicializacao) == "" {
			return ProvaReceptor{}, fmt.Errorf("%w: prova do receptor %s incompatível (papel=%q tentativa=%q)", ErrInstanciaDiverge, inst, resp.Papel, resp.TentativaID)
		}
	}
	return ProvaReceptor{
		VersaoProva:       resp.VersaoProva,
		Papel:             resp.Papel,
		TentativaID:       strings.TrimSpace(resp.TentativaID),
		IdInicializacao:   strings.TrimSpace(resp.IdInicializacao),
		CoreID:            strings.TrimSpace(resp.CoreID),
		EnderecoHC:        strings.TrimSpace(resp.EnderecoHC),
		TerminalPID:       resp.TerminalPID,
		TerminalCreatedMs: resp.TerminalCreatedMs,
	}, nil
}

// ConsultarRecibosReceptor consulta os recibos persistidos no receptor dedicado por item/versão
// sem executar nenhum efeito no agente final (S12: reconciliação após queda).
func ConsultarRecibosReceptor(ctx context.Context, socketPath, instanciaID string, vinculoID int64, chaves []string) (map[string]EstadoRecibo, error) {
	return ConsultarRecibosReceptorTentativa(ctx, socketPath, instanciaID, vinculoID, "", chaves)
}

// ConsultarRecibosReceptorTentativa consulta recibos de um receptor de worker informando sua tentativa_id.
func ConsultarRecibosReceptorTentativa(ctx context.Context, socketPath, instanciaID string, vinculoID int64, tentativaID string, chaves []string) (map[string]EstadoRecibo, error) {
	resp, err := EnviarParaReceptor(ctx, socketPath, RequisicaoReceptor{
		Acao:                "consultar",
		InstanciaReceptorID: instanciaID,
		VinculoInstanciaID:  vinculoID,
		TentativaID:         strings.TrimSpace(tentativaID),
		ChavesItens:         chaves,
	})
	if err != nil {
		return nil, err
	}
	if resp.Estado != "ok" {
		return nil, fmt.Errorf("%w: consulta de recibos recusada: %s", ErrInstanciaDiverge, resp.Motivo)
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
