package acompanhamento

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type FonteOndas interface {
	FonteEventos
	ListarOndasAcompanhamento(context.Context, central.DescobertaOndas) (central.ConjuntoOndas, error)
	ReconciliarEntregasOnda(context.Context, central.PedidoEntregas) (central.QuadroEntregas, error)
}

type RegistroOnda struct {
	Tipo   string                          `json:"tipo"`
	Onda   central.OndaAcompanhada         `json:"onda"`
	Quadro *central.QuadroEntregas         `json:"quadro,omitempty"`
	Lote   *central.RespostaAcompanhamento `json:"lote,omitempty"`
	Codigo string                          `json:"codigo,omitempty"`
}

type ResultadoOndas struct {
	Motivo    string         `json:"motivo"`
	Registros []RegistroOnda `json:"registros"`
	Pendentes []int64        `json:"pendentes,omitempty"`
}

type OpcoesOndas struct {
	OpcoesConsumidor
	Continuo            bool
	IntervaloDescoberta time.Duration
}

type fluxo struct {
	onda        central.OndaAcompanhada
	historia    string
	desde       *int64
	reconciliar bool
	alteracao   string
	consultado  bool
	temMais     bool
	confirmando bool
	falha       string
	estado      string
	atraso      time.Duration
	proxima     time.Time
	cancelar    context.CancelFunc
	encurtar    context.CancelFunc
	cedeuVaga   bool
	substituir  *central.OndaAcompanhada
	remover     bool
	oferta      *central.RespostaAcompanhamento
}

type retorno struct {
	f          *fluxo
	lote       *central.RespostaAcompanhamento
	quadro     *central.QuadroEntregas
	erro       error
	confirmado bool
}

type descoberta struct {
	conjunto central.ConjuntoOndas
	erro     error
}

// O supervisor é o único dono da fila, dos cursores em memória e de stdout.
// Cada tarefa recebe uma cópia dos parâmetros e devolve no máximo um lote.
type supervisor struct {
	ctx          context.Context
	pai          context.Context
	pararEsperas context.CancelFunc
	fonte        FonteOndas
	opt          OpcoesOndas
	emitir       func(ResultadoOndas) error
	ativos       map[int64]*fluxo
	fila         []*fluxo
	respostas    chan retorno
	listas       chan descoberta
	grupo        sync.WaitGroup
	emVoo        int
	buscando     bool
	marco        *int64
	historia     string
	saida        ResultadoOndas
	mudou        bool
	falhaLista   string
}

func AcompanharTodas(ctx context.Context, fonte FonteOndas, opt OpcoesOndas, emitir func(ResultadoOndas) error) error {
	if opt.Coord == nil || opt.Coord.Nome == "" || emitir == nil {
		return &output.Error{Code: "uso", Cause: "coordenador e saída obrigatórios", Exit: output.ExitUsage}
	}
	if opt.Consumidor == "" {
		opt.Consumidor = "coordenador"
	}
	if opt.IntervaloDescoberta <= 0 {
		opt.IntervaloDescoberta = 2 * time.Second
	}
	if opt.LimiteTotal <= 0 || opt.LimiteTotal > 2*time.Hour {
		opt.LimiteTotal = 30 * time.Second
	}
	prazo, cancelar := context.WithTimeout(ctx, opt.LimiteTotal)
	s := supervisor{
		ctx: prazo, pararEsperas: cancelar, pai: ctx, fonte: fonte, opt: opt, emitir: emitir,
		ativos: make(map[int64]*fluxo), respostas: make(chan retorno, 8), listas: make(chan descoberta, 1),
	}
	defer func() { cancelar(); s.grupo.Wait() }()
	ticker := time.NewTicker(opt.IntervaloDescoberta)
	defer ticker.Stop()
	s.descobrir()
	for {
		if s.mudou && opt.AteMudanca && s.todosConsultados() {
			return s.finalizar("mudanca")
		}
		aguardar := s.agendar()
		select {
		case <-prazo.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return s.finalizar("limite")
		case <-ticker.C:
			s.descobrir()
		case <-aguardar:
		case d := <-s.listas:
			s.buscando = false
			if prazo.Err() != nil && d.erro != nil {
				continue
			}
			if err := s.atualizar(d); err != nil {
				return err
			}
		case r := <-s.respostas:
			// O cancelamento global da espera não é falha da onda.
			if prazo.Err() != nil && !r.confirmado && r.erro != nil {
				continue
			}
			if err := s.receber(r); err != nil {
				return err
			}
		}
	}
}

