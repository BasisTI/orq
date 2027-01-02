package enriquecer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// ArquivoTravaDaemon fica no diretório de estado e garante um daemon por máquina.
const ArquivoTravaDaemon = "daemon.lock"

// Daemon roda os enriquecedores em laço e mantém os tokens de sidebar.
type Daemon struct {
	E      *Enriquecedor
	Socket string // socket do Herdr; vazio desliga a assinatura de eventos
	// Tick do Herdr e da conferência dos tokens; zero usa 5 s.
	Tick time.Duration
	// IntervaloRemoto é a cadência com que MR e Taiga são olhados (cada chave ainda respeita o
	// TTL dela); zero usa 15 s.
	IntervaloRemoto time.Duration
	// Reconexao é a espera antes de tentar o socket de novo; zero usa 5 s.
	Reconexao time.Duration
	Log       io.Writer
	// Limpeza, se não nulo, roda a cada IntervaloRemoto: a limpeza automática dos recursos da US
	// no merge. Falha dela vai para o log e não derruba o laço.
	Limpeza interface{ Ciclo(context.Context) error }
	// Pendencias, se não nulo, roda a cada Tick: importa os arquivos de pendência novos e avisa
	// o coordenador do que a pessoa respondeu. Falha dele vai para o log e não derruba o laço.
	Pendencias interface{ Ciclo(context.Context) error }
	// Specs, se não nulo, roda a cada IntervaloRemoto: confere as specs aprovadas e ainda não
	// mescladas contra a MR (só o decisoes.md pode mudar) e guarda o resultado no cache. Falha vai
	// para o log.
	Specs interface{ Ciclo(context.Context) error }
	// LeituraSpecs, se não nulo, roda a cada IntervaloRemoto: lê a spec registrada pela forja e
	// guarda o conteúdo no cache da Central (só relê quando o SHA da ref muda). Falha vai para o log.
	LeituraSpecs interface{ Ciclo(context.Context) error }
	// Nomes, se não nulo, roda a cada Tick: confere se o rótulo e o agente do pane de cada
	// coordenador têm o nome da onda aberta mais recente dele, e corrige. Falha vai para o log.
	Nomes interface{ Ciclo(context.Context) error }
	// ObservadorCI, se não nulo, roda a cada IntervaloRemoto: observa MRs assinadas com um
	// fluxo único por (forja, projeto, MR, SHA, pipeline), emite sinais antecipados sem repetir
	// após reinício e registra métricas de CI. Falha vai para o log.
	ObservadorCI interface{ Ciclo(context.Context) error }
	// Acompanhamento, se não nulo, roda a cada Tick: observa workers locais passivamente e
	// registra eventos/estados/métricas de acompanhamento (US #149). Falha vai para o log.
	Acompanhamento interface{ Ciclo(context.Context) error }
	// Wakeup, se não nulo, roda a cada Tick (logo após Acompanhamento): acorda o coordenador
	// via herdr agent prompt com retry/backoff quando entregas pendentes chegam (US #186).
	Wakeup interface{ Ciclo(context.Context) error }
	// Inatividade, se não nulo, roda a cada IntervaloRemoto: avalia inatividade das ondas
	// próprias e entrega o prompt único de destravamento ao coordenador no 1º patamar (US #194).
	Inatividade interface{ Ciclo(context.Context) error }
	// Canal, se não nulo, é a conexão que o daemon mantém aberta com o servidor: quando chega uma
	// ação, o ciclo dela roda na hora, sem esperar o tempo.
	Canal Canal
	// Pulso, se não nulo, é o heartbeat que mantém esta máquina online no servidor.
	Pulso Pulso
	// DirEstado, se não vazio, recebe a marca de envios suspensos (ArquivoSuspensao).
	DirEstado string
	// EventosDesktop, se não nulo, mantém assinatura única por canal herdr-core (hc events.subscribe),
	// reconciliando snapshot ao receber eventos ou missed (S9 / A6, separado do cursor da #149).
	EventosDesktop func(ctx context.Context, aoEvento func()) error
	// EventosDesktopCanal, se não nulo, é chamado dinamicamente com uma goroutine por canal_runtime
	// distinto das ondas/coordenadores herdr-core ativos nesta máquina (S9).
	EventosDesktopCanal func(ctx context.Context, canal string, aoEvento func()) error
	// Telemetria, se definida, acumula e reporta reinícios, erros por subsistema e latências
	// locais em modo best-effort; quando nil, Rodar cria uma instância padrão.
	Telemetria *TelemetriaDaemon
	// Versao é a versão do binário orq reportada em daemon_instancia.
	Versao string

	semEnvios atomic.Bool

	mu      sync.Mutex
	ultimos map[string]string
}

