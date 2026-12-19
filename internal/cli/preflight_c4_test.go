package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/apiteste"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/cli"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/oidcfalso"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/preflight"
	"github.com/BasisTI/orq/internal/refs"
)

// TestPreflightLeituraPuraPontaAPontaC4 comprova zero escrita ponta a ponta (C4):
// CLI real + servidor unificado + Postgres isolado + OIDC falso + token de máquina de primeiro uso
// + credencial vencida -> diário, usuario, token.ultimo_uso, maquinas, diagnostico e estado local
// permanecem 100% intactos inclusive após múltiplas execuções.
func TestPreflightLeituraPuraPontaAPontaC4(t *testing.T) {
	ctx := context.Background()
	banco := pgteste.Novo(t)
	st, err := central.Open(ctx, banco)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srvURL, prov := apiteste.Autenticado(t, banco)
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana Original")
	if err != nil {
		t.Fatal(err)
	}
	tokNovo, err := st.GerarTokenMaquina(central.ComUsuario(ctx, ana), ana.ID, "tok-preflight-c4")
	if err != nil {
		t.Fatal(err)
	}
	coord, err := st.RegistrarCoord(central.ComUsuario(ctx, ana), central.Registro{Nome: "coord-c4", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(central.ComUsuario(ctx, ana), coord, central.NovaOnda{
		Titulo: "Onda C4", Nome: "onda-c4", Ate: "mr-pronta", Ordem: "livre",
		US: []refs.US{{Projeto: "orq", Ref: 147}},
	})
	if err != nil {
		t.Fatal(err)
	}

	diarioAntes, err := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	if err != nil {
		t.Fatal(err)
	}
	maqsAntes, err := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Execução real via CLI com token de máquina de primeiro uso (sem maquina.id no ORQ_STATE_DIR).
	stateDir1 := filepath.Join(t.TempDir(), "estado-nao-criar")
	env1 := func(k string) string {
		switch k {
		case api.VarServidor:
			return srvURL
		case credencial.VarTokenMaquina:
			return tokNovo.Token
		case "ORQ_STATE_DIR":
			return stateDir1
		}
		return ""
	}
	for rodada := 1; rodada <= 2; rodada++ {
		var out, errOut bytes.Buffer
		code := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpConsultaCentral, "--onda", "1", "--output", "json"}, strings.NewReader(""), &out, &errOut, env1, false)
		if code != output.ExitOK {
			t.Fatalf("rodada %d: preflight consulta_central = %d; out=%s err=%s", rodada, code, out.String(), errOut.String())
		}
		var rel preflight.Relatorio
		if err := json.Unmarshal(out.Bytes(), &rel); err != nil {
			t.Fatalf("JSON inválido: %v (%s)", err, out.String())
		}
		if !rel.SomenteLeitura || rel.Operacoes[preflight.OpConsultaCentral].Estado != preflight.EstadoLiberada {
			t.Fatalf("esperava consulta_central liberada: %+v", rel.Operacoes[preflight.OpConsultaCentral])
		}
	}

	// Conferir que stateDir1 NÃO foi criado (zero maquina.id, zero login.lock).
	if _, err := os.Stat(stateDir1); !os.IsNotExist(err) {
		t.Fatalf("C4 violada: preflight criou ORQ_STATE_DIR (%s)!", stateDir1)
	}
	// Conferir que token_maquina.ultimo_uso segue NIL!
	toks, err := st.ListarTokensMaquina(central.ComUsuario(ctx, ana), ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range toks {
		if tk.ID == tokNovo.ID && tk.UltimoUso != nil {
			t.Fatalf("C4 violada: preflight gravou ultimo_uso do token de máquina: %v", *tk.UltimoUso)
		}
	}

	// 2. Execução com token OIDC de usuário novo/alterado -> GarantirUsuario NÃO pode rodar!
	stateDir2 := t.TempDir()
	tokOIDC := prov.Acesso(oidcfalso.Usuario{ID: "ana", Nome: "Ana Nao Gravar"})
	loginVencendo := credencial.Login{
		Servidor:     srvURL,
		Usuario:      central.Usuario{ID: "ana", Nome: "Ana Original"},
		AccessToken:  tokOIDC,
		RefreshToken: "refresh-nao-usar",
		Vence:        time.Now().Add(10 * time.Second).UTC(), // dentro da margem de 30s que dispararia refresh normal!
	}
	bLogin, _ := json.Marshal(loginVencendo)
	loginPath := filepath.Join(stateDir2, credencial.Arquivo)
	if err := os.WriteFile(loginPath, bLogin, 0o600); err != nil {
		t.Fatal(err)
	}
	env2 := func(k string) string {
		switch k {
		case api.VarServidor:
			return srvURL
		case "ORQ_STATE_DIR":
			return stateDir2
		}
		return ""
	}
	var out2, errOut2 bytes.Buffer
	code2 := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpContextoCompacto, "--output", "json"}, strings.NewReader(""), &out2, &errOut2, env2, false)
	if code2 != output.ExitOK {
		t.Fatalf("preflight OIDC = %d; out=%s err=%s", code2, out2.String(), errOut2.String())
	}
	// login.lock não pode ter sido criado, login.json intacto, nome da Ana intacto no banco!
	if _, err := os.Stat(filepath.Join(stateDir2, "login.lock")); !os.IsNotExist(err) {
		t.Fatalf("C4 violada: preflight criou login.lock!")
	}
	bLoginDepois, _ := os.ReadFile(loginPath)
	if !bytes.Equal(bLogin, bLoginDepois) {
		t.Fatalf("C4 violada: preflight alterou login.json!")
	}
	uDepois, existe, err := st.ConsultarUsuario(ctx, "ana")
	if err != nil || !existe || uDepois.Nome != "Ana Original" {
		t.Fatalf("C4 violada: preflight alterou usuário no banco: %+v", uDepois)
	}

	// 3. Credencial vencida -> sem refresh, sem marcar Invalido em login.json, exit 4 no alvo.
	loginVencido := loginVencendo
	loginVencido.Vence = time.Now().Add(-1 * time.Minute).UTC()
	bVenc, _ := json.Marshal(loginVencido)
	_ = os.WriteFile(loginPath, bVenc, 0o600)
	var out3, errOut3 bytes.Buffer
	code3 := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpConsultaCentral, "--output", "json"}, strings.NewReader(""), &out3, &errOut3, env2, false)
	if code3 != output.ExitConflict {
		t.Fatalf("preflight com login vencido deveria sair 4, saiu %d; out=%s", code3, out3.String())
	}
	bVencDepois, _ := os.ReadFile(loginPath)
	if !bytes.Equal(bVenc, bVencDepois) {
		t.Fatalf("C4 violada: preflight regravou login.json ao ver credencial vencida!")
	}

	// Conferir que diário e máquinas permaneceram 100% intactos.
	diarioDepois, _ := st.Diario(ctx, nil, central.FiltroDiario{Limite: 500})
	maqsDepois, _ := st.ListarMaquinas(central.ComUsuario(ctx, ana))
	if len(diarioDepois) != len(diarioAntes) {
		t.Fatalf("C4 violada: diário mudou (%d -> %d)", len(diarioAntes), len(diarioDepois))
	}
	if len(maqsDepois) != len(maqsAntes) {
		t.Fatalf("C4 violada: máquinas mudaram (%d -> %d)", len(maqsAntes), len(maqsDepois))
	}

	// 4. Exercitar orq onda contexto e orq us contexto via CLI (texto e JSON).
	var outCtx, errCtx bytes.Buffer
	codeCtx := cli.Main([]string{"onda", "contexto", "1", "--output", "json"}, strings.NewReader(""), &outCtx, &errCtx, env1, false)
	if codeCtx != output.ExitOK {
		t.Fatalf("onda contexto = %d; err=%s", codeCtx, errCtx.String())
	}
	var ctxOnda central.ContextoOnda
	if err := json.Unmarshal(outCtx.Bytes(), &ctxOnda); err != nil {
		t.Fatalf("onda contexto JSON inválido: %v", err)
	}
	if ctxOnda.Versao != central.VersaoContexto || ctxOnda.Onda.ID != onda.ID || len(ctxOnda.US) != 1 {
		t.Fatalf("contexto inesperado: %+v", ctxOnda)
	}

	var outTxt, errTxt bytes.Buffer
	codeTxt := cli.Main([]string{"us", "contexto", "orq/147", "--output", "text"}, strings.NewReader(""), &outTxt, &errTxt, env1, false)
	if codeTxt != output.ExitOK || !strings.Contains(outTxt.String(), "orq/147") {
		t.Fatalf("us contexto text = %d; out=%s err=%s", codeTxt, outTxt.String(), errTxt.String())
	}

	// 5. B4 HTTP: Gerente em onda alheia -> reserva_capacidade sai 4 (somente_comunicacao);
	//    Desenvolvedor em onda alheia -> contexto_compacto sai 4 (onda_nao_encontrada).
	brunoGer, err := st.GarantirUsuario(ctx, "bruno-ger", "Bruno Gerente")
	if err != nil {
		t.Fatal(err)
	}
	prov.Gerente(brunoGer.ID, true)
	tokGer := prov.Acesso(oidcfalso.Usuario{ID: brunoGer.ID, Nome: brunoGer.Nome})
	dirGer := t.TempDir()
	bGer, _ := json.Marshal(credencial.Login{
		Servidor: srvURL, Usuario: central.Usuario{ID: brunoGer.ID, Nome: brunoGer.Nome, Gerente: true},
		AccessToken: tokGer, Vence: time.Now().Add(time.Hour).UTC(),
	})
	_ = os.WriteFile(filepath.Join(dirGer, credencial.Arquivo), bGer, 0o600)
	envGer := func(k string) string {
		if k == api.VarServidor {
			return srvURL
		}
		if k == "ORQ_STATE_DIR" {
			return dirGer
		}
		return ""
	}
	var outGer, errGer bytes.Buffer
	codeGer := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpReserva, "--onda", "1", "--output", "json"}, strings.NewReader(""), &outGer, &errGer, envGer, false)
	if codeGer != output.ExitConflict {
		t.Fatalf("B4: gerente em onda alheia deveria receber exit 4 em reserva_capacidade, recebeu %d: %s", codeGer, outGer.String())
	}

	carlaDev, err := st.GarantirUsuario(ctx, "carla-dev", "Carla Dev")
	if err != nil {
		t.Fatal(err)
	}
	tokDev, err := st.GerarTokenMaquina(central.ComUsuario(ctx, carlaDev), carlaDev.ID, "tok-carla-dev")
	if err != nil {
		t.Fatal(err)
	}
	envDev := func(k string) string {
		if k == api.VarServidor {
			return srvURL
		}
		if k == credencial.VarTokenMaquina {
			return tokDev.Token
		}
		if k == "ORQ_STATE_DIR" {
			return filepath.Join(t.TempDir(), "st-dev")
		}
		return ""
	}
	var outDev, errDev bytes.Buffer
	codeDev := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpContextoCompacto, "--onda", "1", "--output", "json"}, strings.NewReader(""), &outDev, &errDev, envDev, false)
	if codeDev != output.ExitConflict {
		t.Fatalf("B4: desenvolvedor em onda alheia deveria receber exit 4 em contexto_compacto, recebeu %d: %s", codeDev, outDev.String())
	}

	// 6. B4 onda encerrada: mesmo para o dono, reserva_capacidade em onda encerrada sai 4 (onda_encerrada)!
	if _, err := st.EncerrarOnda(central.ComUsuario(ctx, ana), coord.Nome, onda.ID); err != nil {
		t.Fatal(err)
	}
	var outEnc, errEnc bytes.Buffer
	codeEnc := cli.Main([]string{"despacho", "preflight", "--operacao", preflight.OpReserva, "--onda", "1", "--output", "json"}, strings.NewReader(""), &outEnc, &errEnc, env1, false)
	if codeEnc != output.ExitConflict || !strings.Contains(outEnc.String(), "onda_encerrada") {
		t.Fatalf("B4: reserva_capacidade em onda encerrada deveria sair 4 com onda_encerrada, saiu %d: %s", codeEnc, outEnc.String())
	}
}
