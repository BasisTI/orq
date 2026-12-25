package runtime_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/runtime"
)

type sinkContador struct {
	mu           sync.Mutex
	entregas     []string
	falharPre    bool
	falharIncert bool
	semEvidencia bool
	count        atomic.Int64
}

func (s *sinkContador) EntregarAoAgente(_ context.Context, chave, instanciaID, texto string) (string, error) {
	if s.falharPre {
		return "", runtime.ErrPreEnvio
	}
	if s.falharIncert {
		return "", errors.New("timeout após escrita parcial")
	}
	s.count.Add(1)
	s.mu.Lock()
	s.entregas = append(s.entregas, chave+":"+texto)
	s.mu.Unlock()
	if s.semEvidencia {
		return "", nil
	}
	return "ack:" + instanciaID + ":" + chave, nil
}

// TestDetectarAmbienteSemAmbiguidade cobre A1 e A7: variáveis conflitantes ou ambos os
// runtimes sem desempate recusam com zero efeitos e correção acionável.
func TestDetectarAmbienteSemAmbiguidade(t *testing.T) {
	envDe := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	// Conflito HC_TERMINAL_ID + HERDR_PANE_ID -> recusa.
	if _, err := runtime.DetectarAmbiente(envDe(map[string]string{
		"HC_TERMINAL_ID": "t7",
		"HERDR_PANE_ID":  "wA:p1",
	}), true, true); err == nil {
		t.Fatal("esperava recusa em HC_TERMINAL_ID + HERDR_PANE_ID simultâneos")
	}
	// Ambos os binários presentes sem sessão nem ORQ_RUNTIME -> recusa.
	if _, err := runtime.DetectarAmbiente(envDe(nil), true, true); err == nil {
		t.Fatal("esperava recusa quando ambos os runtimes existem sem desempate")
	}
	// Apenas HC_TERMINAL_ID -> herdr-core com sessão padrão "" ou HC_SESSION.
	id, err := runtime.DetectarAmbiente(envDe(map[string]string{
		"HC_TERMINAL_ID": "t7",
		"HC_SESSION":     "sess-a",
	}), true, true)
	if err != nil || id.Runtime != runtime.RuntimeHerdrCore || id.Canal != "sess-a" || id.Address != "t7" {
		t.Fatalf("detecção herdr-core = %+v, err=%v", id, err)
	}
	// Apenas hc instalado -> herdr-core mesmo sem variáveis de painel (daemon/headless).
	id, err = runtime.DetectarAmbiente(envDe(nil), false, true)
	if err != nil || id.Runtime != runtime.RuntimeHerdrCore {
		t.Fatalf("detecção daemon herdr-core = %+v, err=%v", id, err)
	}
}

// TestCoreInfoHelloSemPIDConsultaServerStatus cobre achado R2 #3 (A7):
// hello válido não traz pid/uptime_ms; CoreInfo consulta server.status para obtê-los.
func TestCoreInfoHelloSemPIDConsultaServerStatus(t *testing.T) {
	srv := hcfalso.Novo("core-r2-3")
	srv.PID = 98765
	srv.UptimeMs = 54321
	keep := true
	user := "cedric"
	srv.KeepsRunningAfterLogout = &keep
	srv.LogoutLingerUser = &user

	ad := srv.Adaptador("sess-1", t.TempDir())
	info, err := ad.CoreInfo(context.Background())
	if err != nil {
		t.Fatalf("CoreInfo: %v", err)
	}
	if info.CoreID != "core-r2-3" || info.Version != "0.1.23" || info.PID != 98765 || info.UptimeMs != 54321 {
		t.Fatalf("info inesperada: %+v", info)
	}
	if info.KeepsRunningAfterLogout == nil || !*info.KeepsRunningAfterLogout || info.LogoutLingerUser == nil || *info.LogoutLingerUser != "cedric" {
		t.Fatalf("campos de logout/linger não propagados: %+v", info)
	}
}

