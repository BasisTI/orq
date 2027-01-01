package pendencias

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

// Erros que um Avisador devolve para o ciclo decidir o que fazer com o aviso.
var (
	// ErrOcupado: o coordenador existe mas não está parado (working, blocked); tenta no ciclo seguinte.
	ErrOcupado = errors.New("coordenador ocupado")
	// ErrSemCoordenador: não há agente nesse pane (ou o coordenador não tem pane registrado).
	ErrSemCoordenador = errors.New("coordenador não encontrado")
	// ErrSemAvisador: não há meio de avisar; o aviso fica devido, sem evento.
	ErrSemAvisador = errors.New("sem avisador")
	// ErrPreEnvio: falha comprovadamente anterior ao envio do prompt (ex.: herdr agent get); libera reserva (S4).
	ErrPreEnvio = errors.New("falha antes do envio")
)

// Destino é o coordenador que recebe o aviso, carregando o vínculo imutável de instância
// fixado na criação da onda (A1 / R2 #1).
type Destino struct {
	Coordenador   string
	Pane          string // pane do Herdr ou address no herdr-core
	Vinculo       *central.VinculoInstancia
	ChaveOperacao string                // chave idempotente durável da operação/lote
	ChavesItens   []string              // S12: chaves unitárias por item/versão (resiliente a reagrupamento A+B -> A+C)
	Itens         []runtime.ItemEntrega // S12: texto individual por item para não reenviar itens já entregues
}

// Roteado encaminha o aviso conforme o runtime fixado na onda:
//   - herdr-core: entrega segura exclusiva via receptor dedicado por instância (bloqueia sem receptor);
//   - herdr legado: herdr agent get + herdr agent prompt.
type Roteado struct {
	Legado    Herdr
	DirEstado string
	Desktop   *runtime.HerdrCore // opcional; se nil, instancia a partir de Legado.F e DirEstado
}

func (r Roteado) Avisar(ctx context.Context, d Destino, texto string) error {
	if d.Vinculo != nil && d.Vinculo.Runtime == central.RuntimeHerdrCore {
		hc := r.Desktop
		if hc == nil {
			hc = &runtime.HerdrCore{
				Ferramentas: r.Legado.F,
				Sessao:      d.Vinculo.CanalRuntime,
				DirEstado:   r.DirEstado,
			}
		}
		chave := strings.TrimSpace(d.ChaveOperacao)
		if chave == "" {
			chave = fmt.Sprintf("aviso:%s:%d:%s", d.Coordenador, d.Vinculo.ID, texto)
		}
		res, err := hc.Entregar(ctx, runtime.PedidoEntrega{
			ChaveOperacao: chave,
			ChavesItens:   d.ChavesItens,
			Itens:         d.Itens,
			TipoOperacao:  "aviso_pendencia",
			Vinculo:       d.Vinculo,
			Texto:         texto,
		})
		switch res.Estado {
		case runtime.EntregaEntregue:
			return nil
		case runtime.EntregaFalhaPre, runtime.EntregaIndisponivel:
			if m := strings.TrimSpace(res.Motivo); m != "" {
				return fmt.Errorf("%w: %s", ErrPreEnvio, m)
			}
			if err != nil {
				return fmt.Errorf("%w: %v", ErrPreEnvio, err)
			}
			return fmt.Errorf("%w: entrega indisponível", ErrPreEnvio)
		default:
			if m := strings.TrimSpace(res.Motivo); m != "" {
				return fmt.Errorf("%w: %s", runtime.ErrEntregaIncerta, m)
			}
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: resultado incerto", runtime.ErrEntregaIncerta)
		}
	}
	return r.Legado.Avisar(ctx, d, texto)
}

// Avisador entrega um texto de uma linha ao coordenador. O acoplamento com o Herdr fica só aqui:
// o resto do fluxo da pendência não sabe que ele existe.
type Avisador interface {
	Avisar(ctx context.Context, d Destino, texto string) error
}

// Nulo não avisa ninguém. Serve para o daemon sem Herdr e para os testes; nada é marcado como
// avisado, então o aviso sai quando houver um Avisador de verdade.
type Nulo struct{}

func (Nulo) Avisar(context.Context, Destino, string) error { return ErrSemAvisador }

// Herdr avisa pelo `herdr agent prompt`, só com o coordenador parado (idle ou done).
type Herdr struct{ F enriquecer.Ferramentas }

func (h Herdr) Avisar(ctx context.Context, d Destino, texto string) error {
	if d.Pane == "" {
		return ErrSemCoordenador
	}
	out, err := h.F.Rodar(ctx, "herdr", "agent", "get", d.Pane)
	if err != nil {
		errT := traduzirHerdr(err)
		if errors.Is(errT, ErrSemCoordenador) || errors.Is(errT, ErrOcupado) {
			return errT
		}
		return fmt.Errorf("%w: %v", ErrPreEnvio, errT)
	}
	var r struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
			} `json:"agent"`
		} `json:"result"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return fmt.Errorf("%w: herdr agent get: resposta inválida: %v", ErrPreEnvio, err)
	}
	if r.Error != nil {
		errT := traduzirCodigo(r.Error.Code, "herdr agent get")
		if errors.Is(errT, ErrSemCoordenador) || errors.Is(errT, ErrOcupado) {
			return errT
		}
		return fmt.Errorf("%w: %v", ErrPreEnvio, errT)
	}
	if s := r.Result.Agent.Status; s != "idle" && s != "done" {
		return ErrOcupado
	}
	if _, err := h.F.Rodar(ctx, "herdr", "agent", "prompt", d.Pane, texto); err != nil {
		return traduzirHerdr(err)
	}
	return nil
}

// traduzirHerdr olha o JSON de erro que o herdr escreve (no stderr, com saída 1).
func traduzirHerdr(err error) error {
	f := enriquecer.ComoFalha(err)
	for _, b := range [][]byte{f.Erro, f.Saida} {
		var e struct {
			Error *struct{ Code string } `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error != nil {
			return traduzirCodigo(e.Error.Code, "herdr")
		}
	}
	return err
}