func (s *supervisor) descobrir() {
	if s.buscando {
		return
	}
	s.buscando = true
	p := central.DescobertaOndas{Consumidor: s.opt.Consumidor, Coordenador: s.opt.Coord.Nome, Marco: s.marco}
	for id := range s.ativos {
		p.Conhecidas = append(p.Conhecidas, id)
	}
	s.grupo.Go(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
		defer cancel()
		c, err := s.fonte.ListarOndasAcompanhamento(ctx, p)
		s.listas <- descoberta{c, err}
	})
}

func fatal(c string) bool {
	switch c {
	case "operacao_incompativel_versao", "servidor_desatualizado", "cliente_desatualizado", "nao_autenticado", "uso", "credencial_invalida":
		return true
	}
	return false
}

func (s *supervisor) atualizar(d descoberta) error {
	if d.erro != nil {
		c := output.AsError(d.erro).Code
		if fatal(c) {
			return d.erro
		}
		if c == s.falhaLista {
			return nil
		}
		s.falhaLista = c
		return s.registrar(RegistroOnda{Tipo: "falha_descoberta", Codigo: c})
	}
	recuperou := s.falhaLista != ""
	s.falhaLista = ""
	if recuperou {
		if err := s.registrar(RegistroOnda{Tipo: "recuperacao_descoberta"}); err != nil {
			return err
		}
	}
	visiveis := map[int64]bool{}
	mudouHistoria := s.historia != "" && s.historia != d.conjunto.Historia
	for _, o := range d.conjunto.Ondas {
		visiveis[o.ID] = true
		f := s.ativos[o.ID]
		if f == nil {
			// Uma descoberta anterior ao dreno pode ainda incluir o ID já retirado.
			if o.Encerrada && s.marco != nil && o.ID <= *s.marco {
				continue
			}
			tipo := "entrada"
			if s.marco != nil {
				tipo = "abertura"
			}
			s.admitir(o, tipo)
			continue
		}
		if f.remover || mudouHistoria || recuperou || !maps.Equal(f.onda.Ciclos, o.Ciclos) || f.onda.Encerrada != o.Encerrada || f.onda.PodeOperar != o.PodeOperar || f.onda.AutorizacaoAte != o.AutorizacaoAte || f.onda.MaquinaID != o.MaquinaID {
			s.retirar(f, &o)
		}
	}
	for id, f := range s.ativos {
		if !visiveis[id] {
			s.retirar(f, nil)
		}
	}
	// Se a nona onda chegar com todas as vagas em espera longa,
	// ceder uma vaga sem interromper paginações nem confirmações.
	if len(s.ativos) > 8 && s.emVoo == 8 && len(s.fila) > 0 {
		for _, f := range s.ativos {
			if f.encurtar != nil && !f.remover {
				f.cedeuVaga = true
				f.encurtar()
				break
			}
		}
	}
	s.marco = &d.conjunto.Marco
	s.historia = d.conjunto.Historia
	return nil
}

func (s *supervisor) admitir(o central.OndaAcompanhada, tipo string) {
	f := &fluxo{onda: o, reconciliar: true, alteracao: tipo}
	s.ativos[o.ID] = f
	s.fila = append(s.fila, f)
}

func (s *supervisor) retirar(f *fluxo, nova *central.OndaAcompanhada) {
	// Não emitir dados pendentes depois de perder visibilidade.
	s.saida.Registros = slices.DeleteFunc(s.saida.Registros, func(r RegistroOnda) bool { return r.Onda.ID == f.onda.ID })
	if f.confirmando || f.cancelar != nil {
		f.substituir = nova
		f.remover = true
		// Uma oferta já emitida precisa terminar sua confirmação antes da troca.
		if !f.confirmando {
			f.cancelar()
		}
		return
	}
	delete(s.ativos, f.onda.ID)
	if nova != nil {
		s.admitir(*nova, "alteracao")
	}
}