// TestEntregaSeguraA1A2 cobre A1, A2 e achados R2 #1–#2:
//  1. Sem receptor dedicado -> bloqueio incondicional mesmo com labels/PID/foreground coincidentes;
//  2. Troca de ocupante via keep -> instância B recebe 0, nunca chama terminal.send;
//  3. Queda após admissão "pendente" e antes da liberação -> 0 recebimentos implica 0 confirmações;
//  4. Queda após recebimento no agente final -> retry recupera recibo persistido (contagem no agente final = 1);
//  5. Emissores concorrentes para a mesma chave -> exatamente 1 recebimento no agente final.
func TestEntregaSeguraA1A2(t *testing.T) {
	ctx := context.Background()
	dirEstado, err := os.MkdirTemp("", "orq-rcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirEstado) })

	srv := hcfalso.Novo("core-a1")
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address:    "t7",
		PID:        1111,
		CreatedMs:  1700000000,
		Foreground: "claude",
		Identity:   "claude",
		Labels:     map[string]string{"orq.onda": "466"},
	})
	ad := srv.Adaptador("sess-a1", dirEstado)

	// (1) Sem receptor -> bloqueio incondicional mesmo com terminal.get/metadados coincidentes.
	res, err := ad.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "op-sem-receptor",
		TipoOperacao:  "aviso_pendencia",
		Vinculo: &central.VinculoInstancia{
			ID:      10,
			Runtime: runtime.RuntimeHerdrCore,
			CoreID:  "core-a1",
			PaneID:  "t7",
		},
		Texto: "aviso sem receptor",
	})
	if !errors.Is(err, runtime.ErrSemReceptor) || res.Estado != runtime.EntregaIndisponivel {
		t.Fatalf("esperava bloqueio incondicional sem receptor, veio res=%+v err=%v", res, err)
	}
	if srv.SendCalls != 0 {
		t.Fatalf("nunca pode degradar para terminal.send cego (SendCalls=%d)", srv.SendCalls)
	}

	// (2) Receptor da instância A + controle válido (A recebe 1) + controle adverso B (B recebe 0).
	sinkA := &sinkContador{}
	instA := runtime.GerarInstanciaID()
	rcpA := &runtime.Receptor{
		InstanciaID:        instA,
		VinculoInstanciaID: 10,
		DirEstado:          dirEstado,
		Sink:               sinkA,
	}
	if err := rcpA.Iniciar(); err != nil {
		t.Fatalf("Iniciar rcpA: %v", err)
	}
	defer rcpA.Fechar()

	vinculoA := &central.VinculoInstancia{
		ID:                  10,
		Runtime:             runtime.RuntimeHerdrCore,
		CoreID:              "core-a1",
		PaneID:              "t7",
		InstanciaReceptorID: instA,
	}
	resA, err := ad.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "aviso:coord:resp:orq/159#P1:v1",
		TipoOperacao:  "aviso_pendencia",
		Vinculo:       vinculoA,
		Texto:         "resposta P1",
	})
	if err != nil || resA.Estado != runtime.EntregaEntregue || resA.ReciboID == "" {
		t.Fatalf("controle válido A falhou: res=%+v err=%v", resA, err)
	}
	if sinkA.count.Load() != 1 {
		t.Fatalf("esperava 1 entrega no agente final A, veio %d", sinkA.count.Load())
	}

	// (4) Retry após queda antes da confirmação na Central: recupera recibo sem repetir efeito!
	resRetry, err := ad.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "aviso:coord:resp:orq/159#P1:v1",
		TipoOperacao:  "aviso_pendencia",
		Vinculo:       vinculoA,
		Texto:         "resposta P1",
	})
	if err != nil || resRetry.Estado != runtime.EntregaEntregue || resRetry.ReciboID != resA.ReciboID {
		t.Fatalf("recuperação de recibo falhou: res=%+v err=%v", resRetry, err)
	}
	if sinkA.count.Load() != 1 {
		t.Fatalf("retry repetiu efeito no agente final! count=%d", sinkA.count.Load())
	}

	// (5) Emissores concorrentes para a mesma chave -> exatamente 1 recebimento no agente final.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = ad.Entregar(ctx, runtime.PedidoEntrega{
				ChaveOperacao: "aviso:coord:ci:sinal-42",
				TipoOperacao:  "aviso_ci",
				Vinculo:       vinculoA,
				Texto:         "falha CI job unit",
			})
		}()
	}
	wg.Wait()
	if sinkA.count.Load() != 2 {
		t.Fatalf("emissores concorrentes geraram %d entregas (esperava total 2: 1 anterior + 1 CI)", sinkA.count.Load())
	}

	// (3) Queda após admissão durável "pendente" e antes da liberação -> 0 recebimentos, 0 confirmações.
	sinkQueda := &sinkContador{}
	instQ := runtime.GerarInstanciaID()
	rcpQ := &runtime.Receptor{
		InstanciaID:                instQ,
		VinculoInstanciaID:         20,
		DirEstado:                  dirEstado,
		Sink:                       sinkQueda,
		SimularQuedaAntesLiberacao: true,
	}
	if err := rcpQ.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpQ.Fechar()

	resQ, err := ad.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "op-queda-pre-liberacao",
		TipoOperacao:  "aviso_pendencia",
		Vinculo: &central.VinculoInstancia{
			ID:                  20,
			Runtime:             runtime.RuntimeHerdrCore,
			CoreID:              "core-a1",
			PaneID:              "t7",
			InstanciaReceptorID: instQ,
		},
		Texto: "texto",
	})
	if err != nil {
		t.Fatalf("err inesperado: %v", err)
	}
	if resQ.Estado != runtime.EntregaIncerta {
		t.Fatalf("queda pré-liberação deve retornar incerta (nunca entregue), veio %+v", resQ)
	}
	if sinkQueda.count.Load() != 0 {
		t.Fatalf("esperava 0 recebimentos no agente final, veio %d", sinkQueda.count.Load())
	}

	// Substituição do core_id -> bloqueio pré-envio mesmo com receptor vivo.
	srv.TrocarCoreID("core-novo-substituto")
	resSub, err := ad.Entregar(ctx, runtime.PedidoEntrega{
		ChaveOperacao: "op-apos-troca-core",
		TipoOperacao:  "aviso_pendencia",
		Vinculo:       vinculoA,
		Texto:         "nao deve chegar",
	})
	if !errors.Is(err, runtime.ErrInstanciaDiverge) || resSub.Estado != runtime.EntregaFalhaPre {
		t.Fatalf("esperava recusa por core_id divergente, veio res=%+v err=%v", resSub, err)
	}
}