func traduzirCodigo(code, quem string) error {
	switch code {
	case "agent_not_found":
		return ErrSemCoordenador
	case "agent_blocked", "agent_busy":
		return ErrOcupado
	}
	return fmt.Errorf("%s: %s", quem, code)
}

// Servico é o ciclo do daemon para as pendências: importa os arquivos novos e avisa o que falta.
type Servico struct {
	St  api.Central
	Imp *Importador
	Av  Avisador
	Log func(format string, args ...any)
	// DirEstado é onde os avisos entregues e ainda sem marca ficam em disco; vazio, só na memória.
	DirEstado string
	// Emissor identifica esta instância do daemon na reserva exclusiva de avisos (US #158).
	Emissor string
	// BackoffBase e BackoffMax configuram retry com backoff exponencial por coordenador quando
	// o destino está ocupado (working) ou falha antes do envio (US #186). Zero desliga o atraso.
	BackoffBase time.Duration
	BackoffMax  time.Duration
	Now         func() time.Time

	ultimoErro string
	backoff    *BackoffDestino
	// semMarca são os avisos já entregues cuja marcação ainda não passou (servidor sem escrever,
	// resposta perdida, daemon encerrado): deles só a marcação se repete, nunca o prompt. Guarda
	// também o emissor original da reserva para retomada comprovada no Herdr legado após reinício.
	semMarca map[string]string
	lido     bool
}

func (s *Servico) obterBackoff() *BackoffDestino {
	if s.BackoffBase <= 0 {
		return nil
	}
	if s.backoff == nil {
		maxDur := s.BackoffMax
		if maxDur <= 0 {
			maxDur = 30 * time.Second
		}
		s.backoff = &BackoffDestino{Base: s.BackoffBase, Max: maxDur, Now: s.Now}
	}
	return s.backoff
}

func (s *Servico) idEmissor() string {
	if strings.TrimSpace(s.Emissor) != "" {
		return strings.TrimSpace(s.Emissor)
	}
	return fmt.Sprintf("daemon-%d", os.Getpid())
}

// ArquivoEntregues guarda, no diretório de estado, os avisos entregues e ainda sem marca.
const ArquivoEntregues = "avisos-entregues.json"

// carregar lê, uma vez, os avisos que um processo anterior entregou e não conseguiu marcar.
// Aceita tanto o formato atual (mapa chave -> emissor original) quanto o legado ([]string).
func (s *Servico) carregar() {
	if s.lido {
		return
	}
	s.lido = true
	if s.semMarca == nil {
		s.semMarca = map[string]string{}
	}
	if s.DirEstado == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(s.DirEstado, ArquivoEntregues))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.logf("%s ilegível, um aviso já entregue pode se repetir: %v", ArquivoEntregues, err)
		return
	}
	var mapa map[string]string
	if errM := json.Unmarshal(b, &mapa); errM == nil && mapa != nil {
		for c, em := range mapa {
			s.semMarca[c] = strings.TrimSpace(em)
		}
		return
	}
	var chaves []string
	if errL := json.Unmarshal(b, &chaves); errL == nil {
		for _, c := range chaves {
			s.semMarca[c] = ""
		}
		return
	}
	s.logf("%s ilegível, um aviso já entregue pode se repetir: formato inválido", ArquivoEntregues)
}

// guardar grava semMarca de uma vez (arquivo temporário e rename).
func (s *Servico) guardar() {
	if s.DirEstado == "" {
		return
	}
	b, err := json.Marshal(s.semMarca)
	if err == nil {
		destino := filepath.Join(s.DirEstado, ArquivoEntregues)
		if err = os.WriteFile(destino+".tmp", b, 0o600); err == nil {
			err = os.Rename(destino+".tmp", destino)
		}
	}
	if err != nil {
		s.logf("não gravei %s, um aviso entregue pode se repetir depois de um reinício: %v", ArquivoEntregues, err)
	}
}

// entregue anota o aviso antes de tentar marcá-lo: o processo pode morrer no meio.
func (s *Servico) entregue(chave string) {
	s.semMarca[chave] = s.idEmissor()
	s.guardar()
}

// marcar recebe o resultado da marcação do aviso entregue: se passou, esquece a anotação.
func (s *Servico) marcar(chave string, err error) error {
	if err == nil {
		delete(s.semMarca, chave)
		s.guardar()
	}
	return err
}

func (s *Servico) logf(f string, a ...any) {
	if s.Log != nil {
		s.Log(f, a...)
	}
}