// Rodar segue até ctx acabar (SIGTERM/SIGINT no orq daemon) e, ao sair, relê o Herdr e limpa
// os tokens que publicou e ainda têm o valor do orq. Falha de fonte não derruba o laço; só um erro do servidor que não se resolve sozinho volta.
func (d *Daemon) Rodar(ctx context.Context) error {
	// Cancelar ao sair do laço por erro derruba também as goroutines auxiliares, que esperam o ctx.
	ctx, cancelar := context.WithCancel(ctx)
	defer cancelar()
	if d.Telemetria == nil {
		d.Telemetria = NovaTelemetriaDaemon(d.Versao)
	}
	if d.E != nil && d.E.Telemetria == nil {
		d.E.Telemetria = d.Telemetria
	}
	tick := valorDur(d.Tick, 5*time.Second)
	// Marca de um daemon que morreu sem sair.
	d.apagarSuspensao()
	defer d.apagarSuspensao()
	gatilho := make(chan struct{}, 1)
	sinalizar := func() {
		select {
		case gatilho <- struct{}{}:
		default:
		}
	}
	panes := make(chan []string, 1)
	erros := make(chan error, 4)
	chamar := chamados{avisos: make(chan struct{}, 1), nomes: make(chan struct{}, 1), limpeza: make(chan struct{}, 1)}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := d.remoto(ctx, sinalizar); err != nil {
			erros <- err
		}
	}()
	if d.Limpeza != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.limpeza(ctx, chamar.limpeza)
		}()
	}
	if d.Specs != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.specs(ctx, "specs", d.Specs)
		}()
	}
	if d.LeituraSpecs != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.specs(ctx, "leitura-specs", d.LeituraSpecs)
		}()
	}
	if d.Pendencias != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.pendencias(ctx, tick, chamar.avisos)
		}()
	}
	if d.Nomes != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.nomes(ctx, tick, chamar.nomes)
		}()
	}
	if d.ObservadorCI != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.specs(ctx, "ci", d.ObservadorCI)
		}()
	}
	if d.Inatividade != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.specs(ctx, "inatividade", d.Inatividade)
		}()
	}
	if d.Acompanhamento != nil || d.Wakeup != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.acompanhamento(ctx, tick)
		}()
	}
	if d.Canal != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := d.canal(ctx, chamar, sinalizar); err != nil {
				erros <- err
			}
		}()
	}
	if d.Pulso != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := d.heartbeat(ctx, 0); err != nil {
				d.Telemetria.RegistrarErro("heartbeat")
				erros <- err
			}
		}()
	}
	if d.E != nil && d.E.St != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.reportarTelemetria(ctx)
		}()
	}
	if d.Socket != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.assinatura(ctx, panes, sinalizar)
		}()
	}
	if d.EventosDesktop != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = d.EventosDesktop(ctx, sinalizar)
		}()
	}
	canaisDesktop := make(chan []string, 1)
	if d.EventosDesktopCanal != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.assinaturaDesktop(ctx, canaisDesktop, sinalizar)
		}()
	}
	d.logf("início", "orq daemon no ar (tick %s, socket %s, limpeza automática %s, pendências %s)", tick, valorOu(d.Socket, "desligado"), map[bool]string{true: "ligada", false: "desligada"}[d.Limpeza != nil], map[bool]string{true: "ligadas", false: "desligadas"}[d.Pendencias != nil])
	t := time.NewTicker(tick)
	defer t.Stop()
	var assinados []string
	var canaisAssinados []string
	enviou := false
	enviouCanais := false
	var falha error
	for falha == nil {
		eraSuspenso := d.suspenso()
		ps, err := d.ciclo(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if !Passageiro(err) {
				falha = err
				break
			}
			// O servidor ou o banco dele está ocupado ou fora do alcance, ou não aceita a
			// credencial: tenta no próximo tick.
			if !d.suspender(err) {
				d.logf("ciclo", "ciclo: %s: %s", output.AsError(err).Code, output.AsError(err).Cause)
			}
		} else {
			// Só um ciclo iniciado já em estado suspenso comprova que a credencial voltou a valer;
			// um ciclo em voo iniciado antes de outra goroutine suspender não pode desfazer a suspensão.
			if eraSuspenso {
				d.retomar()
			}
			d.logf("ciclo", "")
		}
		if d.EventosDesktopCanal != nil {
			if cs, errC := d.canaisDesktopAssinaveis(ctx); errC == nil && (!enviouCanais || !slices.Equal(cs, canaisAssinados)) {
				canaisAssinados, enviouCanais = cs, true
				select {
				case <-canaisDesktop:
				default:
				}
				canaisDesktop <- cs
			}
		}
		if ps != nil && (!enviou || !slices.Equal(ps, assinados)) {
			assinados, enviou = ps, true
			select {
			case <-panes:
			default:
			}
			panes <- ps
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-gatilho:
		case falha = <-erros:
		}
		if ctx.Err() != nil {
			break
		}
	}
	cancelar()
	wg.Wait()
	if falha != nil {
		// Inclui cliente_desatualizado: o servidor passou a falar uma API que este daemon não
		// fala. Sai (e solta a trava) em vez de ficar vivo sem poder escrever.
		d.logf("", "orq daemon sai por erro (%s): %v", output.AsError(falha).Code, falha)
	}
	// ctx já acabou: a limpeza ganha um prazo próprio.
	fim, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Relê o Herdr para limpar só o que ainda mostra o valor do orq.
	if _, err := d.E.AtualizarHerdr(fim); err != nil {
		d.logf("", "leitura do Herdr antes da limpeza: %v", err)
	}
	if r, err := d.E.LimparTokens(fim); err != nil {
		d.logf("", "limpeza dos tokens: %v", err)
	} else {
		if len(r.Limpos) > 0 {
			d.logf("", "tokens limpos ao sair: %d", len(r.Limpos))
		}
		if len(r.Erros) > 0 {
			d.logf("", "erros ao limpar os tokens: %s", strings.Join(r.Erros, "; "))
		}
		for _, a := range r.Avisos {
			d.logf("", "%s", a)
		}
		if r.Pulado != nil {
			d.logf("", "limpeza dos tokens: %s", *r.Pulado)
		}
	}
	d.logf("fim", "orq daemon encerrado")
	return falha
}