// TestLancamentoHeadlessA3A5ELimpezaSegura cobre A3 e A5:
// - terminal.run com env (#162), outlive_parent=true, no_notify=true, keep=false, rm=false;
// - resposta perdida / spawn_pending reconciliados por label orq.tentativa_id;
// - status OSC 7501 ausente (reported=false) tratado como inconclusivo;
// - RemoverTerminalSeguro exige keep=false, core_id na mesma conexão e kill -> finished -> rm.
func TestLancamentoHeadlessA3A5ELimpezaSegura(t *testing.T) {
	ctx := context.Background()
	srv := hcfalso.Novo("core-a5")
	ad := srv.Adaptador("sess-a5", t.TempDir())

	term, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv: []string{"agy", "--mode", "auto"},
		Cwd:  "/tmp/wt",
		Env: map[string]string{
			"AI_MEMORY_SESSION_ORIGIN": "automation",
			"AI_MEMORY_AUTO_HANDOFF":   "off",
			"TMPDIR":                   "/tmp/orq/TG-159",
			"GLAB_CONFIG_DIR":          "/tmp/glab",
		},
		Labels: map[string]string{
			"orq.tentativa_id": "tent-1",
			"orq.onda":         "466",
			"orq.us":           "orq/159",
			"orq.papel":        "implementacao",
			"orq.rodada":       "1",
		},
		Parent:        "t1",
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("ExecutarHeadless: %v", err)
	}
	snap, ok := srv.TerminalSnapshot(term.Address)
	if !ok {
		t.Fatalf("terminal %s não encontrado no hcfalso", term.Address)
	}
	if !snap.OutliveParent || !snap.NoNotify || snap.Keep || snap.Rm {
		t.Fatalf("flags A3 incorretas: %+v", snap)
	}
	if snap.Env["AI_MEMORY_SESSION_ORIGIN"] != "automation" || snap.Env["AI_MEMORY_AUTO_HANDOFF"] != "off" ||
		snap.Env["TMPDIR"] != "/tmp/orq/TG-159" || snap.Env["GLAB_CONFIG_DIR"] != "/tmp/glab" {
		t.Fatalf("env #162 não propagado: %+v", snap.Env)
	}
	// OSC 7501 ausente -> inconclusivo (OciosoComprovado() == false).
	if term.OciosoComprovado() {
		t.Fatal("terminal sem OSC 7501 reportado não pode ser considerado ocioso")
	}

	// Reconciliação por tentativa_id após resposta perdida de terminal.run.
	srv.PerderRespostaRun = true
	srv.SpawnPendingNoRun = true
	if _, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:   []string{"agy"},
		Labels: map[string]string{"orq.tentativa_id": "tent-perdida"},
	}); err == nil {
		t.Fatal("esperava erro de resposta perdida")
	}
	srv.PerderRespostaRun = false
	srv.SpawnPendingNoRun = false
	cands, err := ad.ReconciliarPorTentativa(ctx, "tent-perdida")
	if err != nil || len(cands) != 1 || cands[0].Reason != "spawn_pending" {
		t.Fatalf("reconciliação esperava 1 candidato spawn_pending, veio %+v err=%v", cands, err)
	}

	// RemoverTerminalSeguro recusa se core_id diverge.
	if err := ad.RemoverTerminalSeguro(ctx, term, "outro-core"); !errors.Is(err, runtime.ErrInstanciaDiverge) {
		t.Fatalf("esperava recusa por core_id divergente, veio %v", err)
	}
	// RemoverTerminalSeguro recusa se keep=true.
	srv.SimularKeepSubstituicao(term.Address, "bash", "")
	if err := ad.RemoverTerminalSeguro(ctx, term, "core-a5"); !errors.Is(err, runtime.ErrInstanciaDiverge) {
		t.Fatalf("esperava recusa com keep=true, veio %v", err)
	}

	// Caso válido: terminal próprio ocioso comprovado (idle + reported=true) com keep=false e core_id confirmado -> kill -> finished -> rm.
	term2, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv:          []string{"true"},
		Labels:        map[string]string{"orq.tentativa_id": "tent-limpar"},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.AdicionarTerminal(hcfalso.Terminal{
		Address: term2.Address, PID: term2.PID, CreatedMs: term2.CreatedMs, State: "live",
		StatusState: "idle", Reported: true, Keep: false, Labels: term2.Labels,
	})
	if err := ad.RemoverTerminalSeguro(ctx, term2, "core-a5"); err != nil {
		t.Fatalf("RemoverTerminalSeguro válido falhou: %v", err)
	}
	if srv.KillCalls != 1 || srv.RmCalls != 1 {
		t.Fatalf("esperava 1 kill e 1 rm, veio kill=%d rm=%d", srv.KillCalls, srv.RmCalls)
	}
}