// Ciclo importa e avisa. Falha de um passo não impede o outro; o primeiro erro volta no fim.
func (s *Servico) Ciclo(ctx context.Context) error {
	var err1 error
	if s.Imp != nil {
		_, err1 = s.Imp.Varrer(ctx)
	}
	err2 := s.Avisar(ctx)
	return errors.Join(err1, err2)
}

// chaveLocalAviso monta a chave do recibo local em avisos-entregues.json.
func chaveLocalAviso(a central.Aviso) string {
	return fmt.Sprintf("pendencia %s %s %s %d", a.Tipo, a.Pendencia.Chave, a.Pendencia.AbertaEm, a.Pendencia.RespostaVersao)
}

func chaveDuravelDeAviso(a central.Aviso) central.ChaveAvisoEntrega {
	us := a.Pendencia.RefUS()
	efeito := central.TipoEfeitoPerguntaInicial
	if a.Tipo == central.AvisoResposta {
		if a.Pendencia.EhLote {
			efeito = central.TipoEfeitoRespostaItem
		} else {
			efeito = central.TipoEfeitoRespostaPendencia
		}
	}
	var itensVer map[string]int
	if a.Tipo == central.AvisoResposta && a.Pendencia.EhLote {
		itensVer = map[string]int{}
		for _, it := range a.Pendencia.Itens {
			if it.RespostaVersao > it.AvisadaVersao {
				itensVer[it.Codigo] = it.RespostaVersao
			}
		}
	}
	var vinculoID *int64
	if a.Vinculo != nil && a.Vinculo.ID > 0 {
		id := a.Vinculo.ID
		vinculoID = &id
	}
	return central.ChaveAvisoEntrega{
		Chave:              central.ChaveDuravelAviso(a),
		OndaID:             a.Pendencia.OndaID,
		Projeto:            us.Projeto,
		Ref:                us.Ref,
		Coordenador:        a.Coordenador,
		VinculoInstanciaID: vinculoID,
		TipoEfeito:         efeito,
		Referencia:         a.Pendencia.Chave,
		Versao:             a.Pendencia.RespostaVersao,
		TipoAviso:          a.Tipo,
		PendNumero:         a.Pendencia.Numero,
		ItensVersao:        itensVer,
	}
}