// ciclo consulta o Herdr, confere os tokens e devolve os panes a assinar (nil se o Herdr
// falhou e a lista não é confiável).
func (d *Daemon) ciclo(ctx context.Context) ([]string, error) {
	if err := d.E.St.ConferirEscrita(ctx); err != nil {
		return nil, err
	}
	r, err := d.E.AtualizarHerdr(ctx)
	if err != nil {
		return nil, err
	}
	if len(r.Erros) > 0 {
		d.Telemetria.RegistrarErro("herdr")
		d.logf("herdr", "herdr: %s: %s", r.Erros[0].Erro.Codigo, r.Erros[0].Erro.Mensagem)
		return nil, nil
	}
	d.logf("herdr", "")
	tk, err := d.E.PublicarTokens(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tk.Publicados {
		d.logf("", "token %s=%q publicado em %s %s", t.Nome, t.Valor, t.Alvo, t.AlvoID)
	}
	for _, t := range tk.Limpos {
		d.logf("", "token %s limpo em %s %s", t.Nome, t.Alvo, t.AlvoID)
	}
	d.logf("tokens", "%s", strings.Join(tk.Erros, "; "))
	d.logf("avisos", "%s", strings.Join(tk.Avisos, "; "))
	return d.panesAssinaveis(ctx)
}

// panesAssinaveis são os panes de US e de coordenador das ondas abertas que existem agora.
func (d *Daemon) panesAssinaveis(ctx context.Context) ([]string, error) {
	sessao, _, err := d.E.St.LerSessaoHerdr(ctx)
	if err != nil || sessao == nil {
		return nil, err
	}
	snap, err := d.E.St.SnapshotProprio(ctx, false)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	add := func(p *string) {
		if p == nil {
			return
		}
		if _, ok := sessao.Panes[*p]; ok {
			set[*p] = true
		}
	}
	for _, c := range snap.Coordenadores {
		add(c.PaneID)
		for _, o := range c.Ondas {
			for _, u := range o.US {
				add(u.PaneID)
			}
		}
	}
	ps := make([]string, 0, len(set))
	for p := range set {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return ps, nil
}

// remoto olha MR e Taiga a cada IntervaloRemoto; cada chave respeita o TTL. Quando algo foi
// consultado, pede um ciclo para os tokens refletirem o estado novo das MRs.
func (d *Daemon) remoto(ctx context.Context, sinalizar func()) error {
	t := time.NewTicker(valorDur(d.IntervaloRemoto, 15*time.Second))
	defer t.Stop()
	for {
		if d.suspenso() {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				continue
			}
		}
		r, err := d.E.Atualizar(ctx, Opcoes{Fontes: []string{central.FonteMR, central.FonteTaiga}})
		if err != nil && !Passageiro(err) {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if err != nil && !d.suspender(err) {
			d.logf("", "MR e Taiga: %v", err)
		}
		consultou := false
		for _, f := range []string{central.FonteMR, central.FonteTaiga} {
			rf := r.Fontes[f]
			if rf == nil {
				continue
			}
			consultou = consultou || rf.Consultadas > 0
			var es []string
			for _, e := range rf.Erros {
				es = append(es, e.Chave+": "+e.Erro.Codigo)
			}
			d.logf(f, "%s", strings.Join(es, "; "))
		}
		if consultou {
			sinalizar()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// limpeza chama a limpeza automática a cada IntervaloRemoto, ou quando o servidor chama, depois de
// um primeiro ciclo logo ao subir. Fica fora do laço das MRs para um git fetch lento não atrasar a
// consulta às forjas.
func (d *Daemon) limpeza(ctx context.Context, chamada <-chan struct{}) {
	d.repetir(ctx, valorDur(d.IntervaloRemoto, 15*time.Second), chamada, "limpeza", "limpeza automática", d.Limpeza)
}

// repetir roda o ciclo c ao subir e depois a cada intervalo ou chamada, até ctx acabar. A falha
// vai para o log e não derruba o daemon.
func (d *Daemon) repetir(ctx context.Context, intervalo time.Duration, chamada <-chan struct{}, chave, nome string, c interface{ Ciclo(context.Context) error }) {
	t := time.NewTicker(intervalo)
	defer t.Stop()
	for {
		// Sem credencial aceita, o ciclo não roda: nada a enviar, e nenhuma consulta à toa.
		if !d.suspenso() {
			if err := c.Ciclo(ctx); err != nil && ctx.Err() == nil {
				d.Telemetria.RegistrarErro(subsistemaDeChave(chave))
				if !d.suspender(err) {
					d.logf(chave, "%s: %v", nome, err)
				}
			} else if err == nil {
				d.logf(chave, "")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-chamada:
		}
	}
}

// specs chama um ciclo de spec (a conferência das aprovadas ou a leitura pela forja) a cada
// IntervaloRemoto. Fica fora do laço das MRs: a leitura das árvores na forja não atrasa a consulta
// do estado das MRs.
func (d *Daemon) specs(ctx context.Context, nome string, c interface{ Ciclo(context.Context) error }) {
	d.repetir(ctx, valorDur(d.IntervaloRemoto, 15*time.Second), nil, nome, nome, c)
}

// pendencias chama o ciclo das pendências a cada tick ou chamada. Fica fora do laço do Herdr: um
// herdr lento não atrasa a importação, nem o contrário.
func (d *Daemon) pendencias(ctx context.Context, tick time.Duration, chamada <-chan struct{}) {
	d.repetir(ctx, tick, chamada, "pendencias", "pendências", d.Pendencias)
}

// nomes chama a conferência dos nomes dos panes dos coordenadores a cada tick ou chamada.
func (d *Daemon) nomes(ctx context.Context, tick time.Duration, chamada <-chan struct{}) {
	d.repetir(ctx, tick, chamada, "nomes", "nomes dos panes", d.Nomes)
}

// assinatura mantém a assinatura de eventos do Herdr com a lista de panes mais recente. Todo
// (re)início, inclusive depois de events_lost, pede um ciclo: a leitura completa reconcilia o
// que se perdeu.
func (d *Daemon) assinatura(ctx context.Context, panes <-chan []string, sinalizar func()) {
	espera := valorDur(d.Reconexao, 5*time.Second)
	var atual []string
	select {
	case <-ctx.Done():
		return
	case atual = <-panes:
	}
	for {
		sub, cancel := context.WithCancel(ctx)
		fim := make(chan error, 1)
		ps := atual
		go func() {
			fim <- Assinar(sub, d.Socket, ps, func() {
				d.logf("socket", "")
				sinalizar()
			}, func(EventoHerdr) { sinalizar() })
		}()
		select {
		case <-ctx.Done():
			cancel()
			<-fim
			return
		case atual = <-panes:
			cancel()
			<-fim
			continue
		case err := <-fim:
			cancel()
			if errors.Is(err, ErrEventosPerdidos) {
				d.logf("", "herdr: events_lost; reassinando e reconciliando")
				continue
			}
			if err != nil {
				d.logf("socket", "assinatura de eventos: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case atual = <-panes:
		case <-time.After(espera):
		}
	}
}

func (d *Daemon) acompanhamento(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if !d.suspenso() {
			if d.Acompanhamento != nil {
				if err := d.Acompanhamento.Ciclo(ctx); err != nil && ctx.Err() == nil {
					d.Telemetria.RegistrarErro("acompanhamento")
					d.logf("acompanhamento", "acompanhamento: %v", err)
				} else if err == nil {
					d.logf("acompanhamento", "")
				}
			}
			if d.Wakeup != nil {
				if err := d.Wakeup.Ciclo(ctx); err != nil && ctx.Err() == nil {
					d.Telemetria.RegistrarErro("wakeup")
					d.logf("wakeup", "wakeup: %v", err)
				} else if err == nil {
					d.logf("wakeup", "")
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// logf escreve uma linha. Com chave, só escreve quando a mensagem muda (erro repetido a cada
// tick não enche o log) e uma mensagem vazia marca que o problema passou.
func (d *Daemon) logf(chave, format string, args ...any) {
	if d.Log == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	// Uma trava só para a tabela e para a escrita: o laço, a assinatura e a limpeza logam ao mesmo
	// tempo, e o Writer não é obrigado a aceitar escritas concorrentes.
	d.mu.Lock()
	defer d.mu.Unlock()
	if chave != "" {
		if d.ultimos == nil {
			d.ultimos = map[string]string{}
		}
		antes := d.ultimos[chave]
		d.ultimos[chave] = msg
		if msg == antes {
			return
		}
		if msg == "" {
			msg = chave + ": ok de novo"
		}
	}
	fmt.Fprintf(d.Log, "%s %s\n", time.Now().UTC().Format(time.RFC3339), msg)
}

// Passageiro diz se err é uma falha que passa sozinha ou que se resolve do lado do servidor, sem
// reiniciar o daemon: o servidor fora do alcance, sem resposta ou por atualizar, e o banco dele
// ocupado, fora do alcance ou numa versão que ele não escreve. A credencial recusada se resolve
// com um orq login, sem reiniciar, e o Keycloak fora do alcance passa.
func Passageiro(err error) bool {
	switch output.AsError(err).Code {
	case "servidor_indisponivel", "servidor_sem_resposta", "servidor_desatualizado",
		"banco_ocupado", "banco_indisponivel", "banco_somente_leitura", "versao_do_banco",
		"nao_autenticado", "provedor_indisponivel":
		return true
	}
	return false
}

func valorDur(d, padrao time.Duration) time.Duration {
	if d <= 0 {
		return padrao
	}
	return d
}

// canaisDesktopAssinaveis devolve os canais distintos (canal_runtime) de coordenadores e ondas
// herdr-core ativos nesta máquina, em ordem determinística (S9).
func (d *Daemon) canaisDesktopAssinaveis(ctx context.Context) ([]string, error) {
	snap, err := d.E.St.SnapshotProprio(ctx, false)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, c := range snap.Coordenadores {
		if c.Runtime == central.RuntimeHerdrCore {
			set[strings.TrimSpace(c.CanalRuntime)] = true
		}
		for _, o := range c.Ondas {
			if o.Runtime == central.RuntimeHerdrCore {
				set[strings.TrimSpace(o.CanalRuntime)] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for ch := range set {
		out = append(out, ch)
	}
	sort.Strings(out)
	return out, nil
}

// assinaturaDesktop mantém uma assinatura ativa (EventosDesktopCanal) por canal_runtime distinto,
// acompanhando inclusões de novas ondas/canais e cancelando canais que deixaram de estar ativos (S9).
func (d *Daemon) assinaturaDesktop(ctx context.Context, canais <-chan []string, sinalizar func()) {
	ativos := map[string]context.CancelFunc{}
	var wg sync.WaitGroup
	defer func() {
		for _, cancel := range ativos {
			cancel()
		}
		wg.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case lista := <-canais:
			desejados := map[string]bool{}
			for _, ch := range lista {
				desejados[ch] = true
				if _, ja := ativos[ch]; !ja {
					subCtx, cancel := context.WithCancel(ctx)
					ativos[ch] = cancel
					canal := ch
					wg.Add(1)
					go func() {
						defer wg.Done()
						_ = d.EventosDesktopCanal(subCtx, canal, sinalizar)
					}()
				}
			}
			for ch, cancel := range ativos {
				if !desejados[ch] {
					cancel()
					delete(ativos, ch)
				}
			}
		}
	}
}
