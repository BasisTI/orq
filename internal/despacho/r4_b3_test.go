package despacho_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/despacho"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

type sinkR4B3 struct {
	mu       sync.Mutex
	recebido []string
}

func (s *sinkR4B3) EntregarAoAgente(_ context.Context, chave, inst, texto string) (string, error) {
	s.mu.Lock()
	s.recebido = append(s.recebido, texto)
	s.mu.Unlock()
	return fmt.Sprintf("evid:%s:%s", inst, chave), nil
}

func (s *sinkR4B3) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.recebido)
}

func (s *sinkR4B3) ultimo() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recebido) == 0 {
		return ""
	}
	return s.recebido[len(s.recebido)-1]
}

type cenarioR4Desktop struct {
	ctx       context.Context
	st        *central.Store
	coord     central.Coordenador
	onda      central.Onda
	us        refs.US
	raizes    limpeza.Raizes
	dirEstado string
	srv       *hcfalso.Servidor
	hc        *runtime.HerdrCore
	instID    string
	receptor  *runtime.Receptor
	sink      *sinkR4B3
	sha       string
	opts      despacho.OpcoesExecutar
}

func novoCenarioR4Desktop(t *testing.T, agente string) *cenarioR4Desktop {
	t.Helper()
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-r4-b3", Hostname: "m-r4-b3"}),
		central.VersaoAPIDesktop,
	)
	instID := runtime.GerarInstanciaID()
	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-r4", Pane: "t7", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-r4",
		InstanciaReceptorID: instID, InstanciaFingerprint: `{"pid":10}`,
	})
	if err != nil {
		t.Fatalf("RegistrarCoord: %v", err)
	}
	u := refs.US{Projeto: "orq", Ref: 148}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{
		Nome: "onda-r4-b3", Titulo: "Onda R4 B3", Ate: "mr-pronta", US: []refs.US{u},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	dir, err := os.MkdirTemp("/tmp", "rcp-r4-b3-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	srv := hcfalso.Novo("core-r4")
	srv.RunStatus = "idle"
	srv.RunReported = true
	srv.RunTela = "model: gpt-6.3-astra"
	hc := srv.Adaptador("qa", dir)
	sink := &sinkR4B3{}
	rcp := &runtime.Receptor{
		InstanciaID: instID, Papel: runtime.PapelReceptorWorker, CoreID: "core-r4", DirEstado: dir, Sink: sink,
	}
	if err := rcp.Iniciar(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rcp.Fechar() })
	srv.OnRun = func(tm *hcfalso.Terminal) {
		if tm.Labels["orq.receptor_id"] == instID {
			rcp.ConfigurarIdentidadeTeste(tm.Labels["orq.tentativa_id"], "core-r4", tm.Address, tm.PID, tm.CreatedMs)
		}
	}
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	wtDir := filepath.Join(tmp, "wt")
	sha := strings.Repeat("b", 40)
	raizes := limpeza.Raizes{Trabalho: filepath.Join(tmp, "trabalho"), Tmp: filepath.Join(tmp, "tmp")}
	contrato := contratoPadrao(u, "implementacao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"})
	opts := despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, OndaNome: "onda-r4-b3", Rodada: 1, Papel: "implementacao",
		Tentativa: 1, VersaoEntrega: 1, SHA: sha, Contrato: contrato,
		TitularExecucao: "fixo-r4-b3", TTLReserva: 5 * time.Minute,
		RepoDir: repoDir, WorktreeDir: wtDir, Branch: "TG-148",
		WorkspaceID: "core-r4", AgenteNome: agente, PromptTexto: "instrucao-r4-integrada",
		ModeloObservado: "gpt-6.3-astra", EsforcoObservado: "medium", FamiliaObservada: "gpt",
		RaizesLimpeza: raizes,
	}
	return &cenarioR4Desktop{
		ctx: ctx, st: st, coord: coord, onda: onda, us: u, raizes: raizes, dirEstado: dir,
		srv: srv, hc: hc, instID: instID, receptor: rcp, sink: sink, sha: sha, opts: opts,
	}
}

func (c *cenarioR4Desktop) adapterComReceptor() *despacho.ExecHerdrCore {
	return &despacho.ExecHerdrCore{
		Core:   c.hc,
		Parent: "t7",
		LabelsBase: map[string]string{
			"orq.onda": fmt.Sprintf("%d", c.onda.ID),
		},
		Vinculo: &central.VinculoInstancia{
			Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-r4",
			InstanciaReceptorID: c.instID,
		},
		OrqBin:       "/tmp/orq-bin-nao-existe",
		UsarReceptor: true,
	}
}