func soDigitosASCII(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// provaReciboCorrelacionado valida um EstadoRecibo retornado diretamente pelo receptor vivo da
// instância (canal exclusivo Unix socket) para uma chave unitária específica.
//   - Se o receptor emitiu o formato correlacionado (R16+), devolve-o diretamente.
//   - Se o receptor vivo for anterior à R16 (formato antigo "rec-<inst>-<tsNano>"), valida
//     integralmente o registro original (chave_operacao exata, estado=entregue, instancia_id
//     coincidente, evidência atribuível não vazia e formato antigo válido) e emite a prova
//     correlacionada vinculada a (instanciaID, vinculoID, chave) para a transição segura.
//
// Nunca aceita recibo de outra chave, instância divergente, estado != entregue ou evidência vazia.
func provaReciboCorrelacionado(rec runtime.EstadoRecibo, inst string, vinculoID int64, chave string) (string, bool) {
	inst = strings.TrimSpace(inst)
	chave = strings.TrimSpace(chave)
	recID := strings.TrimSpace(rec.ReciboID)
	if inst == "" || vinculoID <= 0 || chave == "" || recID == "" {
		return "", false
	}
	if rec.Estado != runtime.EntregaEntregue || strings.TrimSpace(rec.InstanciaID) != inst {
		return "", false
	}
	if strings.TrimSpace(rec.ChaveOperacao) != chave {
		return "", false
	}
	tag := central.TagCorrelacaoRecibo(inst, vinculoID, chave)
	if tag == "" {
		return "", false
	}
	prefNovo := "rec-" + inst + "-" + tag + "-"
	if strings.HasPrefix(recID, prefNovo) && soDigitosASCII(strings.TrimPrefix(recID, prefNovo)) {
		return recID, true
	}
	// Transição segura para receptor Desktop anterior à R16 ainda vivo: exige evidência atribuível
	// no registro original do receptor (nunca aceita ID isolado sem evidência nem chave divergente).
	if strings.TrimSpace(rec.Evidencia) == "" {
		return "", false
	}
	prefAntigo := "rec-" + inst + "-"
	if strings.HasPrefix(recID, prefAntigo) {
		sufixo := strings.TrimPrefix(recID, prefAntigo)
		if soDigitosASCII(sufixo) {
			return prefNovo + sufixo, true
		}
	}
	return "", false
}

// reconciliarIncertas busca os avisos duráveis em 'incerta' no escopo Desktop e consulta o
// receptor dedicado de cada vínculo, promovendo para 'entregue' somente com recibo válido
// e correlacionado à chave/vínculo/instância, sem reenviar texto (S12 / C8 R16 / R17).
func (s *Servico) reconciliarIncertas(ctx context.Context, emissor string) error {
	if s.DirEstado == "" {
		return nil
	}
	avisos, err := s.St.AvisosIncertosParaReconciliar(ctx)
	if err != nil {
		// Compatibilidade graciosa com servidor/cliente API < v20 (método novo): sem lista.
		if output.AsError(err).Code == "operacao_incompativel_versao" {
			return nil
		}
		return err
	}
	type grupoInc struct {
		vinculo *central.VinculoInstancia
		avisos  []central.Aviso
	}
	grupos := map[string]*grupoInc{}
	var ordem []string
	for _, a := range avisos {
		if a.Vinculo == nil || a.Vinculo.Runtime != central.RuntimeHerdrCore || strings.TrimSpace(a.Vinculo.InstanciaReceptorID) == "" {
			continue
		}
		k := fmt.Sprintf("v%d:%s", a.Vinculo.ID, a.Vinculo.InstanciaReceptorID)
		g, ok := grupos[k]
		if !ok {
			g = &grupoInc{vinculo: a.Vinculo}
			grupos[k] = g
			ordem = append(ordem, k)
		}
		g.avisos = append(g.avisos, a)
	}
	var primeiroErro error
	for _, k := range ordem {
		if ctx.Err() != nil {
			break
		}
		g := grupos[k]
		inst := g.vinculo.InstanciaReceptorID
		sock := runtime.CaminhoSocketReceptor(s.DirEstado, inst)
		// Monta o mapa de todas as chaves unitárias a consultar e a relação por aviso.
		chavesPorAviso := make([][]string, len(g.avisos))
		var todas []string
		vistas := map[string]bool{}
		for i, a := range g.avisos {
			p := chaveDuravelDeAviso(a)
			var chaves []string
			if len(p.ItensVersao) > 0 {
				for cod, ver := range p.ItensVersao {
					chaves = append(chaves, fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaItem, p.Referencia, cod, ver))
				}
			} else {
				chaves = append(chaves, p.Chave)
			}
			chavesPorAviso[i] = chaves
			for _, ch := range chaves {
				if !vistas[ch] {
					vistas[ch] = true
					todas = append(todas, ch)
				}
			}
		}
		if len(todas) == 0 {
			continue
		}
		recibos, errRec := runtime.ConsultarRecibosReceptor(ctx, sock, inst, g.vinculo.ID, todas)
		if errRec != nil {
			// Receptor fora do ar neste ciclo: mantém 'incerta' e tenta no próximo.
			continue
		}
		for i, a := range g.avisos {
			p := chaveDuravelDeAviso(a)
			if len(p.ItensVersao) > 0 {
				cods := make([]string, 0, len(p.ItensVersao))
				for cod := range p.ItensVersao {
					cods = append(cods, cod)
				}
				sort.Strings(cods)
				itensOK := map[string]int{}
				var partes []string
				var reciboIDs []string
				for _, cod := range cods {
					ver := p.ItensVersao[cod]
					ch := fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaItem, p.Referencia, cod, ver)
					rec, ok := recibos[ch]
					if !ok {
						continue
					}
					prova, okP := provaReciboCorrelacionado(rec, inst, g.vinculo.ID, ch)
					if !okP {
						continue
					}
					itensOK[cod] = ver
					partes = append(partes, fmt.Sprintf("%s:v%d", cod, ver))
					reciboIDs = append(reciboIDs, prova)
				}
				if len(itensOK) == 0 {
					continue
				}
				pConf := p
				pConf.ItensVersao = itensOK
				pConf.Chave = fmt.Sprintf("aviso:%s:%s:%s:%s", p.Coordenador, central.TipoEfeitoRespostaItem, p.Referencia, strings.Join(partes, ","))
				if errConf := s.St.ConfirmarEntregaAvisos(ctx, emissor, []central.ChaveAvisoEntrega{pConf}, central.StatusAvisoEntregue, "recibo:"+strings.Join(reciboIDs, ",")); errConf != nil {
					s.logf("reconciliação de aviso incerto %s falhou: %v", pConf.Chave, errConf)
					if primeiroErro == nil {
						primeiroErro = errConf
					}
				} else if len(itensOK) == len(p.ItensVersao) {
					chLoc := chaveLocalAviso(a)
					if _, ok := s.semMarca[chLoc]; ok {
						delete(s.semMarca, chLoc)
						s.guardar()
					}
				}
				continue
			}
			reciboID := ""
			todosOK := len(chavesPorAviso[i]) > 0
			for _, ch := range chavesPorAviso[i] {
				rec, ok := recibos[ch]
				if !ok {
					todosOK = false
					break
				}
				prova, okP := provaReciboCorrelacionado(rec, inst, g.vinculo.ID, ch)
				if !okP {
					todosOK = false
					break
				}
				if reciboID == "" {
					reciboID = prova
				}
			}
			if !todosOK || reciboID == "" {
				continue
			}
			if errConf := s.St.ConfirmarEntregaAvisos(ctx, emissor, []central.ChaveAvisoEntrega{p}, central.StatusAvisoEntregue, "recibo:"+reciboID); errConf != nil {
				s.logf("reconciliação de aviso incerto %s falhou: %v", p.Chave, errConf)
				if primeiroErro == nil {
					primeiroErro = errConf
				}
			} else {
				chLoc := chaveLocalAviso(a)
				if _, ok := s.semMarca[chLoc]; ok {
					delete(s.semMarca, chLoc)
					s.guardar()
				}
			}
		}
	}
	return primeiroErro
}