func (s *supervisor) todosConsultados() bool {
	for _, f := range s.ativos {
		if !f.consultado || f.remover || f.confirmando {
			return false
		}
	}
	return true
}

// Revezar no fim da fila mesmo quando há mais páginas. Nunca ocupar uma vaga no backoff.
func (s *supervisor) agendar() <-chan time.Time {
	var acordar <-chan time.Time
	var menor time.Duration
	for n := len(s.fila); n > 0 && s.emVoo < 8; n-- {
		f := s.fila[0]
		s.fila = s.fila[1:]
		if s.ativos[f.onda.ID] != f {
			continue
		}
		if d := time.Until(f.proxima); d > 0 {
			s.fila = append(s.fila, f)
			if menor == 0 || d < menor {
				menor = d
			}
			continue
		}
		espera := api.EsperaMaxima
		if !f.consultado || f.onda.Encerrada || f.reconciliar {
			espera = 50 * time.Millisecond
		} else if len(s.ativos) > 8 {
			espera = time.Second
		}
		opt := s.opt.OpcoesConsumidor
		opt.OndaID = f.onda.ID
		if !f.onda.PodeOperar || f.desde != nil {
			opt.SomenteLeitura = true
		}
		req := opt.pedido(f.historia)
		req.DesdeSeq = f.desde
		if opt.SomenteLeitura {
			req.VerificarReservas = false
			req.Exclusivo = false
		}
		ctx, cancel := context.WithCancel(s.ctx)
		f.cancelar = cancel
		s.emVoo++
		reconciliar := f.reconciliar
		consulta, fimConsulta := context.WithTimeout(ctx, espera+3*time.Second)
		if espera == api.EsperaMaxima {
			f.encurtar = fimConsulta
		}
		s.grupo.Go(func() {
			r := retorno{f: f}
			lote, err := s.fonte.EsperarAcompanhamento(consulta, opt.Coord, req, espera)
			fimConsulta()
			r.erro = err
			if err == nil {
				r.lote = &lote
				if reconciliar || lote.ReconciliacaoNecessaria {
					paginas, fimPaginas := context.WithTimeout(ctx, 10*time.Second)
					r.quadro, r.erro = s.quadro(paginas, lote)
					fimPaginas()
				}
			}
			s.respostas <- r
		})
	}
	if menor > 0 {
		acordar = time.After(menor)
	}
	return acordar
}

func (s *supervisor) quadro(ctx context.Context, l central.RespostaAcompanhamento) (*central.QuadroEntregas, error) {
	p := central.PedidoEntregas{Coordenador: s.opt.Coord.Nome, OndaID: l.OndaID}
	var q central.QuadroEntregas
	for {
		pagina, err := s.fonte.ReconciliarEntregasOnda(ctx, p)
		if err != nil {
			return nil, err
		}
		if pagina.Historia != l.GeracaoHistoria {
			return nil, &output.Error{Code: "historia_alterada", Exit: output.ExitConflict}
		}
		if p.Desde == 0 {
			q = pagina
		} else {
			q.Entregas = append(q.Entregas, pagina.Entregas...)
		}
		if pagina.Proxima == 0 {
			break
		}
		if pagina.Proxima <= p.Desde {
			return nil, fmt.Errorf("paginação de entregas não avançou")
		}
		p.Desde, p.Marco, p.Historia = pagina.Proxima, pagina.Marco, pagina.Historia
	}
	q.Proxima = 0
	return &q, nil
}

func (s *supervisor) registrar(r RegistroOnda) error {
	if s.opt.Continuo {
		return s.emitir(ResultadoOndas{Registros: []RegistroOnda{r}})
	}
	s.saida.Registros = append(s.saida.Registros, r)
	return nil
}