func (c *cenarioR4Desktop) adaptadores(adHerdr despacho.HerdrAdapter) despacho.Adaptadores {
	return despacho.Adaptadores{
		Herdr: adHerdr,
		Git:   &fakeGit{headSHA: c.sha, branch: "TG-148"},
	}
}

// Fluxo integrado completo da #148 com onda Desktop + PostgreSQL + ExecHerdrCore + parent=t7 +
// hcfalso e receptor real: cria t1, persiste t1 na reserva sem pane_divergente, envia exatamente
// 1 instrução ao receptor real e conclui com sucesso (B3 R4).
func TestR4_B3_FluxoIntegradoHerdrCoreComReceptorReal(t *testing.T) {
	c := novoCenarioR4Desktop(t, "tg-148_executor")
	ad := c.adaptadores(c.adapterComReceptor())
	res, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, ad, c.opts)
	if err != nil {
		t.Fatalf("ExecutarDespacho: %v", err)
	}
	if !res.PromptEnviado || res.EstadoFinal != central.DespachoEnviado || res.PaneID != "t1" {
		t.Fatalf("resultado inesperado: %+v", res)
	}
	if c.sink.total() != 1 || c.sink.ultimo() != c.opts.PromptTexto {
		t.Fatalf("receptor real deveria ter recebido exatamente 1 instrução; recebeu %d (%q)", c.sink.total(), c.sink.ultimo())
	}
	if c.srv.SendCalls != 0 {
		t.Fatalf("herdr-core não pode usar terminal.send cego (SendCalls=%d)", c.srv.SendCalls)
	}

	rs, err := c.st.ListarReservas(c.ctx, central.FiltroReservas{OndaID: c.onda.ID})
	if err != nil || len(rs) != 1 || rs[0].PaneID == nil || *rs[0].PaneID != "t1" {
		t.Fatalf("reserva deveria persistir pane real t1 (sem pane_divergente): %+v err=%v", rs, err)
	}
	ds, err := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
	if err != nil || len(ds) != 1 || ds[0].PaneID == nil || *ds[0].PaneID != "t1" || ds[0].SessaoID == nil || *ds[0].SessaoID == "" {
		t.Fatalf("despacho deveria ter pane=t1 e sessão: %+v err=%v", ds, err)
	}
	if strings.HasPrefix(*ds[0].PaneID, "headless") || strings.HasPrefix(*rs[0].PaneID, "headless") {
		t.Fatalf("marcador sintético headless não pode ser persistido: reserva=%q despacho=%q", *rs[0].PaneID, *ds[0].PaneID)
	}

	term, ok := c.srv.TerminalSnapshot("t1")
	if !ok {
		t.Fatal("terminal t1 não encontrado no hc falso")
	}
	if term.Labels["orq.receptor_id"] != c.instID {
		t.Fatalf("label orq.receptor_id divergente: %+v", term.Labels)
	}
	if term.Labels["orq.core_id"] != "core-r4" {
		t.Fatalf("label orq.core_id divergente: %+v", term.Labels)
	}
	if term.Labels["orq.agente"] != "tg-148_executor" {
		t.Fatalf("label orq.agente divergente: %+v", term.Labels)
	}
	if term.Labels["orq.tentativa_id"] == "" || term.Labels["orq.tentativa_id"] != *ds[0].SessaoID {
		t.Fatalf("label orq.tentativa_id deveria ser a sessão vinculada: labels=%+v sessao=%q", term.Labels, *ds[0].SessaoID)
	}
	for k, v := range term.Labels {
		kl := strings.ToLower(k)
		vl := strings.ToLower(v)
		if strings.Contains(kl, "token") || strings.Contains(kl, "secret") || strings.Contains(vl, "token_envio") {
			t.Fatalf("label do terminal contaminada com segredo/token: %s=%q", k, v)
		}
	}
}