// Avisar entrega os avisos devidos (pendências e mensagens ao coordenador). Consolida em um
// único prompt por coordenador todos os avisos elegíveis no ciclo, com reserva exclusiva
// recuperável na Central antes do envio e recibo atômico local para tolerar falhas (US #158 C4).
func (s *Servico) Avisar(ctx context.Context) error {
	s.carregar()
	atendidos := map[string]bool{}
	var primeiro error
	emissor := s.idEmissor()

	// S12 / C8 R15: antes de listar/reservar novos avisos, reconciliação SOMENTE-LEITURA de
	// avisos em 'incerta' ou 'reservada' (ex.: após reinício do daemon): consulta recibos no
	// receptor dedicado e promove para 'entregue' sem jamais reenviar texto.
	if errRec := s.reconciliarIncertas(ctx, emissor); errRec != nil && primeiro == nil {
		primeiro = errRec
	}

	avisos, err := s.St.AvisosPendentes(ctx)
	if err != nil && primeiro == nil {
		primeiro = err
	}
	baseURL := ""
	if s.Imp != nil {
		baseURL = s.Imp.BaseURL
	}

	// 1. Primeiro conclui marcações pendentes de avisos já entregues (sem reenviar prompt).
	// 2. Agrupa os avisos restantes por (coordenador, vinculo_instancia_id) mantendo a ordem de aparição.
	type grupoCoord struct {
		chaveGrupo string
		coord      string
		pane       string
		vinculo    *central.VinculoInstancia
		avisos     []central.Aviso
	}
	grupos := []*grupoCoord{}
	idxGrupo := map[string]*grupoCoord{}

	for _, a := range avisos {
		if ctx.Err() != nil {
			break
		}
		chave := chaveLocalAviso(a)
		if emOrig, ok := s.semMarca[chave]; ok {
			// C8 R15/R16: confirma primeiro o registro durável aviso_entrega (usando prova de recibos
			// correlacionados no Desktop ou o emissor original da reserva preservado no registro local
			// no Herdr legado), sem descartar erros e sem marcar avisada_em antes da confirmação convergir.
			chDur := chaveDuravelDeAviso(a)
			motivoConf := ""
			if a.Vinculo != nil && a.Vinculo.Runtime == central.RuntimeHerdrCore &&
				strings.TrimSpace(a.Vinculo.InstanciaReceptorID) != "" && s.DirEstado != "" {
				inst := strings.TrimSpace(a.Vinculo.InstanciaReceptorID)
				sock := runtime.CaminhoSocketReceptor(s.DirEstado, inst)
				var chaves []string
				if len(chDur.ItensVersao) > 0 {
					cods := make([]string, 0, len(chDur.ItensVersao))
					for cod := range chDur.ItensVersao {
						cods = append(cods, cod)
					}
					sort.Strings(cods)
					for _, cod := range cods {
						chaves = append(chaves, fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", chDur.Coordenador, central.TipoEfeitoRespostaItem, chDur.Referencia, cod, chDur.ItensVersao[cod]))
					}
				} else {
					chaves = []string{chDur.Chave}
				}
				recibos, errRec := runtime.ConsultarRecibosReceptor(ctx, sock, inst, a.Vinculo.ID, chaves)
				if errRec != nil {
					if primeiro == nil {
						primeiro = errRec
					}
					continue
				}
				var reciboIDs []string
				todosOK := len(chaves) > 0
				for _, ch := range chaves {
					rec, ok := recibos[ch]
					if !ok {
						todosOK = false
						break
					}
					prova, okP := provaReciboCorrelacionado(rec, inst, a.Vinculo.ID, ch)
					if !okP {
						todosOK = false
						break
					}
					reciboIDs = append(reciboIDs, prova)
				}
				if !todosOK || len(reciboIDs) == 0 {
					// Sem recibo 'entregue' válido no receptor: não confirma nem marca avisada.
					continue
				}
				motivoConf = "recibo:" + strings.Join(reciboIDs, ",")
			}
			emConf := emissor
			if motivoConf == "" && strings.TrimSpace(emOrig) != "" {
				emConf = strings.TrimSpace(emOrig)
			}
			errConf := s.St.ConfirmarEntregaAvisos(ctx, emConf, []central.ChaveAvisoEntrega{chDur}, central.StatusAvisoEntregue, motivoConf)
			if errConf != nil {
				cod := output.AsError(errConf).Code
				// C8 R17/R18: registro legado sem emissor original (array []string anterior à R16)
				// com reserva ativa de outro emissor. Jamais se apropria da reserva nem reenvia:
				// consulta o estado por item/versão (chaves unitárias), expira somente reservas
				// vencidas (para 'incerta'), preserva reservas ainda vigentes e encerra a
				// repetição infinita exigindo resolução explícita via ConsumirAviso.
				if motivoConf == "" && strings.TrimSpace(emOrig) == "" && cod == "emissor_divergente" {
					usRef := a.Pendencia.RefUS()
					lista, errL := s.St.ListarAvisosEntrega(ctx, &usRef, "")
					if errL == nil {
						statusPor := map[string]string{}
						for _, item := range lista {
							statusPor[item.Chave] = item.Status
						}
						type unidadeAviso struct {
							cod   string
							ver   int
							chave string
						}
						var unidades []unidadeAviso
						if len(chDur.ItensVersao) > 0 {
							cods := make([]string, 0, len(chDur.ItensVersao))
							for cod := range chDur.ItensVersao {
								cods = append(cods, cod)
							}
							sort.Strings(cods)
							for _, cod := range cods {
								ver := chDur.ItensVersao[cod]
								unidades = append(unidades, unidadeAviso{
									cod:   cod,
									ver:   ver,
									chave: fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", chDur.Coordenador, central.TipoEfeitoRespostaItem, chDur.Referencia, cod, ver),
								})
							}
						} else {
							unidades = append(unidades, unidadeAviso{chave: chDur.Chave})
						}
						// Expira apenas unidades atualmente 'reservada' (nunca apropria nem insere
						// unidades ausentes/elegíveis): após o TTL a Central as torna 'incerta'.
						var expirar []unidadeAviso
						for _, u := range unidades {
							if statusPor[u.chave] == central.StatusAvisoReservada {
								expirar = append(expirar, u)
							}
						}
						if len(expirar) > 0 {
							if len(chDur.ItensVersao) > 0 && len(expirar) < len(unidades) {
								sub := map[string]int{}
								var partes []string
								for _, u := range expirar {
									sub[u.cod] = u.ver
									partes = append(partes, fmt.Sprintf("%s:v%d", u.cod, u.ver))
								}
								filtro := chDur
								filtro.ItensVersao = sub
								filtro.Chave = fmt.Sprintf("aviso:%s:%s:%s:%s", chDur.Coordenador, central.TipoEfeitoRespostaItem, chDur.Referencia, strings.Join(partes, ","))
								_, _ = s.St.ReservarAvisos(ctx, emissor, []central.ChaveAvisoEntrega{filtro})
							} else if len(chDur.ItensVersao) > 0 {
								_, _ = s.St.ReservarAvisos(ctx, emissor, []central.ChaveAvisoEntrega{chDur})
							} else {
								filtro := chDur
								for _, u := range expirar {
									filtro.Chave = u.chave
								}
								_, _ = s.St.ReservarAvisos(ctx, emissor, []central.ChaveAvisoEntrega{filtro})
							}
							if nova, errN := s.St.ListarAvisosEntrega(ctx, &usRef, ""); errN == nil {
								lista = nova
								statusPor = map[string]string{}
								for _, item := range lista {
									statusPor[item.Chave] = item.Status
								}
							}
						}
						reservadaAtiva := false
						algumaIncerta := false
						todasTerminais := true
						for _, u := range unidades {
							switch statusPor[u.chave] {
							case central.StatusAvisoReservada:
								reservadaAtiva = true
								todasTerminais = false
							case central.StatusAvisoIncerta:
								algumaIncerta = true
							case central.StatusAvisoEntregue, central.StatusAvisoConsumida:
							default:
								todasTerminais = false
							}
						}
						if reservadaAtiva {
							// Reserva de outro emissor ainda dentro do TTL: preserva e aguarda.
							if primeiro == nil {
								primeiro = errConf
							}
							continue
						}
						// Sem reserva ativa alheia: a entrada legada deixa de ser retentada.
						delete(s.semMarca, chave)
						s.guardar()
						if algumaIncerta {
							s.logf("aviso legado %s sem emissor original expirou para 'incerta' após TTL (sem reenvio); resolva explicitamente com ConsumirAviso", chDur.Chave)
							continue
						}
						if !todasTerminais {
							// Há itens ainda elegíveis (sem estado durável terminal); seguem para o fluxo normal.
							continue
						}
						if err := s.marcar(chave, s.St.MarcarAvisada(ctx, a)); err != nil && primeiro == nil {
							primeiro = err
						}
						continue
					}
				}
				// No fluxo legado (sem receptor), reserva pode não existir se já confirmada;
				// qualquer outro erro (inclusive emissor_divergente dentro do TTL ou rede) retém semMarca.
				if motivoConf != "" || (cod != "reserva_inexistente" && cod != "reserva_nao_ativa") {
					if primeiro == nil {
						primeiro = errConf
					}
					continue
				}
			}
			if err := s.marcar(chave, s.St.MarcarAvisada(ctx, a)); err != nil && primeiro == nil {
				primeiro = err
			}
			continue
		}
		chaveGrupo := a.Coordenador
		if a.Vinculo != nil && a.Vinculo.ID > 0 {
			chaveGrupo = fmt.Sprintf("%s#v%d", a.Coordenador, a.Vinculo.ID)
		}
		g, ok := idxGrupo[chaveGrupo]
		if !ok {
			pane := ""
			if a.Pane != nil {
				pane = *a.Pane
			}
			g = &grupoCoord{chaveGrupo: chaveGrupo, coord: a.Coordenador, pane: pane, vinculo: a.Vinculo}
			idxGrupo[chaveGrupo] = g
			grupos = append(grupos, g)
		}
		g.avisos = append(g.avisos, a)
	}

	bo := s.obterBackoff()
	for _, g := range grupos {
		if ctx.Err() != nil {
			break
		}
		if atendidos[g.coord] || len(g.avisos) == 0 {
			continue
		}
		if bo != nil && !bo.PodeTentar(g.coord) {
			atendidos[g.coord] = true
			continue
		}
		// Reserva exclusiva na Central antes do envio ao Herdr (evita duplicação entre dois emissores).
		pedidos := make([]central.ChaveAvisoEntrega, len(g.avisos))
		mapaAviso := make(map[string]central.Aviso, len(g.avisos))
		mapaRef := make(map[string]central.Aviso, len(g.avisos))
		for i, a := range g.avisos {
			c := chaveDuravelDeAviso(a)
			pedidos[i] = c
			mapaAviso[c.Chave] = a
			mapaRef[c.Referencia+"|"+c.TipoAviso] = a
		}
		reservadas, errRes := s.St.ReservarAvisos(ctx, emissor, pedidos)
		usandoReservaDuravel := true
		if errRes != nil {
			if output.AsError(errRes).Code == "operacao_incompativel_versao" {
				// Compatibilidade graciosa com cliente/transporte em versão < 16 (avisos avulsos).
				usandoReservaDuravel = false
				reservadas = pedidos
			} else {
				if primeiro == nil {
					primeiro = errRes
				}
				continue
			}
		}
		// S12: se algum pedido não foi reservado (ex.: reserva anterior expirou para 'incerta'),
		// consulta recibos no receptor dedicado da instância para promover confirmados sem reenviar.
		if usandoReservaDuravel && len(reservadas) < len(pedidos) && g.vinculo != nil && g.vinculo.Runtime == central.RuntimeHerdrCore && g.vinculo.InstanciaReceptorID != "" && s.DirEstado != "" {
			resSet := map[string]bool{}
			for _, r := range reservadas {
				resSet[r.Chave] = true
			}
			var naoReservados []central.ChaveAvisoEntrega
			var chavesConsulta []string
			for _, p := range pedidos {
				if resSet[p.Chave] {
					continue
				}
				naoReservados = append(naoReservados, p)
				if len(p.ItensVersao) > 0 {
					for cod, ver := range p.ItensVersao {
						chavesConsulta = append(chavesConsulta, fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaItem, p.Referencia, cod, ver))
					}
				} else {
					chavesConsulta = append(chavesConsulta, p.Chave)
				}
			}
			if len(chavesConsulta) > 0 {
				sock := runtime.CaminhoSocketReceptor(s.DirEstado, g.vinculo.InstanciaReceptorID)
				if recibos, errRec := runtime.ConsultarRecibosReceptor(ctx, sock, g.vinculo.InstanciaReceptorID, g.vinculo.ID, chavesConsulta); errRec == nil {
					for _, p := range naoReservados {
						var reciboIDs []string
						if len(p.ItensVersao) > 0 {
							cods := make([]string, 0, len(p.ItensVersao))
							for cod := range p.ItensVersao {
								cods = append(cods, cod)
							}
							sort.Strings(cods)
							todosOK := true
							for _, cod := range cods {
								ver := p.ItensVersao[cod]
								k := fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaItem, p.Referencia, cod, ver)
								rec, ok := recibos[k]
								if !ok {
									todosOK = false
									break
								}
								prova, okP := provaReciboCorrelacionado(rec, g.vinculo.InstanciaReceptorID, g.vinculo.ID, k)
								if !okP {
									todosOK = false
									break
								}
								reciboIDs = append(reciboIDs, prova)
							}
							if !todosOK {
								reciboIDs = nil
							}
						} else if rec, ok := recibos[p.Chave]; ok {
							if prova, okP := provaReciboCorrelacionado(rec, g.vinculo.InstanciaReceptorID, g.vinculo.ID, p.Chave); okP {
								reciboIDs = []string{prova}
							}
						}
						if len(reciboIDs) > 0 {
							_ = s.St.ConfirmarEntregaAvisos(ctx, emissor, []central.ChaveAvisoEntrega{p}, central.StatusAvisoEntregue, "recibo:"+strings.Join(reciboIDs, ","))
						}
					}
				}
			}
		}
		if len(reservadas) == 0 {
			continue
		}
		enviar := make([]central.Aviso, 0, len(reservadas))
		itensEntrega := make([]runtime.ItemEntrega, 0, len(reservadas))
		for _, r := range reservadas {
			var av central.Aviso
			var achou bool
			if a, ok := mapaAviso[r.Chave]; ok {
				av, achou = a, true
			} else if a, ok := mapaRef[r.Referencia+"|"+r.TipoAviso]; ok {
				av, achou = a, true
			}
			if !achou {
				continue
			}
			enviar = append(enviar, av)
			txtItem := TextoAvisoLote([]central.Aviso{av}, baseURL)
			if len(r.ItensVersao) > 0 {
				for cod, ver := range r.ItensVersao {
					k := fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", r.Coordenador, central.TipoEfeitoRespostaItem, r.Referencia, cod, ver)
					itensEntrega = append(itensEntrega, runtime.ItemEntrega{Chave: k, Texto: txtItem})
				}
			} else {
				itensEntrega = append(itensEntrega, runtime.ItemEntrega{Chave: r.Chave, Texto: txtItem})
			}
		}
		texto := TextoAvisoLote(enviar, baseURL)
		chavesLote := make([]string, 0, len(reservadas))
		chavesItens := make([]string, 0, len(reservadas))
		for _, r := range reservadas {
			chavesLote = append(chavesLote, r.Chave)
			if len(r.ItensVersao) > 0 {
				for cod, ver := range r.ItensVersao {
					chavesItens = append(chavesItens, fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", r.Coordenador, central.TipoEfeitoRespostaItem, r.Referencia, cod, ver))
				}
			} else {
				chavesItens = append(chavesItens, r.Chave)
			}
		}
		sort.Strings(chavesLote)
		sort.Strings(chavesItens)
		err := s.Av.Avisar(ctx, Destino{
			Coordenador:   g.coord,
			Pane:          g.pane,
			Vinculo:       g.vinculo,
			ChaveOperacao: strings.Join(chavesLote, "|"),
			ChavesItens:   chavesItens,
			Itens:         itensEntrega,
		}, texto)
		switch {
		case err == nil:
			s.ultimoErro = ""
			if bo != nil {
				bo.Limpar(g.coord)
			}
			atendidos[g.coord] = true
			// Grava recibo atômico local de TODO o lote (com o emissor original da reserva) antes de confirmar na Central.
			for _, a := range enviar {
				s.semMarca[chaveLocalAviso(a)] = emissor
			}
			s.guardar()
			var errConf error
			if usandoReservaDuravel {
				errConf = s.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoEntregue, "")
			} else {
				for _, a := range enviar {
					if e := s.St.MarcarAvisada(ctx, a); e != nil && errConf == nil {
						errConf = e
					}
				}
			}
			if errConf != nil {
				if primeiro == nil {
					primeiro = errConf
				}
			} else {
				for _, a := range enviar {
					delete(s.semMarca, chaveLocalAviso(a))
				}
				s.guardar()
			}
			if len(enviar) == 1 {
				s.logf("aviso %s de %s enviado a %s", enviar[0].Tipo, enviar[0].Pendencia.ID, g.coord)
			} else {
				s.logf("aviso consolidado de %d pendências enviado a %s", len(enviar), g.coord)
			}
		case errors.Is(err, ErrOcupado), errors.Is(err, ErrSemAvisador), errors.Is(err, ErrPreEnvio):
			if usandoReservaDuravel {
				_ = s.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoFalhaPreEnvio, err.Error())
			}
			if bo != nil && !errors.Is(err, ErrSemAvisador) {
				bo.RegistrarFalha(g.coord)
			}
			atendidos[g.coord] = true
		case errors.Is(err, ErrSemCoordenador):
			if usandoReservaDuravel {
				_ = s.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoFalhaPreEnvio, "agent_not_found")
			}
			if bo != nil {
				bo.RegistrarFalha(g.coord)
			}
			for _, a := range enviar {
				if err := s.St.RegistrarFalhaAviso(ctx, a, "agent_not_found"); err != nil && primeiro == nil {
					primeiro = err
				}
			}
		default:
			// Erro após possível aceite/envio incerto: registra como incerta (sem reenvio cego nem baixa silenciosa).
			if usandoReservaDuravel {
				_ = s.St.ConfirmarEntregaAvisos(ctx, emissor, reservadas, central.StatusAvisoIncerta, err.Error())
			}
			if msg := err.Error(); msg != s.ultimoErro {
				s.ultimoErro = msg
				s.logf("aviso incerto (%d pendências) a %s: %v", len(enviar), g.coord, err)
			}
			atendidos[g.coord] = true
		}
	}
	if err := s.avisarMensagens(ctx, atendidos); err != nil && primeiro == nil {
		primeiro = err
	}
	return primeiro
}