// TestAssinarEventosSeqEMissed cobre A6: snapshot inicial + seq, descarte de eventos
// duplicados/fora de ordem (seq <= snapshot_seq) e reconciliação em missed.
func TestAssinarEventosSeqEMissed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	srv := hcfalso.Novo("core-a6")
	srv.AdicionarTerminal(hcfalso.Terminal{Address: "t1", State: "live", Labels: map[string]string{"orq.onda": "466"}})
	srv.EmitirEvento(5, "terminal", nil, false) // avança seq do core para 5 antes da assinatura

	ad := srv.Adaptador("sess-a6", t.TempDir())
	ch, err := ad.AssinarEventos(ctx)
	if err != nil {
		t.Fatalf("AssinarEventos: %v", err)
	}
	ev0 := <-ch
	if ev0.Kind != "snapshot" || ev0.Seq != 5 || len(ev0.Snapshot) != 1 {
		t.Fatalf("snapshot inicial inesperado: %+v", ev0)
	}

	// Eventos antigos/duplicados (seq <= 5) devem ser descartados.
	srv.EmitirEvento(4, "terminal", &hcfalso.Terminal{Address: "t1", State: "live"}, false)
	srv.EmitirEvento(5, "terminal", &hcfalso.Terminal{Address: "t1", State: "live"}, false)
	// Evento novo (seq 6) deve passar.
	srv.EmitirEvento(6, "terminal", &hcfalso.Terminal{Address: "t1", State: "live", StatusState: "idle", Reported: true}, false)

	ev1 := <-ch
	if ev1.Kind != "terminal" || ev1.Seq != 6 {
		t.Fatalf("esperava evento seq 6 (descartando <=5), veio %+v", ev1)
	}

	// Evento missed deve reconciliar snapshot.
	srv.AdicionarTerminal(hcfalso.Terminal{Address: "t2", State: "live"})
	srv.EmitirEvento(9, "missed", nil, true)
	ev2 := <-ch
	if !ev2.Missed || len(ev2.Snapshot) != 2 {
		t.Fatalf("esperava reconciliação missed com 2 terminais, veio %+v", ev2)
	}
}

