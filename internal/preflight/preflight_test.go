package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
)

func criarScriptFalso(t *testing.T, dir, nome, corpo string) string {
	t.Helper()
	p := filepath.Join(dir, nome)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+corpo+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPreflightErros436FixturesC5C6(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapBytes, err := os.ReadFile(filepath.Join("testdata", "herdr_snapshot_436.json"))
	if err != nil {
		t.Fatal(err)
	}
	paneReadBytes, err := os.ReadFile(filepath.Join("testdata", "herdr_pane_read_436_texto.txt"))
	if err != nil {
		t.Fatal(err)
	}
	contratoBytes, err := os.ReadFile(filepath.Join("testdata", "contrato_valido.json"))
	if err != nil {
		t.Fatal(err)
	}

	snapPath := filepath.Join(tmp, "snap.json")
	readPath := filepath.Join(tmp, "read.txt")
	_ = os.WriteFile(snapPath, snapBytes, 0o600)
	_ = os.WriteFile(readPath, paneReadBytes, 0o600)

	herdrBin := criarScriptFalso(t, binDir, "herdr", `
case "$1 $2" in
  "--version "*) echo "herdr 0.9.3" ;;
  "api snapshot") cat "`+snapPath+`" ;;
  "pane read") cat "`+readPath+`" ;;
  *) echo "mutacao proibida: $*" >&2; exit 99 ;;
esac`)
	gitReal, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git indisponível")
	}
	ghBin := criarScriptFalso(t, binDir, "gh", `echo "gh version 2.60.0"`)
	taigaBin := criarScriptFalso(t, binDir, "taiga", `echo "taiga 1.0.0"`)

	envMap := map[string]string{
		"ORQ_HERDR_BIN":      herdrBin,
		"ORQ_GIT_BIN":        gitReal,
		"ORQ_GH_BIN":         ghBin,
		"ORQ_TAIGA_BIN":      taigaBin,
		"ORQ_GLAB_BIN":       filepath.Join(binDir, "glab-inexistente"),
		"ORQ_STATE_DIR":      filepath.Join(tmp, "state"),
		"HERDR_PANE_ID":      "wB:p2", // Erro #436: pane herdado pertence a outro workspace/agente!
		"HERDR_WORKSPACE_ID": "wA",    // Workspace divergente do real de wB:p2!
	}
	env := func(k string) string { return envMap[k] }

	// 1. TTL 2h > 1h (#436), workspace/pane divergentes (#436), pane read texto com segredos (#436), glab ausente não bloqueia GitHub.
	rel, err := Executar(context.Background(), Opcoes{
		Env:             env,
		Ferramentas:     enriquecer.Ferramentas{Env: env},
		ContratoDados:   contratoBytes,
		PaneAlvo:        "wA:p9C",
		WorkspaceAlvo:   "wA",
		AgenteAlvo:      "tg-147_executor",
		ModeloObs:       "gemini-4-neon-medium",
		EsforcoObs:      "medium",
		HarnessObs:      "agy",
		OrigemEvidencia: "sessao_confirmada",
		TTLInformado:    true,
		TTL:             2 * time.Hour,
		Classe:          "executor",
		LerPaneTexto:    true,
		OperacaoAlvo:    OpForjaGitHub,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Falha de glab NÃO pode bloquear GitHub; logo OperacaoAlvo=forja_github sai 0!
	if rel.Operacoes[OpForjaGitHub].Estado != EstadoLiberada || rel.CodigoSaida() != output.ExitOK {
		t.Fatalf("forja_github deveria estar liberada mesmo sem glab: %+v", rel.Operacoes[OpForjaGitHub])
	}
	if rel.Operacoes[OpForjaGitLab].Estado != EstadoBloqueada {
		t.Fatalf("forja_gitlab deveria estar bloqueada sem glab: %+v", rel.Operacoes[OpForjaGitLab])
	}
	if rel.Operacoes[OpReserva].Estado != EstadoBloqueada {
		t.Fatalf("reserva_capacidade deveria estar bloqueada para TTL 2h: %+v", rel.Operacoes[OpReserva])
	}
	if rel.Operacoes[OpEnvioWorker].Estado != EstadoBloqueada {
		t.Fatalf("envio_worker deveria estar bloqueado com HERDR_WORKSPACE_ID divergente: %+v", rel.Operacoes[OpEnvioWorker])
	}

	// Verificar que nenhum segredo sintético vazou no JSON.
	rawJSON, _ := json.Marshal(rel)
	sJSON := string(rawJSON)
	for _, seg := range []string{"segredo-falso-nao-vazar-123456", "tok-falso-999", "senha-falsa-777", "user:pass@"} {
		if strings.Contains(sJSON, seg) {
			t.Fatalf("segredo %q vazou no relatório de pré-voo!", seg)
		}
	}
	// Verificar que o diretório de estado não foi criado nem modificado (leitura pura).
	if _, err := os.Stat(envMap["ORQ_STATE_DIR"]); !os.IsNotExist(err) {
		t.Fatalf("pré-voo criou diretório de estado indevidamente!")
	}

	// 2. Envelope de snapshot inválido (sem result.snapshot, #436).
	invBytes, _ := os.ReadFile(filepath.Join("testdata", "herdr_snapshot_invalido_raiz.json"))
	_ = os.WriteFile(snapPath, invBytes, 0o600)
	relInv, err := Executar(context.Background(), Opcoes{
		Env:          env,
		Ferramentas:  enriquecer.Ferramentas{Env: env},
		OperacaoAlvo: OpEnvioWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relInv.Operacoes[OpEnvioWorker].Estado != EstadoBloqueada || relInv.CodigoSaida() != output.ExitConflict {
		t.Fatalf("snapshot inválido deveria bloquear envio_worker com exit 4, veio %+v (exit=%d)", relInv.Operacoes[OpEnvioWorker], relInv.CodigoSaida())
	}

	// 3. Bordas de TTL: 4s (erro), 5s (ok), 1h (ok), 1h+1s (erro), omitido (ok 5m).
	for _, tc := range []struct {
		nome     string
		inf      bool
		ttl      time.Duration
		esperado string
	}{
		{"omitido", false, 0, "reserva_limites_ok"},
		{"zero", true, 0, "reserva_limites_ok"},
		{"4s", true, 4 * time.Second, "reserva_ttl_fora_do_limite"},
		{"5s", true, 5 * time.Second, "reserva_limites_ok"},
		{"1h", true, time.Hour, "reserva_limites_ok"},
		{"1h1s", true, time.Hour + time.Second, "reserva_ttl_fora_do_limite"},
		{"2h", true, 2 * time.Hour, "reserva_ttl_fora_do_limite"},
	} {
		t.Run("ttl_"+tc.nome, func(t *testing.T) {
			r, err := Executar(context.Background(), Opcoes{
				Env:          env,
				Ferramentas:  enriquecer.Ferramentas{Env: env},
				TTLInformado: tc.inf,
				TTL:          tc.ttl,
			})
			if err != nil {
				t.Fatal(err)
			}
			achou := false
			for _, it := range r.Itens {
				if it.Categoria == "reserva" && it.Codigo == tc.esperado {
					achou = true
				}
			}
			if !achou {
				t.Fatalf("TTL %s: esperava código %s, itens=%+v", tc.nome, tc.esperado, r.Itens)
			}
		})
	}
}

func TestPreflightServidorAntigoSemLeituraPuraC4(t *testing.T) {
	// Simula servidor antigo (< v16): responde 401 sem X-Orq-Preflight-Leitura e falha o teste
	// se receber qualquer header Authorization (provando que nenhum token foi enviado ao servidor antigo!).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("cliente de pré-voo enviou Authorization para servidor antigo em %s!", r.URL.Path)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	env := func(k string) string {
		switch k {
		case api.VarServidor:
			return srv.URL
		case "ORQ_TOKEN_MAQUINA":
			return "orqm_token_teste_nao_enviar"
		case "ORQ_STATE_DIR":
			return filepath.Join(t.TempDir(), "state")
		}
		return ""
	}
	rel, err := Executar(context.Background(), Opcoes{
		Env:          env,
		Ferramentas:  enriquecer.Ferramentas{Env: env},
		OperacaoAlvo: OpConsultaCentral,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rel.Operacoes[OpConsultaCentral].Estado != EstadoNaoVerificada || rel.CodigoSaida() != output.ExitConflict {
		t.Fatalf("esperava consulta_central nao_verificada com exit 4 em servidor antigo, veio %+v (exit=%d)", rel.Operacoes[OpConsultaCentral], rel.CodigoSaida())
	}
}

func TestPreflightGitSomenteLeituraC6(t *testing.T) {
	gitReal, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git indisponível")
	}
	repo := t.TempDir()
	rodar := func(args ...string) {
		t.Helper()
		cmd := exec.Command(gitReal, append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Teste", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=Teste", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v falhou: %v\n%s", args, err, out)
		}
	}
	rodar("init", "-b", "main")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0o644)
	rodar("add", "a.txt")
	rodar("commit", "-m", "inicial")

	// Captura mtime de .git/index para provar que o pré-voo não reescreve o índice.
	idxPath := filepath.Join(repo, ".git", "index")
	stAntes, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	contratoBytes, _ := os.ReadFile(filepath.Join("testdata", "contrato_valido.json"))
	env := func(k string) string {
		if k == "ORQ_GIT_BIN" {
			return gitReal
		}
		if k == "ORQ_STATE_DIR" {
			return filepath.Join(t.TempDir(), "state")
		}
		return ""
	}
	rel, err := Executar(context.Background(), Opcoes{
		Env:           env,
		Ferramentas:   enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes,
		RepoDir:       repo,
		BranchBase:    "main",
		OperacaoAlvo:  OpPreCriacaoWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rel.Operacoes[OpPreCriacaoWorker].Estado != EstadoLiberada || rel.CodigoSaida() != output.ExitOK {
		t.Fatalf("pre_criacao_worker deveria estar liberada em repo limpo com contrato válido: %+v itens=%+v", rel.Operacoes[OpPreCriacaoWorker], rel.Itens)
	}
	stDepois, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAntes.ModTime().Equal(stDepois.ModTime()) {
		t.Fatalf(".git/index foi modificado durante pré-voo somente leitura!")
	}

	// Árvore suja bloqueia pre_criacao_worker.
	_ = os.WriteFile(filepath.Join(repo, "sujo.txt"), []byte("x\n"), 0o644)
	relSujo, err := Executar(context.Background(), Opcoes{
		Env:           env,
		Ferramentas:   enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes,
		RepoDir:       repo,
		BranchBase:    "main",
		OperacaoAlvo:  OpPreCriacaoWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relSujo.Operacoes[OpPreCriacaoWorker].Estado != EstadoBloqueada || relSujo.CodigoSaida() != output.ExitConflict {
		t.Fatalf("árvore suja deveria bloquear pre_criacao_worker: %+v", relSujo.Operacoes[OpPreCriacaoWorker])
	}
}

func TestPreflightRegressoesR2_B1_B2_B4_M1(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	contratoBytes, _ := os.ReadFile(filepath.Join("testdata", "contrato_valido.json"))
	marcadorRead := filepath.Join(tmp, "pane_read_chamado")

	// B1 + B2: snapshot com harness trocado (codex no lugar de agy) e shell vazio;
	// se `pane read` for chamado antes de validar identidade, grava marcadorRead!
	snapTrocado := filepath.Join(tmp, "snap_trocado.json")
	_ = os.WriteFile(snapTrocado, []byte(`{
		"result": { "snapshot": {
			"workspaces": [{"workspace_id":"wA","label":"Assistente"}],
			"panes": [
				{"pane_id":"wA:p9C","workspace_id":"wA","agent":"codex","agent_status":"idle","name":"tg-147_executor"},
				{"pane_id":"wA:pEmpty","workspace_id":"wA","agent_status":"unknown"}
			],
			"agents": [
				{"pane_id":"wA:p9C","workspace_id":"wA","agent":"codex","agent_status":"idle","name":"tg-147_executor"}
			]
		}}
	}`), 0o600)
	herdrBin := criarScriptFalso(t, binDir, "herdr", `
case "$1 $2" in
  "--version "*) echo "herdr 0.9.3" ;;
  "api snapshot") cat "`+snapTrocado+`" ;;
  "pane read") touch "`+marcadorRead+`" ; echo "conteudo-privado-nao-expor" ;;
  *) exit 99 ;;
esac`)
	env := func(k string) string {
		if k == "ORQ_HERDR_BIN" {
			return herdrBin
		}
		if k == "ORQ_STATE_DIR" {
			return filepath.Join(tmp, "state")
		}
		return ""
	}

	// B1 caso 1: harness trocado (codex vs --harness agy) -> exit 4 e pane read NÃO chamado!
	relH, err := Executar(context.Background(), Opcoes{
		Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes, PaneAlvo: "wA:p9C", WorkspaceAlvo: "wA",
		AgenteAlvo: "tg-147_executor", HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium",
		EsforcoObs: "medium", OrigemEvidencia: "sessao", LerPaneTexto: true, OperacaoAlvo: OpEnvioWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relH.Operacoes[OpEnvioWorker].Estado != EstadoBloqueada || relH.CodigoSaida() != output.ExitConflict {
		t.Fatalf("B1: harness trocado deveria bloquear envio_worker (exit 4), veio %+v", relH.Operacoes[OpEnvioWorker])
	}
	if _, err := os.Stat(marcadorRead); !os.IsNotExist(err) {
		t.Fatalf("B2: herdr pane read foi chamado mesmo com identidade rejeitada!")
	}

	// B1 caso 2: shell vazio sem agente/nome -> exit 4!
	relV, err := Executar(context.Background(), Opcoes{
		Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes, PaneAlvo: "wA:pEmpty", WorkspaceAlvo: "wA",
		AgenteAlvo: "tg-147_executor", HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium",
		EsforcoObs: "medium", OrigemEvidencia: "sessao", OperacaoAlvo: OpEnvioWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relV.Operacoes[OpEnvioWorker].Estado != EstadoBloqueada || relV.CodigoSaida() != output.ExitConflict {
		t.Fatalf("B1: shell vazio deveria bloquear envio_worker (exit 4), veio %+v", relV.Operacoes[OpEnvioWorker])
	}

	// B2 caso sucesso: mesmo no sucesso, nenhum texto livre aparece no JSON!
	snapOK := filepath.Join(tmp, "snap_ok.json")
	_ = os.WriteFile(snapOK, []byte(`{
		"result": { "snapshot": {
			"workspaces": [{"workspace_id":"wA","label":"Assistente"}],
			"panes": [{"pane_id":"wA:p9C","workspace_id":"wA","agent":"agy","agent_status":"idle","name":"tg-147_executor"}],
			"agents": [{"pane_id":"wA:p9C","workspace_id":"wA","agent":"agy","agent_status":"idle","name":"tg-147_executor"}]
		}}
	}`), 0o600)
	_ = os.Rename(snapOK, snapTrocado)
	relOK, err := Executar(context.Background(), Opcoes{
		Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes, PaneAlvo: "wA:p9C", WorkspaceAlvo: "wA",
		AgenteAlvo: "tg-147_executor", HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium",
		EsforcoObs: "medium", OrigemEvidencia: "sessao", LerPaneTexto: true, OperacaoAlvo: OpEnvioWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relOK.Operacoes[OpEnvioWorker].Estado != EstadoLiberada || relOK.CodigoSaida() != output.ExitOK {
		t.Fatalf("B1/B2 controle positivo falhou: %+v itens=%+v", relOK.Operacoes[OpEnvioWorker], relOK.Itens)
	}
	bOK, _ := json.Marshal(relOK)
	if strings.Contains(string(bOK), "conteudo-privado-nao-expor") || strings.Contains(string(bOK), `"amostra"`) {
		t.Fatalf("B2: texto livre do pane vazou no sucesso: %s", string(bOK))
	}

	// B4: sem --onda reserva_capacidade sai 4 (nao_verificada); sem --base pre_criacao_worker sai 4 (nao_verificada).
	relResSemOnda, _ := Executar(context.Background(), Opcoes{Env: env, Ferramentas: enriquecer.Ferramentas{Env: env}, OperacaoAlvo: OpReserva})
	if relResSemOnda.Operacoes[OpReserva].Estado == EstadoLiberada || relResSemOnda.CodigoSaida() != output.ExitConflict {
		t.Fatalf("B4: reserva_capacidade sem --onda não pode ser liberada: %+v", relResSemOnda.Operacoes[OpReserva])
	}

	// M1: split-index no Git preserva mtime de sharedindex.*!
	gitReal, err := exec.LookPath("git")
	if err == nil {
		repo := t.TempDir()
		rodar := func(args ...string) {
			cmd := exec.Command(gitReal, append([]string{"-C", repo}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		rodar("init", "-b", "main")
		_ = os.WriteFile(filepath.Join(repo, "x.txt"), []byte("1\n"), 0o644)
		rodar("add", "x.txt")
		rodar("commit", "-m", "init")
		rodar("update-index", "--split-index")
		sharedAntes, _ := filepath.Glob(filepath.Join(repo, ".git", "sharedindex.*"))
		mtimes := map[string]time.Time{}
		for _, f := range sharedAntes {
			if st, err := os.Stat(f); err == nil {
				mtimes[f] = st.ModTime()
			}
		}
		envGit := func(k string) string {
			if k == "ORQ_GIT_BIN" {
				return gitReal
			}
			return env(k)
		}
		// B4: sem --base -> nao_verificada (exit 4).
		relSemBase, _ := Executar(context.Background(), Opcoes{
			Env: envGit, Ferramentas: enriquecer.Ferramentas{Env: envGit},
			ContratoDados: contratoBytes, RepoDir: repo, OperacaoAlvo: OpPreCriacaoWorker,
		})
		if relSemBase.Operacoes[OpPreCriacaoWorker].Estado != EstadoNaoVerificada || relSemBase.CodigoSaida() != output.ExitConflict {
			t.Fatalf("B4: sem --base deveria retornar nao_verificada (exit 4), veio %+v", relSemBase.Operacoes[OpPreCriacaoWorker])
		}
		// Com --base em repo com split-index: declara lacuna (nao_verificada, exit 4) e preserva mtime de sharedindex.*!
		relSplit, _ := Executar(context.Background(), Opcoes{
			Env: envGit, Ferramentas: enriquecer.Ferramentas{Env: envGit},
			ContratoDados: contratoBytes, RepoDir: repo, BranchBase: "main", OperacaoAlvo: OpPreCriacaoWorker,
		})
		if relSplit.Operacoes[OpPreCriacaoWorker].Estado != EstadoNaoVerificada || relSplit.CodigoSaida() != output.ExitConflict {
			t.Fatalf("M1 split-index deveria declarar lacuna nao_verificada (exit 4): %+v", relSplit.Operacoes[OpPreCriacaoWorker])
		}
		for f, mt := range mtimes {
			if st, err := os.Stat(f); err != nil || !st.ModTime().Equal(mt) {
				t.Fatalf("M1: split-index %s teve mtime alterado!", f)
			}
		}
	}
}

func TestPreflightMatrizR3_B1_B2_B4_M1(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	contratoBytes, _ := os.ReadFile(filepath.Join("testdata", "contrato_valido.json"))
	marcadorRead := filepath.Join(tmp, "read_count")
	versaoFile := filepath.Join(tmp, "herdr_ver")
	_ = os.WriteFile(versaoFile, []byte("herdr 0.9.3\n"), 0o600)

	// Snapshot com pane ocupado por executor de OUTRA US (tg-999_executor) mas mesmo modelo/harness!
	snapOutro := filepath.Join(tmp, "snap_outro.json")
	_ = os.WriteFile(snapOutro, []byte(`{
		"result": { "snapshot": {
			"workspaces": [{"workspace_id":"wA","label":"Assistente"}],
			"panes": [{"pane_id":"wA:p9C","workspace_id":"wA","agent":"agy","agent_status":"idle","name":"tg-999_executor"}],
			"agents": [{"pane_id":"wA:p9C","workspace_id":"wA","agent":"agy","agent_status":"idle","name":"tg-999_executor"}]
		}}
	}`), 0o600)

	herdrBin := criarScriptFalso(t, binDir, "herdr", `
case "$1 $2" in
  "--version "*) cat "`+versaoFile+`" ;;
  "api snapshot") cat "`+snapOutro+`" ;;
  "pane read") echo 1 >> "`+marcadorRead+`" ; echo "texto-privado" ;;
  *) exit 99 ;;
esac`)
	env := func(k string) string {
		if k == "ORQ_HERDR_BIN" {
			return herdrBin
		}
		if k == "ORQ_STATE_DIR" {
			return filepath.Join(tmp, "state")
		}
		return ""
	}

	// B1 + B2: omissão isolada de --agente, omissão isolada de --workspace e omissão conjunta
	// todas devem retornar exit 4 E zero chamadas físicas a `herdr pane read`!
	for _, tc := range []struct {
		nome, ws, ag string
	}{
		{"sem_agente", "wA", ""},
		{"sem_workspace", "", "tg-999_executor"},
		{"sem_ambos", "", ""},
		{"agente_outra_us", "wA", "tg-147_executor"},
	} {
		_ = os.Remove(marcadorRead)
		rel, err := Executar(context.Background(), Opcoes{
			Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
			ContratoDados: contratoBytes, PaneAlvo: "wA:p9C", WorkspaceAlvo: tc.ws, AgenteAlvo: tc.ag,
			HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium", EsforcoObs: "medium",
			OrigemEvidencia: "sessao", LerPaneTexto: true, OperacaoAlvo: OpEnvioWorker,
		})
		if err != nil {
			t.Fatal(err)
		}
		if rel.Operacoes[OpEnvioWorker].Estado == EstadoLiberada || rel.CodigoSaida() != output.ExitConflict {
			t.Fatalf("B1 %s deveria recusar (exit 4), veio %+v", tc.nome, rel.Operacoes[OpEnvioWorker])
		}
		if _, err := os.Stat(marcadorRead); !os.IsNotExist(err) {
			t.Fatalf("B2 %s: herdr pane read foi chamado apesar da recusa!", tc.nome)
		}
	}

	// B2: Herdr 0.9.2 (abaixo do mínimo) + alvo completo -> exit 4 E zero chamadas a `herdr pane read`!
	_ = os.WriteFile(versaoFile, []byte("herdr 0.9.2\n"), 0o600)
	_ = os.Remove(marcadorRead)
	relOld, err := Executar(context.Background(), Opcoes{
		Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
		ContratoDados: contratoBytes, PaneAlvo: "wA:p9C", WorkspaceAlvo: "wA", AgenteAlvo: "tg-999_executor",
		HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium", EsforcoObs: "medium",
		OrigemEvidencia: "sessao", LerPaneTexto: true, OperacaoAlvo: OpEnvioWorker,
	})
	if err != nil {
		t.Fatal(err)
	}
	if relOld.Operacoes[OpEnvioWorker].Estado != EstadoBloqueada || relOld.CodigoSaida() != output.ExitConflict {
		t.Fatalf("B2 Herdr 0.9.2 deveria bloquear (exit 4), veio %+v", relOld.Operacoes[OpEnvioWorker])
	}
	if _, err := os.Stat(marcadorRead); !os.IsNotExist(err) {
		t.Fatalf("B2 Herdr 0.9.2: herdr pane read foi chamado mesmo com Herdr incompatível!")
	}

	// B4: servidor anunciando v16 com leitura pura, mas POST /api/v1/preflight/rpc/ConsultarContexto retorna 503 sem --onda -> exit 4!
	srv503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(api.CabecalhoPreflightLeitura, "1")
		if r.URL.Path == api.RotaPreflightVersao {
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(api.InfoServidor{Versao: "teste", API: api.Versao, APIMin: api.VersaoMinima, Schema: 30})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv503.Close()
	env503 := func(k string) string {
		switch k {
		case api.VarServidor:
			return srv503.URL
		case "ORQ_TOKEN_MAQUINA":
			return "orqm_tok_503"
		case "ORQ_STATE_DIR":
			return filepath.Join(tmp, "st503")
		}
		return ""
	}
	rel503, err := Executar(context.Background(), Opcoes{
		Env: env503, Ferramentas: enriquecer.Ferramentas{Env: env503}, OperacaoAlvo: OpContextoCompacto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rel503.Operacoes[OpContextoCompacto].Estado != EstadoBloqueada || rel503.CodigoSaida() != output.ExitConflict {
		t.Fatalf("B4 HTTP 503 sem --onda deveria bloquear contexto_compacto (exit 4), veio %+v", rel503.Operacoes[OpContextoCompacto])
	}

	// M1: diretório com metacaracteres de glob e espaço `repo[147] com espaco` + split-index!
	gitReal, err := exec.LookPath("git")
	if err == nil {
		repo := filepath.Join(tmp, "repo[147] com espaco")
		_ = os.MkdirAll(repo, 0o755)
		rodar := func(args ...string) {
			cmd := exec.Command(gitReal, append([]string{"-C", repo}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		rodar("init", "-b", "main")
		_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n"), 0o644)
		rodar("add", "a.txt")
		rodar("commit", "-m", "init")
		rodar("update-index", "--split-index")
		ents, _ := os.ReadDir(filepath.Join(repo, ".git"))
		mtimes := map[string]time.Time{}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "sharedindex.") {
				p := filepath.Join(repo, ".git", e.Name())
				if st, err := os.Stat(p); err == nil {
					mtimes[p] = st.ModTime()
				}
			}
		}
		if len(mtimes) == 0 {
			t.Fatalf("esperava arquivo sharedindex.* em %s/.git", repo)
		}
		envGit := func(k string) string {
			if k == "ORQ_GIT_BIN" {
				return gitReal
			}
			return env(k)
		}
		relBr, _ := Executar(context.Background(), Opcoes{
			Env: envGit, Ferramentas: enriquecer.Ferramentas{Env: envGit},
			ContratoDados: contratoBytes, RepoDir: repo, BranchBase: "main", OperacaoAlvo: OpPreCriacaoWorker,
		})
		if relBr.Operacoes[OpPreCriacaoWorker].Estado != EstadoNaoVerificada || relBr.CodigoSaida() != output.ExitConflict {
			t.Fatalf("M1 repo[147] com split-index deveria retornar nao_verificada (exit 4), veio %+v", relBr.Operacoes[OpPreCriacaoWorker])
		}
		for p, mt := range mtimes {
			if st, err := os.Stat(p); err != nil || !st.ModTime().Equal(mt) {
				t.Fatalf("M1: sharedindex %s teve mtime alterado!", p)
			}
		}
	}
}

// TestPreflightMatrizR4_B1_B2_B4_M1 cobre todas as variantes adicionadas na revisão R3:
//   - B1/B2: workspace divergente entre `panes` e `agents`, pane ausente de `panes` (só em `agents`),
//     status `offline`, `--coord` com workspace conflitante -> todos exit 4 e ZERO chamadas a `herdr pane read`;
//     controle positivo com `--ler-pane` faz exatamente 1 leitura física.
//   - B4: HTTP 200 com `{"result":[{}]}` e `{"result":[null]}` em `contexto_compacto` com e sem `--onda` -> exit 4.
//   - M1: clone parcial local (`file://`, `--filter=tree:0 --no-checkout`) -> exit 4 com lacuna
//     `git_clone_parcial_sem_leitura_pura` e contagem de packs estritamente inalterada (`1 -> 1`).
func TestPreflightMatrizR4_B1_B2_B4_M1(t *testing.T) {
	tmp := t.TempDir()
	contratoBytes, _ := json.Marshal(central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
		HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Status:       "selecionado", Onda: "457", Projeto: "orq", US: "TG-147", Papel: "implementacao", Rodada: 4,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true},
		Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
	})

	rodarVarianteHerdr := func(nome string, snap map[string]any, coordNome string, srvURL string, envExtras map[string]string) (Relatorio, int) {
		t.Helper()
		dirV := filepath.Join(tmp, nome)
		_ = os.MkdirAll(dirV, 0o755)
		snapFile := filepath.Join(dirV, "snap.json")
		readLog := filepath.Join(dirV, "reads.log")
		b, _ := json.Marshal(map[string]any{"id": "cli:api:snapshot", "result": map[string]any{"snapshot": snap}})
		_ = os.WriteFile(snapFile, b, 0o600)
		herdrBin := filepath.Join(dirV, "herdr")
		script := fmt.Sprintf("#!/bin/sh\ncase \"$1 $2\" in\n  \"--version \"*) echo \"herdr 0.9.3\" ;;\n  \"api snapshot\") cat \"%s\" ;;\n  \"pane read\") echo read >> \"%s\"; echo \"ok\" ;;\n  *) exit 99 ;;\nesac\n", snapFile, readLog)
		_ = os.WriteFile(herdrBin, []byte(script), 0o755)
		env := func(k string) string {
			if k == "ORQ_HERDR_BIN" {
				return herdrBin
			}
			if k == api.VarServidor && srvURL != "" {
				return srvURL
			}
			if k == "ORQ_TOKEN_MAQUINA" && srvURL != "" {
				return "orqm_tok_r4"
			}
			if k == "ORQ_STATE_DIR" {
				return filepath.Join(dirV, "st")
			}
			if v, ok := envExtras[k]; ok {
				return v
			}
			return ""
		}
		rel, err := Executar(context.Background(), Opcoes{
			Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
			ContratoDados: contratoBytes, CoordNome: coordNome,
			PaneAlvo: "wA:p9C", WorkspaceAlvo: "wA", AgenteAlvo: "tg-147_executor",
			HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium", EsforcoObs: "medium",
			OrigemEvidencia: "sessao", LerPaneTexto: true, OperacaoAlvo: OpEnvioWorker,
		})
		if err != nil {
			t.Fatalf("%s: Executar erro: %v", nome, err)
		}
		reads := 0
		if raw, err := os.ReadFile(readLog); err == nil {
			for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if ln != "" {
					reads++
				}
			}
		}
		return rel, reads
	}

	// B1/B2-1: workspace_id do agente (wB) diverge do pane (wA) -> exit 4 e 0 leituras físicas!
	relWS, readsWS := rodarVarianteHerdr("b1-ws-conflito", map[string]any{
		"panes":  []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"}},
		"agents": []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wB", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"}},
	}, "", "", nil)
	if relWS.CodigoSaida() != output.ExitConflict || readsWS != 0 {
		t.Fatalf("B1/B2 workspace conflitante: esperava exit 4 e 0 reads, veio exit=%d reads=%d op=%+v", relWS.CodigoSaida(), readsWS, relWS.Operacoes[OpEnvioWorker])
	}

	// B1/B2-2: pane ausente de `panes` (presente apenas em `agents`) -> exit 4 e 0 leituras físicas!
	relAus, readsAus := rodarVarianteHerdr("b1-pane-ausente", map[string]any{
		"panes":  []map[string]any{},
		"agents": []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"}},
	}, "", "", nil)
	if relAus.CodigoSaida() != output.ExitConflict || readsAus != 0 {
		t.Fatalf("B1/B2 pane ausente em panes: esperava exit 4 e 0 reads, veio exit=%d reads=%d op=%+v", relAus.CodigoSaida(), readsAus, relAus.Operacoes[OpEnvioWorker])
	}

	// B1/B2-3: status `offline` em panes e agents -> exit 4 e 0 leituras físicas!
	relOff, readsOff := rodarVarianteHerdr("b1-offline", map[string]any{
		"panes":  []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "offline", "name": "tg-147_executor"}},
		"agents": []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "offline", "name": "tg-147_executor"}},
	}, "", "", nil)
	if relOff.CodigoSaida() != output.ExitConflict || readsOff != 0 {
		t.Fatalf("B1/B2 status offline: esperava exit 4 e 0 reads, veio exit=%d reads=%d op=%+v", relOff.CodigoSaida(), readsOff, relOff.Operacoes[OpEnvioWorker])
	}

	// B1/B2-4: --coord com workspace registrado conflitante -> exit 4 e 0 leituras físicas!
	srvCoord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(api.CabecalhoPreflightLeitura, "1")
		if r.URL.Path == api.RotaPreflightVersao {
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(api.InfoServidor{Versao: "teste", API: api.Versao, APIMin: api.VersaoMinima, Schema: 30})
			return
		}
		if r.URL.Path == api.RotaPreflightRPC+"ListarCoords" {
			wsOutro := "wZ"
			paneC := "wA:p1"
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{[]central.Coordenador{{Nome: "coord-x", PaneID: &paneC, WorkspaceID: &wsOutro}}}})
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":[{}]}`))
	}))
	defer srvCoord.Close()
	relCoord, readsCoord := rodarVarianteHerdr("b1-coord-ws", map[string]any{
		"panes": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-x"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"},
		},
		"agents": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-x"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"},
		},
	}, "coord-x", srvCoord.URL, map[string]string{"HERDR_PANE_ID": "wA:p1", "HERDR_WORKSPACE_ID": "wA"})
	if relCoord.CodigoSaida() != output.ExitConflict || readsCoord != 0 {
		t.Fatalf("B1/B2 coord workspace conflitante: esperava exit 4 e 0 reads, veio exit=%d reads=%d op=%+v", relCoord.CodigoSaida(), readsCoord, relCoord.Operacoes[OpEnvioWorker])
	}

	// Controle positivo B1/B2: tudo coerente com --ler-pane -> exit 0 e exatamente 1 leitura física!
	relPos, readsPos := rodarVarianteHerdr("b1-positivo", map[string]any{
		"panes":  []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"}},
		"agents": []map[string]any{{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"}},
	}, "", "", nil)
	if relPos.CodigoSaida() != output.ExitOK || readsPos != 1 {
		t.Fatalf("B1/B2 controle positivo: esperava exit 0 e 1 read, veio exit=%d reads=%d op=%+v", relPos.CodigoSaida(), readsPos, relPos.Operacoes[OpEnvioWorker])
	}

	// B4: HTTP 200 com `{"result":[{}]}` e `{"result":[null]}` em ConsultarContexto (com e sem --onda) -> exit 4!
	for _, payload := range []struct {
		nome string
		body string
	}{
		{"objeto-vazio", `{"result":[{}]}`},
		{"null", `{"result":[null]}`},
		{"onda-errada", `{"result":[{"versao":1,"escopo":"onda","onda":{"id":999}}]}`},
	} {
		srvIncomp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(api.CabecalhoPreflightLeitura, "1")
			if r.URL.Path == api.RotaPreflightVersao {
				if r.Header.Get("Authorization") == "" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(api.InfoServidor{Versao: "teste", API: api.Versao, APIMin: api.VersaoMinima, Schema: 30})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload.body))
		}))
		for _, ondaID := range []int64{0, 1} {
			if payload.nome == "onda-errada" && ondaID == 0 {
				continue
			}
			envB4 := func(k string) string {
				switch k {
				case api.VarServidor:
					return srvIncomp.URL
				case "ORQ_TOKEN_MAQUINA":
					return "orqm_tok_b4"
				case "ORQ_STATE_DIR":
					return filepath.Join(tmp, "st-b4-"+payload.nome)
				}
				return ""
			}
			relB4, err := Executar(context.Background(), Opcoes{
				Env: envB4, Ferramentas: enriquecer.Ferramentas{Env: envB4},
				OndaID: ondaID, OperacaoAlvo: OpContextoCompacto,
			})
			if err != nil {
				t.Fatalf("B4 %s onda=%d: %v", payload.nome, ondaID, err)
			}
			if relB4.CodigoSaida() != output.ExitConflict {
				t.Fatalf("B4 %s onda=%d deveria bloquear com exit 4, veio exit=%d op=%+v", payload.nome, ondaID, relB4.CodigoSaida(), relB4.Operacoes[OpContextoCompacto])
			}
		}
		srvIncomp.Close()
	}

	// M1: clone parcial local (file://, --filter=tree:0 --no-checkout) -> exit 4 sem criar segundo pack!
	gitReal, err := exec.LookPath("git")
	if err == nil {
		origem := filepath.Join(tmp, "origem.git")
		trabalho := filepath.Join(tmp, "trabalho")
		parcial := filepath.Join(tmp, "clone-parcial")
		rodarGitEm := func(dir string, args ...string) {
			cmd := exec.Command(gitReal, append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v em %s: %v\n%s", args, dir, err, out)
			}
		}
		_ = os.MkdirAll(origem, 0o755)
		rodarGitEm(origem, "init", "--bare", "-b", "main")
		rodarGitEm(origem, "config", "uploadpack.allowFilter", "true")
		_ = os.MkdirAll(trabalho, 0o755)
		rodarGitEm(trabalho, "init", "-b", "main")
		_ = os.WriteFile(filepath.Join(trabalho, "a.txt"), []byte("conteudo\n"), 0o644)
		rodarGitEm(trabalho, "add", "a.txt")
		rodarGitEm(trabalho, "commit", "-m", "init")
		rodarGitEm(trabalho, "remote", "add", "origin", "file://"+origem)
		rodarGitEm(trabalho, "push", "-q", "origin", "main")
		if out, err := exec.Command(gitReal, "clone", "-q", "--filter=tree:0", "--no-checkout", "file://"+origem, parcial).CombinedOutput(); err != nil {
			t.Fatalf("clone parcial: %v\n%s", err, out)
		}
		contarPacks := func() int {
			ents, _ := os.ReadDir(filepath.Join(parcial, ".git", "objects", "pack"))
			n := 0
			for _, e := range ents {
				if strings.HasSuffix(e.Name(), ".pack") {
					n++
				}
			}
			return n
		}
		packsAntes := contarPacks()
		envGit := func(k string) string {
			if k == "ORQ_GIT_BIN" {
				return gitReal
			}
			return ""
		}
		relPC, err := Executar(context.Background(), Opcoes{
			Env: envGit, Ferramentas: enriquecer.Ferramentas{Env: envGit},
			ContratoDados: contratoBytes, RepoDir: parcial, BranchBase: "main", OperacaoAlvo: OpPreCriacaoWorker,
		})
		if err != nil {
			t.Fatal(err)
		}
		packsDepois := contarPacks()
		if relPC.Operacoes[OpPreCriacaoWorker].Estado != EstadoNaoVerificada || relPC.CodigoSaida() != output.ExitConflict {
			t.Fatalf("M1 clone parcial deveria retornar nao_verificada (exit 4), veio %+v", relPC.Operacoes[OpPreCriacaoWorker])
		}
		if packsDepois != packsAntes {
			t.Fatalf("M1 clone parcial disparou busca implícita de objetos: packs antes=%d depois=%d", packsAntes, packsDepois)
		}
	}
}

// TestPreflightMatrizR5_B1_B2_B4 cobre integralmente as variantes R5:
//   - B1/B2: coordenador que perdeu o vínculo (pane_id=nil após transferência de titular) -> exit 4 e ZERO leituras físicas;
//     novo titular vinculado -> exit 0 e 1 leitura física quando --ler-pane; divergência de nome/harness em `panes` -> exit 4 e 0 leituras.
//   - B4: respostas parciais construídas (`versao=1,onda.id=1` sem escopo/nome/permissoes; `escopo=us,onda.id=99`; `escopo=onda,onda.id=1` sem permissoes)
//     bloqueiam com exit 4; resposta legítima completa sem US (`us:[]`) com acesso limitado libera com exit 0.
func TestPreflightMatrizR5_B1_B2_B4(t *testing.T) {
	tmp := t.TempDir()
	contratoBytes, _ := json.Marshal(central.ContratoDespacho{
		VersaoContrato: central.VersaoContratoAtual, Politica: "separacao-familias-v1",
		HashPolitica: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Status:       "selecionado", Onda: "457", Projeto: "orq", US: "TG-147", Papel: "implementacao", Rodada: 5,
		EscopoAutorizacao: &central.EscopoAutorizacao{Escopo: "mr-pronta", AliasesAutorizados: []string{"implementacao-padrao"}, ModoAutonomo: true},
		Escolhido:         &central.ModeloContrato{Alias: "implementacao-padrao", Harness: "agy", Modelo: "gemini-4-neon-medium", Esforco: "medium", Familia: "gemini"},
	})

	// Servidor mock com coord-antigo (pane_id=nil, transferido) e coord-novo (pane_id=wA:p1, ws=wA).
	paneCoord := "wA:p1"
	wsCoord := "wA"
	srvCoord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(api.CabecalhoPreflightLeitura, "1")
		if r.URL.Path == api.RotaPreflightVersao {
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(api.InfoServidor{Versao: "teste", API: api.Versao, APIMin: api.VersaoMinima, Schema: 30})
			return
		}
		if r.URL.Path == api.RotaPreflightRPC+"ListarCoords" {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{[]central.Coordenador{
				{Nome: "coord-antigo", PaneID: nil, WorkspaceID: nil},
				{Nome: "coord-novo", PaneID: &paneCoord, WorkspaceID: &wsCoord},
			}}})
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":[{}]}`))
	}))
	defer srvCoord.Close()

	rodarEnvio := func(nome, coordNome string, lerPane bool, snap map[string]any) (Relatorio, int) {
		t.Helper()
		dirV := filepath.Join(tmp, nome)
		_ = os.MkdirAll(dirV, 0o755)
		snapFile := filepath.Join(dirV, "snap.json")
		readLog := filepath.Join(dirV, "reads.log")
		b, _ := json.Marshal(map[string]any{"id": "cli:api:snapshot", "result": map[string]any{"snapshot": snap}})
		_ = os.WriteFile(snapFile, b, 0o600)
		herdrBin := filepath.Join(dirV, "herdr")
		script := fmt.Sprintf("#!/bin/sh\ncase \"$1 $2\" in\n  \"--version \"*) echo \"herdr 0.9.3\" ;;\n  \"api snapshot\") cat \"%s\" ;;\n  \"pane read\") echo read >> \"%s\"; echo \"ok\" ;;\n  *) exit 99 ;;\nesac\n", snapFile, readLog)
		_ = os.WriteFile(herdrBin, []byte(script), 0o755)
		env := func(k string) string {
			switch k {
			case "ORQ_HERDR_BIN":
				return herdrBin
			case api.VarServidor:
				return srvCoord.URL
			case "ORQ_TOKEN_MAQUINA":
				return "orqm_tok_r5"
			case "ORQ_STATE_DIR":
				return filepath.Join(dirV, "st")
			case "HERDR_PANE_ID":
				return "wA:p1"
			case "HERDR_WORKSPACE_ID":
				return "wA"
			}
			return ""
		}
		rel, err := Executar(context.Background(), Opcoes{
			Env: env, Ferramentas: enriquecer.Ferramentas{Env: env},
			ContratoDados: contratoBytes, CoordNome: coordNome,
			PaneAlvo: "wA:p9C", WorkspaceAlvo: "wA", AgenteAlvo: "tg-147_executor",
			HarnessObs: "agy", ModeloObs: "gemini-4-neon-medium", EsforcoObs: "medium",
			OrigemEvidencia: "sessao", LerPaneTexto: lerPane, OperacaoAlvo: OpEnvioWorker,
		})
		if err != nil {
			t.Fatalf("%s: Executar erro: %v", nome, err)
		}
		reads := 0
		if raw, err := os.ReadFile(readLog); err == nil {
			for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if ln != "" {
					reads++
				}
			}
		}
		return rel, reads
	}

	snapPadrao := map[string]any{
		"panes": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-novo"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"},
		},
		"agents": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-novo"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"},
		},
	}

	// B1/B2-1: antigo titular sem vínculo (`pane_id=nil`) -> exit 4 e ZERO leituras físicas!
	relAnt, readsAnt := rodarEnvio("r5-coord-transferido", "coord-antigo", true, snapPadrao)
	if relAnt.CodigoSaida() != output.ExitConflict || readsAnt != 0 {
		t.Fatalf("B1/B2 R5 antigo titular sem vínculo: esperava exit 4 e 0 reads, veio exit=%d reads=%d op=%+v", relAnt.CodigoSaida(), readsAnt, relAnt.Operacoes[OpEnvioWorker])
	}
	// B1/B2-2: novo titular vinculado -> exit 0 e 1 leitura física com --ler-pane (e 0 sem --ler-pane)!
	relNovo, readsNovo := rodarEnvio("r5-coord-novo-ler", "coord-novo", true, snapPadrao)
	if relNovo.CodigoSaida() != output.ExitOK || readsNovo != 1 {
		t.Fatalf("B1/B2 R5 novo titular com --ler-pane: esperava exit 0 e 1 read, veio exit=%d reads=%d op=%+v", relNovo.CodigoSaida(), readsNovo, relNovo.Operacoes[OpEnvioWorker])
	}
	relNovoSem, readsNovoSem := rodarEnvio("r5-coord-novo-sem-ler", "coord-novo", false, snapPadrao)
	if relNovoSem.CodigoSaida() != output.ExitOK || readsNovoSem != 0 {
		t.Fatalf("B1/B2 R5 novo titular sem --ler-pane: esperava exit 0 e 0 reads, veio exit=%d reads=%d", relNovoSem.CodigoSaida(), readsNovoSem)
	}
	// B1/B2-3: divergência de nome em `panes` mascarada por `agents` -> exit 4 e 0 leituras!
	snapDivPane := map[string]any{
		"panes": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-novo"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-999_executor"},
		},
		"agents": []map[string]any{
			{"pane_id": "wA:p1", "workspace_id": "wA", "agent": "codex", "agent_status": "idle", "name": "coord-novo"},
			{"pane_id": "wA:p9C", "workspace_id": "wA", "agent": "agy", "agent_status": "idle", "name": "tg-147_executor"},
		},
	}
	relDivP, readsDivP := rodarEnvio("r5-pane-nome-div", "coord-novo", true, snapDivPane)
	if relDivP.CodigoSaida() != output.ExitConflict || readsDivP != 0 {
		t.Fatalf("B1/B2 R5 nome divergente em panes: esperava exit 4 e 0 reads, veio exit=%d reads=%d", relDivP.CodigoSaida(), readsDivP)
	}

	// B4 (typed.log): respostas parciais construídas bloqueiam (exit 4), e resposta legítima sem US libera (exit 0).
	casosB4 := []struct {
		nome     string
		body     string
		ondaID   int64
		esperado int
	}{
		{"sem-escopo-sem-onda", `{"result":[{"versao":1,"onda":{"id":1}}]}`, 0, output.ExitConflict},
		{"escopo-us-sem-onda", `{"result":[{"versao":1,"escopo":"us","onda":{"id":99}}]}`, 0, output.ExitConflict},
		{"parcial-com-onda", `{"result":[{"versao":1,"escopo":"onda","onda":{"id":1}}]}`, 1, output.ExitConflict},
		{"legitima-sem-us-limitada", `{"result":[{"versao":1,"escopo":"onda","gerado_em":"2026-12-22T00:00:00Z","onda":{"id":1,"nome":"onda-1","autorizacao_ate":"mr-pronta"},"permissoes":{"papel_usuario":"gerente","pode_operar":false,"somente_comunicacao":true},"us":[]}]}`, 1, output.ExitOK},
	}
	for _, tc := range casosB4 {
		srvB4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(api.CabecalhoPreflightLeitura, "1")
			if r.URL.Path == api.RotaPreflightVersao {
				if r.Header.Get("Authorization") == "" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_ = json.NewEncoder(w).Encode(api.InfoServidor{Versao: "teste", API: api.Versao, APIMin: api.VersaoMinima, Schema: 30})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(tc.body))
		}))
		envB4 := func(k string) string {
			switch k {
			case api.VarServidor:
				return srvB4.URL
			case "ORQ_TOKEN_MAQUINA":
				return "orqm_tok_b4_r5"
			case "ORQ_STATE_DIR":
				return filepath.Join(tmp, "st-b4-r5-"+tc.nome)
			}
			return ""
		}
		rel, err := Executar(context.Background(), Opcoes{
			Env: envB4, Ferramentas: enriquecer.Ferramentas{Env: envB4},
			OndaID: tc.ondaID, OperacaoAlvo: OpContextoCompacto,
		})
		srvB4.Close()
		if err != nil {
			t.Fatalf("B4 R5 %s: %v", tc.nome, err)
		}
		if rel.CodigoSaida() != tc.esperado {
			t.Fatalf("B4 R5 %s: esperava exit %d, veio exit %d op=%+v", tc.nome, tc.esperado, rel.CodigoSaida(), rel.Operacoes[OpContextoCompacto])
		}
	}
}