// TextoAvisoLote monta 1 único aviso seguro quando há múltiplos avisos pendentes para o mesmo
// coordenador; com apenas 1 aviso, preserva exatamente TextoAviso (avisos avulsos legítimos).
func TextoAvisoLote(avisos []central.Aviso, base string) string {
	if len(avisos) == 1 {
		return TextoAviso(avisos[0], base)
	}
	partes := make([]string, 0, len(avisos))
	for _, a := range avisos {
		p := a.Pendencia
		us := p.RefUS()
		if a.Tipo == central.AvisoAbertura {
			partes = append(partes, fmt.Sprintf("%s %s P%d aberta (%s)", us.Projeto, refs.Exibir(us.Ref), p.Numero, uma(p.Texto, 60)))
		} else {
			partes = append(partes, fmt.Sprintf("%s %s P%d respondida", us.Projeto, refs.Exibir(us.Ref), p.Numero))
		}
	}
	resumo := strings.Join(partes, "; ")
	return fmt.Sprintf("[orq] %d avisos de pendência: %s — confira com orq pend list --abertas", len(avisos), uma(resumo, 420))
}

// TextoAviso monta a linha que o coordenador recebe. O texto livre da pessoa nunca entra: o
// coordenador o lê com orq pend ver, que o mostra sem interpretar. Título de pendência e de
// opção vêm de outro agente, então saem numa linha só e sem controle.
func TextoAviso(a central.Aviso, base string) string {
	p := a.Pendencia
	us := p.RefUS()
	cab := fmt.Sprintf("[orq] %s %s pendência P%d", us.Projeto, refs.Exibir(us.Ref), p.Numero)
	if a.Tipo == central.AvisoAbertura {
		return fmt.Sprintf("%s aberta: %s — %s", cab, uma(p.Texto, 160), refs.URLPendencia(base, us.Projeto, us.Ref, p.Numero))
	}
	escolha := "sem opção"
	if a.Opcao != nil {
		escolha = fmt.Sprintf("opção %d (%s)", a.Opcao.ID, uma(a.Opcao.Titulo, 120))
	} else if p.RespostaOpcao != nil {
		escolha = fmt.Sprintf("opção %d", *p.RespostaOpcao)
	}
	return fmt.Sprintf("%s respondida: %s — leia com orq pend ver %s", cab, escolha, p.Chave)
}

// uma deixa s numa linha só, sem caractere de controle, com no máximo n runas.
func uma(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if output.UnsafeRune(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}
