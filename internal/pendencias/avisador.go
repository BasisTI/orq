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

// Destino é o coordenador que recebe o aviso.
type Destino struct {
	Coordenador string
	Pane        string // pane do Herdr; vazio se o coordenador não tem pane registrado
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
	// resposta perdida, daemon encerrado): deles só a marcação se repete, nunca o prompt. Fica
	// também em DirEstado, para valer depois de um reinício.
	semMarca map[string]bool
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
func (s *Servico) carregar() {
	if s.lido {
		return
	}
	s.lido = true
	if s.semMarca == nil {
		s.semMarca = map[string]bool{}
	}
	if s.DirEstado == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(s.DirEstado, ArquivoEntregues))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var chaves []string
	if err == nil {
		err = json.Unmarshal(b, &chaves)
	}
	if err != nil {
		s.logf("%s ilegível, um aviso já entregue pode se repetir: %v", ArquivoEntregues, err)
		return
	}
	for _, c := range chaves {
		s.semMarca[c] = true
	}
}

// guardar grava semMarca de uma vez (arquivo temporário e rename).
func (s *Servico) guardar() {
	if s.DirEstado == "" {
		return
	}
	chaves := make([]string, 0, len(s.semMarca))
	for c := range s.semMarca {
		chaves = append(chaves, c)
	}
	sort.Strings(chaves)
	b, err := json.Marshal(chaves)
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
	s.semMarca[chave] = true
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
	return central.ChaveAvisoEntrega{
		Chave:       central.ChaveDuravelAviso(a),
		OndaID:      a.Pendencia.OndaID,
		Projeto:     us.Projeto,
		Ref:         us.Ref,
		Coordenador: a.Coordenador,
		TipoEfeito:  efeito,
		Referencia:  a.Pendencia.Chave,
		Versao:      a.Pendencia.RespostaVersao,
		TipoAviso:   a.Tipo,
		PendNumero:  a.Pendencia.Numero,
		ItensVersao: itensVer,
	}
}

// Avisar entrega os avisos devidos (pendências e mensagens ao coordenador). Consolida em um
// único prompt por coordenador todos os avisos elegíveis no ciclo, com reserva exclusiva
// recuperável na Central antes do envio e recibo atômico local para tolerar falhas (US #158 C4).
func (s *Servico) Avisar(ctx context.Context) error {
	s.carregar()
	atendidos := map[string]bool{}
	var primeiro error
	avisos, err := s.St.AvisosPendentes(ctx)
	if err != nil {
		primeiro = err
	}
	baseURL := ""
	if s.Imp != nil {
		baseURL = s.Imp.BaseURL
	}
	emissor := s.idEmissor()

	// 1. Primeiro conclui marcações pendentes de avisos já entregues (sem reenviar prompt).
	// 2. Agrupa os avisos restantes por coordenador mantendo a ordem de aparição.
	type grupoCoord struct {
		coord  string
		pane   string
		avisos []central.Aviso
	}
	grupos := []*grupoCoord{}
	idxGrupo := map[string]*grupoCoord{}

	for _, a := range avisos {
		if ctx.Err() != nil {
			break
		}
		chave := chaveLocalAviso(a)
		if s.semMarca[chave] {
			if err := s.marcar(chave, s.St.MarcarAvisada(ctx, a)); err != nil && primeiro == nil {
				primeiro = err
			} else if err == nil {
				_ = s.St.ConfirmarEntregaAvisos(ctx, emissor, []central.ChaveAvisoEntrega{chaveDuravelDeAviso(a)}, central.StatusAvisoEntregue, "")
			}
			continue
		}
		g, ok := idxGrupo[a.Coordenador]
		if !ok {
			pane := ""
			if a.Pane != nil {
				pane = *a.Pane
			}
			g = &grupoCoord{coord: a.Coordenador, pane: pane}
			idxGrupo[a.Coordenador] = g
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
		if len(reservadas) == 0 {
			continue
		}
		enviar := make([]central.Aviso, 0, len(reservadas))
		for _, r := range reservadas {
			if a, ok := mapaAviso[r.Chave]; ok {
				enviar = append(enviar, a)
			} else if a, ok := mapaRef[r.Referencia+"|"+r.TipoAviso]; ok {
				enviar = append(enviar, a)
			}
		}
		texto := TextoAvisoLote(enviar, baseURL)
		err := s.Av.Avisar(ctx, Destino{Coordenador: g.coord, Pane: g.pane}, texto)
		switch {
		case err == nil:
			s.ultimoErro = ""
			if bo != nil {
				bo.Limpar(g.coord)
			}
			atendidos[g.coord] = true
			// Grava recibo atômico local de TODO o lote antes de confirmar na Central.
			for _, a := range enviar {
				s.semMarca[chaveLocalAviso(a)] = true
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