func (s *supervisor) falhou(f *fluxo, err error) error {
	c := output.AsError(err).Code
	if fatal(c) {
		return err
	}
	if c == central.CodigoOndaNaoEncontrada {
		s.retirar(f, nil)
		return nil
	}
	f.reconciliar = true
	f.historia = ""
	f.desde = nil
	f.atraso = min(5*time.Second, max(500*time.Millisecond, 2*f.atraso))
	f.proxima = time.Now().Add(f.atraso)
	if c == "historia_alterada" && f.atraso >= 2*time.Second {
		c = "historia_instavel"
		s.mudou = true
	} else {
		s.fila = append(s.fila, f)
	}
	if f.falha == c {
		return nil
	}
	f.falha = c
	return s.registrar(RegistroOnda{Tipo: "falha", Onda: f.onda, Codigo: c})
}

func (s *supervisor) receber(r retorno) error {
	f := r.f
	s.emVoo--
	if r.confirmado {
		f.confirmando = false
		f.oferta = nil
		if r.erro != nil {
			// A confirmação pode ter sido efetivada no servidor. Respeitar
			// o backoff e reler o cursor antes de qualquer nova oferta.
			if f.remover && f.substituir == nil {
				s.retirar(f, nil)
				if fatal(output.AsError(r.erro).Code) {
					return r.erro
				}
				return nil
			}
			if f.remover {
				f.onda = *f.substituir
				f.substituir = nil
				f.remover = false
				f.alteracao = "alteracao"
			}
			return s.falhou(f, r.erro)
		}
	} else {
		f.cancelar()
		f.cancelar = nil
		f.encurtar = nil
		if f.cedeuVaga {
			f.cedeuVaga = false
			if !f.remover && r.erro != nil && r.lote == nil && !fatal(output.AsError(r.erro).Code) {
				s.fila = append(s.fila, f)
				return nil
			}
		}
	}
	if f.remover {
		s.retirar(f, f.substituir)
		return nil
	}
	if r.confirmado {
		return s.reagendar(f, r.lote)
	}
	f.consultado = true
	if r.erro != nil {
		return s.falhou(f, r.erro)
	}
	l := r.lote
	f.temMais = l.TemMais
	f.historia = l.GeracaoHistoria
	f.reconciliar = false
	relevante := len(l.Eventos) > 0 || l.ReconciliacaoNecessaria || l.EstadoEspera != central.EsperaNormal || f.onda.Encerrada || f.alteracao == "alteracao" || f.alteracao == "abertura"
	if r.quadro != nil {
		for _, e := range r.quadro.Entregas {
			switch e.Situacao {
			case "pendente_avaliacao", "transicao_em_andamento", "incerta_conferencia":
				relevante = true
			}
		}
	}
	s.mudou = s.mudou || relevante
	tipo := "lote"
	switch {
	case f.onda.Encerrada && !l.TemMais:
		tipo = "encerramento"
	case f.falha != "":
		tipo = "recuperacao"
	case f.alteracao != "":
		tipo = f.alteracao
	case r.quadro != nil:
		tipo = "reconciliacao"
	}
	f.alteracao = ""
	f.falha = ""
	f.atraso = 0
	if len(l.Eventos) > 0 || r.quadro != nil || l.EstadoEspera != f.estado || tipo != "lote" {
		// O quadro dá a situação da entrega. Eventos do mesmo lote já trazem o UID.
		if r.quadro != nil {
			porUID := make(map[string]bool)
			for _, e := range l.Eventos {
				porUID[e.EventoUID] = true
			}
			for i, e := range r.quadro.Entregas {
				if porUID[e.UID] {
					r.quadro.Entregas[i].UID = ""
				} // seq vincula o item ao evento da onda
			}
		}
		if !s.opt.Continuo {
			s.saida.Registros = slices.DeleteFunc(s.saida.Registros, func(x RegistroOnda) bool { return x.Onda.ID == f.onda.ID })
		}
		if err := s.registrar(RegistroOnda{Tipo: tipo, Onda: f.onda, Lote: l, Quadro: r.quadro}); err != nil {
			return err
		}
	}
	f.estado = l.EstadoEspera
	if !s.opt.Continuo && len(l.Eventos) > 0 && (s.opt.SomenteLeitura || !s.opt.ConfirmarAuto || !l.Permissoes.PodeOperar) {
		return nil
	}
	if !s.opt.SomenteLeitura && s.opt.ConfirmarAuto && l.Permissoes.PodeOperar && l.OferecidoAteSeq > l.CursorConfirmado {
		f.oferta = l
		if !s.opt.Continuo {
			return nil
		}
		// Confirmação lenta ocupa somente a vaga desta onda.
		ctx, cancel := context.WithTimeout(s.pai, 2*time.Second)
		f.confirmando = true
		s.emVoo++
		s.grupo.Go(func() {
			defer cancel()
			err := s.opt.confirmar(ctx, s.fonte, *l)
			s.respostas <- retorno{f: f, lote: l, confirmado: true, erro: err}
		})
		return nil
	} else if s.opt.SomenteLeitura || !s.opt.ConfirmarAuto || !l.Permissoes.PodeOperar {
		pos := l.OferecidoAteSeq
		if f.desde != nil && !l.LacunaHistorico && len(l.Eventos) == 0 {
			pos = *f.desde
		}
		f.desde = &pos
	}
	return s.reagendar(f, l)
}

