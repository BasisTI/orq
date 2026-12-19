package preflight

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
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