// Segunda seleção: novo ExecHerdrCore (como montado pelo seletor do CLI na retomada) sobre o
// mesmo worker já vivo em t1 localiza o terminal, recupera o receptor pelo label orq.receptor_id
// (socket existente + core_id/pane coincidentes), reporta SuportaSessao()==true e entrega a
// instrução de retomada ao MESMO receptor; terminal sem receptor ou com core_id divergente é
// recusado (B3 R4).
func TestR4_B3_RetomadaNovoExecHerdrCoreComReceptor(t *testing.T) {
	c := novoCenarioR4Desktop(t, "tg-148_executor")
	ad := c.adaptadores(c.adapterComReceptor())
	if _, err := despacho.ExecutarDespacho(c.ctx, c.st, &c.coord, ad, c.opts); err != nil {
		t.Fatalf("primeira execução: %v", err)
	}
	ds, err := c.st.ConsultarDespachoExecucao(c.ctx, &c.coord, central.FiltroDespachoExecucao{US: &c.us})
	if err != nil || len(ds) != 1 || ds[0].SessaoID == nil {
		t.Fatalf("consultar despacho: %+v err=%v", ds, err)
	}
	sessao := *ds[0].SessaoID

	ad2 := &despacho.ExecHerdrCore{
		Core:   c.hc,
		Parent: "t7",
		LabelsBase: map[string]string{
			"orq.onda":         fmt.Sprintf("%d", c.onda.ID),
			"orq.tentativa_id": sessao,
		},
		OrqBin:       "/tmp/orq-bin-nao-existe",
		UsarReceptor: true,
	}
	est, err := ad2.EstadoAgente(c.ctx, "tg-148_executor")
	if err != nil {
		t.Fatalf("EstadoAgente no novo ExecHerdrCore: %v", err)
	}
	if est.Pane != "t1" || est.Sessao != sessao {
		t.Fatalf("novo ExecHerdrCore deveria localizar t1/sessão %q, veio %+v", sessao, est)
	}
	ok, err := ad2.SuportaSessao(c.ctx)
	if err != nil || !ok {
		t.Fatalf("SuportaSessao após recuperar orq.receptor_id deveria ser true: ok=%v err=%v", ok, err)
	}
	if ad2.Vinculo == nil || ad2.Vinculo.InstanciaReceptorID != c.instID || ad2.Vinculo.CoreID != "core-r4" || ad2.Vinculo.PaneID != "t1" {
		t.Fatalf("vínculo reconstituído inválido: %+v", ad2.Vinculo)
	}
	pr, err := ad2.EnviarPrompt(c.ctx, "tg-148_executor", "retomada-r4", sessao, 5000)
	if err != nil || pr.Sinal != "entregue" {
		t.Fatalf("envio de retomada pelo mesmo receptor falhou: %+v err=%v", pr, err)
	}
	if c.sink.total() != 2 || c.sink.ultimo() != "retomada-r4" {
		t.Fatalf("receptor real deveria ter recebido a retomada; total=%d ultimo=%q", c.sink.total(), c.sink.ultimo())
	}

	// Controle adverso 1: terminal sem receptor -> SuportaSessao false e envio recusado.
	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t9", Labels: map[string]string{"orq.agente": "sem-receptor", "orq.tentativa_id": "tent-sem"},
		State: "live", StatusState: "idle", Reported: true,
	})
	adSem := &despacho.ExecHerdrCore{Core: c.hc, OrqBin: "/tmp/x", UsarReceptor: true}
	if _, err := adSem.EstadoAgente(c.ctx, "sem-receptor"); err != nil {
		t.Fatalf("EstadoAgente sem-receptor: %v", err)
	}
	if ok, _ := adSem.SuportaSessao(c.ctx); ok {
		t.Fatal("terminal sem orq.receptor_id não pode anunciar suporte a sessão")
	}
	if pr, err := adSem.EnviarPrompt(c.ctx, "sem-receptor", "nao-enviar", "tent-sem", 1000); err == nil || pr.Sinal != "transporte_sem_garantia_sessao" || !errors.Is(err, runtime.ErrSemReceptor) {
		t.Fatalf("envio sem receptor deveria ser recusado: pr=%+v err=%v", pr, err)
	}
	if c.sink.total() != 2 {
		t.Fatalf("recusa sem receptor não pode entregar ao sink: total=%d", c.sink.total())
	}

	// Controle adverso 2: receptor existe (socket real), mas core_id do terminal diverge do core
	// observado -> recuperação recusa e envio bloqueado.
	c.srv.AdicionarTerminal(hcfalso.Terminal{
		Address: "t10",
		Labels: map[string]string{
			"orq.agente": "core-divergente", "orq.tentativa_id": "tent-div",
			"orq.receptor_id": c.instID, "orq.core_id": "outro-core",
		},
		State: "live", StatusState: "idle", Reported: true,
	})
	adDiv := &despacho.ExecHerdrCore{Core: c.hc, OrqBin: "/tmp/x", UsarReceptor: true}
	if _, err := adDiv.EstadoAgente(c.ctx, "core-divergente"); err != nil {
		t.Fatalf("EstadoAgente core-divergente: %v", err)
	}
	if ok, _ := adDiv.SuportaSessao(c.ctx); ok {
		t.Fatal("core_id divergente não pode recuperar vínculo de receptor")
	}
	if pr, err := adDiv.EnviarPrompt(c.ctx, "core-divergente", "nao-enviar", "tent-div", 1000); err == nil || pr.Sinal != "transporte_sem_garantia_sessao" {
		t.Fatalf("envio com core_id divergente deveria ser recusado: pr=%+v err=%v", pr, err)
	}
	if c.sink.total() != 2 {
		t.Fatalf("core_id divergente não pode entregar ao sink: total=%d", c.sink.total())
	}
}