func (s *supervisor) reagendar(f *fluxo, l *central.RespostaAcompanhamento) error {
	if f.onda.Encerrada && !l.TemMais {
		delete(s.ativos, f.onda.ID)
		return nil
	}
	if !l.TemMais && len(l.Eventos) == 0 {
		f.proxima = time.Now().Add(250 * time.Millisecond)
		if l.EstadoEspera != central.EsperaNormal || l.ReconciliacaoNecessaria {
			f.proxima = time.Now().Add(time.Second)
		}
	}
	s.fila = append(s.fila, f)
	return nil
}

// O limite da espera não cancela a confirmação de dados já escritos.
func (s *supervisor) finalizar(motivo string) error {
	// Encerrar descoberta, esperas e paginações antes de escrever ou confirmar.
	// As confirmações têm prazo próprio derivado de s.pai.
	s.pararEsperas()
	s.saida.Motivo = motivo
	for id, f := range s.ativos {
		if !f.consultado || f.falha != "" || f.remover || f.temMais {
			s.saida.Pendentes = append(s.saida.Pendentes, id)
		}
	}
	slices.Sort(s.saida.Pendentes)
	if s.opt.Continuo {
		for _, id := range s.saida.Pendentes {
			if err := s.registrar(RegistroOnda{Tipo: "pendente", Onda: central.OndaAcompanhada{ID: id}}); err != nil {
				return err
			}
		}
		return nil
	}
	slices.SortStableFunc(s.saida.Registros, func(a, b RegistroOnda) int { return int(a.Onda.ID - b.Onda.ID) })
	if err := s.emitir(s.saida); err != nil {
		return err
	}
	var ids []int64
	ctx, cancel := context.WithTimeout(s.pai, 2*time.Second)
	defer cancel()
	var grupo sync.WaitGroup
	vagas := make(chan struct{}, 8)
	falhas := make(chan int64, len(s.saida.Registros))
	for _, r := range s.saida.Registros {
		if f := s.ativos[r.Onda.ID]; f != nil && f.oferta != nil && f.oferta == r.Lote {
			vagas <- struct{}{}
			grupo.Go(func() {
				defer func() { <-vagas }()
				if err := s.opt.confirmar(ctx, s.fonte, *r.Lote); err != nil {
					falhas <- r.Onda.ID
				}
			})
		}
	}
	grupo.Wait()
	close(falhas)
	for id := range falhas {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if len(ids) > 0 {
		return &output.Error{Code: "confirmacao_parcial", Cause: fmt.Sprintf("confirmação pendente nas ondas %v", ids), Recovery: "releia com o mesmo consumidor", Exit: output.ExitConflict}
	}
	return nil
}
