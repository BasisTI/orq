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
	InstanciaReceptorID string `json:"instancia_receptor_id"`
	VinculoInstanciaID  int64  `json:"vinculo_instancia_id,omitempty"`
	ChaveOperacao       string `json:"chave_operacao"`
	TipoOperacao        string `json:"tipo_operacao"`
	Texto               string `json:"texto"`
}

// RespostaReceptor é devolvida pelo receptor no canal exclusivo.
type RespostaReceptor struct {
	Estado    string `json:"estado"` // entregue | falha_pre_envio | incerta
	ReciboID  string `json:"recibo_id,omitempty"`
	Evidencia string `json:"evidencia,omitempty"`
	Motivo    string `json:"motivo,omitempty"`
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
	if err := r.carregarRecibos(); err != nil {
		return err
	}
	_ = os.Remove(r.SocketPath)
	ln, err := net.Listen("unix", r.SocketPath)
	if err != nil {
		return err
	}
	_ = os.Chmod(r.SocketPath, 0o600)
	r.ln = ln
	r.done = make(chan struct{})
	go r.servir()
	return nil
}

// Fechar encerra o listener do receptor e remove o arquivo de socket (preservando o log de recibos).
func (r *Receptor) Fechar() error {
	if r.ln == nil {
		return nil
	}
	err := r.ln.Close()
	<-r.done
	_ = os.Remove(r.SocketPath)
	return err
}

func (r *Receptor) servir() {
	defer close(r.done)
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		go r.tratarConexao(conn)
	}
}

func (r *Receptor) tratarConexao(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		return
	}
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
	chave := strings.TrimSpace(req.ChaveOperacao)
	if chave == "" {
		return RespostaReceptor{Estado: EntregaFalhaPre, Motivo: "chave_operacao obrigatória"}
	}

	// Etapa 2: deduplicação durável e recuperação de recibo persistido (A2 / R2 #2).
	if ex, ok := r.recibos[chave]; ok {
		switch ex.Estado {
		case EntregaEntregue:
			// Queda após recebimento no agente final e antes da confirmação na Central:
			// devolve o recibo persistido sem repetir o efeito no agente final!
			return RespostaReceptor{
				Estado:    EntregaEntregue,
				ReciboID:  ex.ReciboID,
				Evidencia: ex.Evidencia,
			}
		case "pendente", EntregaIncerta:
			// Admissão pendente sem recibo ou efeito incerto: NUNCA confirma nem repete.
			return RespostaReceptor{
				Estado: EntregaIncerta,
				Motivo: "operação já admitida anteriormente sem recibo final atribuível",
			}
		case EntregaFalhaPre:
			// Falha comprovadamente pré-envio pode ser retentada.
		}
	}

	// Grava admissão durável com estado "pendente" ANTES de liberar ao agente final.
	// Esta gravação NÃO confirma entrega à Central.
	admissao := EstadoRecibo{
		ChaveOperacao: chave,
		TipoOperacao:  req.TipoOperacao,
		Estado:        "pendente",
		InstanciaID:   r.InstanciaID,
		AtualizadoEm:  time.Now().UTC().Format(time.RFC3339Nano),
	}
	r.recibos[chave] = admissao
	if err := r.salvarRecibos(); err != nil {
		delete(r.recibos, chave)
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
	evidencia, err := r.Sink.EntregarAoAgente(ctx, chave, r.InstanciaID, req.Texto)
	if err != nil {
		if errors.Is(err, ErrPreEnvio) {
			admissao.Estado = EntregaFalhaPre
			admissao.Motivo = err.Error()
			admissao.AtualizadoEm = time.Now().UTC().Format(time.RFC3339Nano)
			r.recibos[chave] = admissao
			_ = r.salvarRecibos()
			return RespostaReceptor{Estado: EntregaFalhaPre, Motivo: err.Error()}
		}
		admissao.Estado = EntregaIncerta
		admissao.Motivo = err.Error()
		admissao.AtualizadoEm = time.Now().UTC().Format(time.RFC3339Nano)
		r.recibos[chave] = admissao
		_ = r.salvarRecibos()
		return RespostaReceptor{Estado: EntregaIncerta, Motivo: err.Error()}
	}
	if strings.TrimSpace(evidencia) == "" {
		admissao.Estado = EntregaIncerta
		admissao.Motivo = "agente final não devolveu evidência atribuível à operação e à instância"
		admissao.AtualizadoEm = time.Now().UTC().Format(time.RFC3339Nano)
		r.recibos[chave] = admissao
		_ = r.salvarRecibos()
		return RespostaReceptor{Estado: EntregaIncerta, Motivo: admissao.Motivo}
	}

	// Recibo final persistido após evidência atribuível.
	reciboID := fmt.Sprintf("rec-%s-%d", r.InstanciaID, time.Now().UnixNano())
	admissao.Estado = EntregaEntregue
	admissao.ReciboID = reciboID
	admissao.Evidencia = evidencia
	admissao.AtualizadoEm = time.Now().UTC().Format(time.RFC3339Nano)
	r.recibos[chave] = admissao
	_ = r.salvarRecibos()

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
// Sem socket disponível, devolve ErrSemReceptor (bloqueio incondicional — A1).
func EnviarParaReceptor(ctx context.Context, socketPath string, req RequisicaoReceptor) (RespostaReceptor, error) {
	if strings.TrimSpace(socketPath) == "" {
		return RespostaReceptor{Estado: EntregaIndisponivel, Motivo: ErrSemReceptor.Error()}, ErrSemReceptor
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return RespostaReceptor{Estado: EntregaIndisponivel, Motivo: fmt.Sprintf("%s: %v", ErrSemReceptor.Error(), err)}, ErrSemReceptor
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

func escreverJSONLinha(w net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}