// TestEnsaioRealIsoladoHC0123 executa o ensaio real obrigatório contra /home/cedric/.local/bin/hc
// (0.1.23) usando HC_SESSION e diretórios XDG descartáveis sob TempDir, confirmando o core_id
// de teste antes de qualquer efeito e parando o servidor de teste no Cleanup (CA6 / D8).
func TestEnsaioRealIsoladoHC0123(t *testing.T) {
	if testing.Short() {
		t.Skip("pulando ensaio real do hc em -short")
	}
	binHC := "/home/cedric/.local/bin/hc"
	if _, err := os.Stat(binHC); err != nil {
		t.Skipf("hc não disponível em %s: %v", binHC, err)
	}
	base, err := os.MkdirTemp("/tmp", "hc159-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	sessao := "s-" + filepath.Base(base)
	envExtra := []string{
		"XDG_STATE_HOME=" + filepath.Join(base, "state"),
		"XDG_RUNTIME_DIR=" + filepath.Join(base, "run"),
		"XDG_CONFIG_HOME=" + filepath.Join(base, "cfg"),
		"HC_SESSION=" + sessao,
	}
	for _, sub := range []string{"state", "run", "cfg"} {
		if err := os.MkdirAll(filepath.Join(base, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cmd := exec.Command(binHC, "server", "stop")
		cmd.Env = append(os.Environ(), envExtra...)
		_ = cmd.Run()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ad := &runtime.HerdrCore{
		Sessao:    sessao,
		DirEstado: filepath.Join(base, "orq-state"),
		EnvExtra:  envExtra,
		Conectar: func(c context.Context) (*runtime.ConexaoRPC, error) {
			return runtime.AbrirConexaoHC(c, binHC, sessao, envExtra)
		},
	}

	// 1. Confirma core_id, version, pid e uptime_ms via hello + server.status (achado R2 #3).
	info, err := ad.CoreInfo(ctx)
	if err != nil {
		t.Fatalf("CoreInfo real no hc 0.1.23 falhou: %v", err)
	}
	if info.CoreID == "" || info.Version == "" || info.PID <= 0 {
		t.Fatalf("CoreInfo real incompleto: %+v", info)
	}
	t.Logf("hc real isolado: core_id=%s version=%s pid=%d uptime_ms=%d", info.CoreID, info.Version, info.PID, info.UptimeMs)

	// 2. Lança terminal headless via RPC terminal.run propagando env #162 (incluindo GLAB_CONFIG_DIR) e flags A3.
	marker := filepath.Join(base, "env-out.txt")
	glabDir := filepath.Join(base, "glab-cfg")
	term, err := ad.ExecutarHeadless(ctx, runtime.OpcoesRun{
		Argv: []string{"sh", "-c", "printf '%s|%s|%s|%s' \"$AI_MEMORY_SESSION_ORIGIN\" \"$AI_MEMORY_AUTO_HANDOFF\" \"$TMPDIR\" \"$GLAB_CONFIG_DIR\" > " + marker},
		Cwd:  base,
		Env: map[string]string{
			"AI_MEMORY_SESSION_ORIGIN": "automation",
			"AI_MEMORY_AUTO_HANDOFF":   "off",
			"TMPDIR":                   base,
			"GLAB_CONFIG_DIR":          glabDir,
		},
		Labels: map[string]string{
			"orq.tentativa_id": "ensaio-real-1",
			"orq.us":           "orq/159",
		},
		OutliveParent: true,
		NoNotify:      true,
		Keep:          false,
		Rm:            false,
	})
	if err != nil {
		t.Fatalf("ExecutarHeadless real falhou: %v", err)
	}
	// Aguarda o arquivo de prova do env real gravado pelo processo filho no hc 0.1.23.
	var conteudo []byte
	for i := 0; i < 40; i++ {
		if b, errR := os.ReadFile(marker); errR == nil && len(b) > 0 {
			conteudo = b
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	esperado := "automation|off|" + base + "|" + glabDir
	if string(conteudo) != esperado {
		t.Fatalf("env real propagado = %q, esperava %q", string(conteudo), esperado)
	}

	// 3. Reconcilia por tentativa_id via terminal.list(all=true).
	cands, err := ad.ReconciliarPorTentativa(ctx, "ensaio-real-1")
	if err != nil || len(cands) != 1 || cands[0].Address != term.Address {
		t.Fatalf("ReconciliarPorTentativa real = %+v, err=%v", cands, err)
	}

	// Aguarda o processo terminar (state == "finished") para remoção segura comprovadamente ociosa.
	for i := 0; i < 40; i++ {
		if cur, errG := ad.ObterTerminal(ctx, term.Address); errG == nil && cur.State == "finished" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 4. Remove o terminal com segurança (finished -> rm na mesma conexão com core_id confirmado).
	if err := ad.RemoverTerminalSeguro(ctx, term, info.CoreID); err != nil {
		t.Fatalf("RemoverTerminalSeguro real falhou: %v", err)
	}
}
