package despacho_test

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/despacho"
)

func TestR11_ExtrairObservacaoDoPane_CodexAgyLegadoEAdversos(t *testing.T) {
	linhaCodexReal := "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra medium"
	linhaAgyReal := "orq.TG-159 | TG-159 | Gemini Neon (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto"

	catAgy164 := despacho.ParseCatalogoAgyModels(`
agy 1.6.4
gemini-4-neon-low    Gemini Neon (Low)
gemini-4-neon-medium Gemini Neon (Medium)
gemini-4-neon-high   Gemini Neon (High)
gemini-4-neon-xhigh  Gemini Neon (XHigh)
`)
	catAgySemVersao := despacho.ParseCatalogoAgyModels(`
gemini-4-neon-medium Gemini Neon (Medium)
`)
	catAgyVersaoAmbigua := despacho.ParseCatalogoAgyModels(`
agy 1.6.4
agy 1.7.0
gemini-4-neon-medium Gemini Neon (Medium)
`)
	catAgyAmbiguo := despacho.ParseCatalogoAgyModels(`
agy 1.6.4
gemini-4-neon-medium Gemini Neon (Medium)
gemini-5-neon-medium Gemini Neon (Medium)
`)

	casos := []struct {
		nome    string
		vis     string
		opts    despacho.OpcoesObservacaoPane
		estado  despacho.EstadoObservacaoModelo
		modelo  string
		esforco string
		fonte   string
	}{
		{
			nome:    "codex_real_exato",
			vis:     "conversa anterior\n" + linhaCodexReal + "\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:    "codex_real_modelo_primeiro_e_0_out_por_ultimo",
			vis:     "GPT-6.3 Astra medium · … · main · Approve for me · Context 100% left · weekly 92% left · 0 in · 0 out\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:    "codex_real_modelo_no_meio_com_0_out",
			vis:     "~/Projetos/orq · TG-159 · GPT-6.3 Astra medium · Context 10% used · weekly 97% left · 0 in · 0 out\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_real_modelo_primeiro_com_atalhos_e_aviso",
			vis: "GPT-6.3 Astra medium · … · main · Approve for me · Context 100% left · weekly 92% left · 0 in · 0 out\n" +
				"  ← for agents · ? for shortcuts                                           ⚠ 1 warning · f2 to view\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:   "codex_dois_candidatos_inicio_e_fim_ambiguo",
			vis:    "GPT-6.3 Astra high · … · main · Context 100% left · GPT-6.3 Astra medium\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAmbigua,
			fonte:  "rodape_codex",
		},
		{
			nome:   "codex_modelo_truncado_no_inicio_invalido",
			vis:    "GPT-6.3… · … · main · Context 100% left · weekly 92% left · 0 in · 0 out\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloInvalida,
			fonte:  "rodape_codex",
		},
		{
			nome:   "codex_sem_modelo_com_caminho_gpt_e_branch_gpt_fix_nao_da_falso_positivo",
			vis:    "~/gpt-6.3-astra/repo · gpt-fix · Approve for me · Context 100% left · weekly 92% left · 0 in · 0 out\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloInvalida,
			fonte:  "rodape_codex",
		},
		{
			nome: "codex_real_atalhos_com_aviso_singular_f2",
			vis: "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 41% used · weekly 97% left · GPT-6.3 Astra medium\n" +
				"  ← for agents · ? for shortcuts                                           ⚠ 1 warning · f2 to view\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_real_atalhos_com_avisos_plural_e_quebra_pty",
			vis: "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 41% used · weekly 97% le\n" +
				"ft · GPT-6.3 Astra medium\n" +
				"  ← for agents · ? for shortcuts\n" +
				"  ⚠ 3 warnings · f2 to view\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_atalhos_com_mensagem_arbitraria_recusada",
			vis: "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 41% used · weekly 97% left · GPT-6.3 Astra medium\n" +
				"  ← for agents · ? for shortcuts   mensagem arbitraria de conversa\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome: "codex_real_4_linhas_com_atalhos_na_base",
			vis: "› Ask Codex to do anything\n" +
				"\n" +
				"  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 10% used · weekly 97% left · GPT-6.3 Astra medium\n" +
				"  ← for agents · ? for shortcuts\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_real_4_linhas_quebrado_80_colunas_com_atalhos",
			vis: "› Ask Codex to do anything\n" +
				"\n" +
				"  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 10% used · weekly 97% le\n" +
				"ft · GPT-6.3 Astra medium\n" +
				"  ← for agents · ? for shortcuts\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_real_quebra_interna_no_esforco_me_dium_com_atalhos",
			vis: "› Ask Codex to do anything\n" +
				"\n" +
				"  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra me\n" +
				"dium\n" +
				"  ← for agents · ? for shortcuts\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome: "codex_real_quebra_interna_no_modelo_as_tra_medium",
			vis: "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 As\n" +
				"tra medium\n" +
				"  ← for agents · ? for shortcuts\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:   "codex_conversa_citada_com_prompt_recusada",
			vis:    "› Copie a linha: Context 4% used · GPT-6.3 Astra medium\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:   "codex_dois_candidatos_na_mesma_linha_ambiguo",
			vis:    "~/orq · TG-159 · Context 4% used · GPT-6.3 Astra high · GPT-6.3 Astra medium\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAmbigua,
			fonte:  "rodape_codex",
		},
		{
			nome:    "agy_catalogo_sem_versao_no_artefato_recusa",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgySemVersao, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloAusente,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "agy_catalogo_versao_ambigua_no_artefato_recusa",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgyVersaoAmbigua, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloAmbigua,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "codex_real_quebrado_80_colunas_pty",
			vis:     "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% lef\nt · GPT-6.3 Astra medium\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:    "agy_real_quebrado_80_colunas_pty",
			vis:     "orq.TG-159 | TG-159 | Gemini Neon (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (\n28/12 08:17) | auto\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gemini-4-neon-medium",
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "codex_real_com_ansi_osc",
			vis:     "\x1b]7501;state=idle\x07\x1b[2m" + linhaCodexReal + "\x1b[0m\r\n",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:    "codex_variante_mini_nao_trunca_por_prefixo",
			vis:     "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra Mini medium",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra-mini",
			esforco: "medium",
			fonte:   "rodape_codex",
		},
		{
			nome:    "codex_esforco_high",
			vis:     "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra high",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "high",
			fonte:   "rodape_codex",
		},
		{
			nome:    "codex_sem_esforco",
			vis:     "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra",
			opts:    despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gpt-6.3-astra",
			esforco: "",
			fonte:   "rodape_codex",
		},
		{
			nome:   "codex_rodape_antigo_seguido_de_conversa_nao_ressuscita",
			vis:    linhaCodexReal + "\nNova mensagem de conversa sem rodapé na base\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:   "agy_rodape_antigo_seguido_de_conversa_nao_ressuscita",
			vis:    linhaAgyReal + "\nSaída de comando posterior sem barra de estado\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: "1.6.4"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:   "codex_rodape_antigo_seguido_de_truncado_nao_ressuscita",
			vis:    linhaCodexReal + "\nmais saida\n  ~/repo · TG-159 · Context 8% used · weekly 95% left · GPT-6.3…\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloInvalida,
			fonte:  "rodape_codex",
		},
		{
			nome:   "codex_rodape_antigo_seguido_de_cortado_sem_modelo",
			vis:    linhaCodexReal + "\noutput\n  ~/repo · TG-159 · Context 9% used · weekly 94% left\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloInvalida,
			fonte:  "rodape_codex",
		},
		{
			nome:   "codex_dois_candidatos_ativos_esforcos_distintos",
			vis:    linhaCodexReal + "\n  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra high\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAmbigua,
		},
		{
			nome:   "id_solto_em_conversa_e_argv_nao_comprova",
			vis:    "$ codex --model gpt-6.3-astra\nUsing gpt-6.3-astra medium in conversation\n> model: gpt-6.3-astra\n\"model: gpt-6.3-astra\"\n",
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:   "isolamento_harness_agy_em_pane_codex_ignorado",
			vis:    linhaAgyReal,
			opts:   despacho.OpcoesObservacaoPane{Harness: "codex", CatalogoAgy: catAgy164, VersaoAgy: "1.6.4"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:   "isolamento_harness_codex_em_pane_agy_ignorado",
			vis:    linhaCodexReal,
			opts:   despacho.OpcoesObservacaoPane{Harness: "agy"},
			estado: despacho.ObsModeloAusente,
		},
		{
			nome:    "agy_real_sem_catalogo_bloqueia_e_extrai_esforco",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy"},
			estado:  despacho.ObsModeloAusente,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "agy_real_versao_desconhecida_recusa_catalogo",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: "1.7.0"},
			estado:  despacho.ObsModeloAusente,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "agy_real_catalogo_ambiguo_recusa",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgyAmbiguo, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloAmbigua,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "agy_real_catalogo_verificado_unico",
			vis:     linhaAgyReal,
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloValida,
			modelo:  "gemini-4-neon-medium",
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "agy_variante_nao_catalogada_recusa",
			vis:     "orq.TG-159 | TG-159 | Gemini Carbon (Medium) | Ctx: 10% | auto",
			opts:    despacho.OpcoesObservacaoPane{Harness: "agy", CatalogoAgy: catAgy164, VersaoAgy: "1.6.4"},
			estado:  despacho.ObsModeloAusente,
			esforco: "medium",
			fonte:   "rodape_agy",
		},
		{
			nome:    "legado_claude_active_model",
			vis:     "active model: claude-opus-5-5 high",
			opts:    despacho.OpcoesObservacaoPane{Harness: "claude"},
			estado:  despacho.ObsModeloValida,
			modelo:  "claude-opus-5-5",
			esforco: "high",
			fonte:   "rotulo_explicito",
		},
		{
			nome:    "legado_deepseek_modelo_ativo",
			vis:     "modelo ativo: deepseek-v4.1-flash effort: medium",
			opts:    despacho.OpcoesObservacaoPane{Harness: "opencode"},
			estado:  despacho.ObsModeloValida,
			modelo:  "deepseek-v4.1-flash",
			esforco: "medium",
			fonte:   "rotulo_explicito",
		},
		{
			nome:    "legado_glm_model",
			vis:     "model: glm-5",
			opts:    despacho.OpcoesObservacaoPane{Harness: "opencode"},
			estado:  despacho.ObsModeloValida,
			modelo:  "glm-5",
			esforco: "",
			fonte:   "rotulo_explicito",
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			got := despacho.ExtrairObservacaoDoPane(tc.vis, tc.opts)
			if got.Estado != tc.estado || got.Modelo != tc.modelo || got.Esforco != tc.esforco {
				t.Fatalf("got=%+v, quero estado=%q modelo=%q esforco=%q", got, tc.estado, tc.modelo, tc.esforco)
			}
			if tc.fonte != "" && got.Fonte != tc.fonte {
				t.Fatalf("fonte=%q, quero %q (got=%+v)", got.Fonte, tc.fonte, got)
			}
		})
	}

	// Wrapper legado ExtrairModeloDoPane deve extrair ID completo da linha real Codex.
	if got := despacho.ExtrairModeloDoPane(linhaCodexReal); got != "gpt-6.3-astra" {
		t.Fatalf("ExtrairModeloDoPane(codex real) = %q, quero gpt-6.3-astra", got)
	}
	if got := despacho.ExtrairModeloDoPane(linhaAgyReal); got != "" {
		t.Fatalf("ExtrairModeloDoPane(agy sem catalogo) = %q, quero vazio", got)
	}
}

func TestR11_ExecutarDespacho_EsforcoObrigatorioFlagHistoricoEZeroPrompts(t *testing.T) {
	ctx, st, coord, onda, u, raizes := setupTesteFluxo(t)
	sha := strings.Repeat("c", 40)
	linhaCodexMed := "  ~/Projetos/Basis/github/orq.TG-159 · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra medium"
	linhaAgyMed := "orq.TG-159 | TG-159 | Gemini Neon (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto"

	// 1. Controle positivo: Codex real sem ModeloObservado nem EsforcoObservado entrega 1 prompt.
	hOK := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  linhaCodexMed,
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	resOK, err := despacho.ExecutarDespacho(ctx, st, &coord, despacho.Adaptadores{
		Herdr: hOK, Git: &fakeGit{headSHA: sha, branch: "TG-159"},
	}, despacho.OpcoesExecutar{
		US: u, OndaID: onda.ID, Rodada: 1, Papel: "revisao", Tentativa: 1, TitularExecucao: "r11-ok",
		SHA:         sha,
		Contrato:    contratoPadrao(u, "revisao", 1, sha, "codex", "gpt-6.3-astra", "gpt", "medium", []string{"gemini"}),
		WorkspaceID: "wA", AgenteNome: "tg-159_revisor", PromptTexto: "Revisar R1", RaizesLimpeza: raizes,
	})
	if err != nil || !resOK.PromptEnviado || hOK.prompts.Load() != 1 {
		t.Fatalf("positivo Codex real falhou: res=%+v err=%v prompts=%d", resOK, err, hOK.prompts.Load())
	}

	// 2. Controles negativos: todos devem recusar com 0 prompts.
	adversos := []struct {
		nome     string
		vis      string
		harness  string
		modContr string
		famContr string
		esfContr string
		modFlag  string
		esfFlag  string
		errSub   string
	}{
		{
			nome:     "contrato_igual_prefixo_recusa_variante_completa",
			vis:      linhaCodexMed,
			harness:  "codex",
			modContr: "gpt-6.3",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "divergencia_modelo",
		},
		{
			nome:     "variante_mini_recusada",
			vis:      "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra Mini medium",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "divergencia_modelo",
		},
		{
			nome:     "esforco_high_diverge_de_medium_sem_copia_do_contrato",
			vis:      "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra high",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "divergencia_modelo",
		},
		{
			nome:     "esforco_ausente_no_pane_recusa_quando_contratado",
			vis:      "  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "divergencia_modelo",
		},
		{
			nome:     "codex_rodape_antigo_seguido_de_conversa_sem_flag_recusa",
			vis:      linhaCodexMed + "\nResposta de conversa posterior sem rodapé ativo\n",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "modelo_nao_observado",
		},
		{
			nome:     "flag_coincidente_so_com_historico_com_rodape_truncado",
			vis:      linhaCodexMed + "\nsaida\n  ~/repo · TG-159 · Context 9% used · weekly 90% left · GPT-6.3…",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			modFlag:  "gpt-6.3-astra",
			esfFlag:  "medium",
			errSub:   "modelo_invalido",
		},
		{
			nome:     "flag_coincidente_so_com_historico_com_rodape_high",
			vis:      linhaCodexMed + "\nsaida\n  ~/repo · TG-159 · Context 9% used · weekly 90% left · GPT-6.3 Astra high",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			modFlag:  "gpt-6.3-astra",
			esfFlag:  "medium",
			errSub:   "modelo_contraditorio",
		},
		{
			nome:     "flag_nao_apaga_ambiguidade_ativa",
			vis:      linhaCodexMed + "\n  ~/repo · TG-159 · Context 4% used · weekly 97% left · GPT-6.3 Astra high",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			modFlag:  "gpt-6.3-astra",
			esfFlag:  "medium",
			errSub:   "modelo_ambiguo",
		},
		{
			nome:     "agy_sem_catalogo_nem_flag_recusa",
			vis:      linhaAgyMed,
			harness:  "agy",
			modContr: "gemini-4-neon-medium",
			famContr: "gemini",
			esfContr: "medium",
			errSub:   "modelo_nao_observado",
		},
		{
			nome:     "agy_assistido_manual_variante_neon_pro_contradiz_neon",
			vis:      "orq.TG-159 | TG-159 | Gemini Neon Pro (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto",
			harness:  "agy",
			modContr: "gemini-4-neon-medium",
			famContr: "gemini",
			esfContr: "medium",
			modFlag:  "gemini-4-neon-medium",
			errSub:   "modelo_contraditorio",
		},
		{
			nome:     "agy_assistido_manual_esforco_high_na_barra_contradiz_id_medium",
			vis:      "orq.TG-159 | TG-159 | Gemini Neon (High) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto",
			harness:  "agy",
			modContr: "gemini-4-neon-medium",
			famContr: "gemini",
			esfContr: "medium",
			modFlag:  "gemini-4-neon-medium",
			errSub:   "modelo_contraditorio",
		},
		{
			nome:     "codex_conversa_citada_recusa_zero_prompts",
			vis:      "› Copie a linha: Context 4% used · GPT-6.3 Astra medium",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "modelo_nao_observado",
		},
		{
			nome:     "codex_dois_candidatos_mesma_linha_recusa_zero_prompts",
			vis:      "~/orq · TG-159 · Context 4% used · GPT-6.3 Astra high · GPT-6.3 Astra medium",
			harness:  "codex",
			modContr: "gpt-6.3-astra",
			famContr: "gpt",
			esfContr: "medium",
			errSub:   "modelo_ambiguo",
		},
		{
			nome:     "agy_assistido_claude_opus_5_4_contradiz_5_5",
			vis:      "orq.TG-159 | TG-159 | Claude Opus 5.4 (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto",
			harness:  "agy",
			modContr: "claude-opus-5-5-medium",
			famContr: "claude",
			esfContr: "medium",
			modFlag:  "claude-opus-5-5-medium",
			errSub:   "modelo_contraditorio",
		},
		{
			nome:     "agy_assistido_manual_esforco_contraditorio_recusa",
			vis:      linhaAgyMed,
			harness:  "agy",
			modContr: "gemini-4-neon-medium",
			famContr: "gemini",
			esfContr: "medium",
			modFlag:  "gemini-4-neon-medium",
			esfFlag:  "high",
			errSub:   "modelo_contraditorio",
		},
	}

	for i, tc := range adversos {
		t.Run(tc.nome, func(t *testing.T) {
			ctxA, stA, coordA, ondaA, uA, raizesA := setupTesteFluxo(t)
			h := &fakeHerdr{
				suportaSessao: true,
				textoVisivel:  tc.vis,
				snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
			}
			papel := "revisao"
			execFams := []string{"gemini"}
			if tc.harness == "agy" {
				papel = "implementacao"
				execFams = nil
			}
			_, err := despacho.ExecutarDespacho(ctxA, stA, &coordA, despacho.Adaptadores{
				Herdr: h, Git: &fakeGit{headSHA: sha, branch: "TG-159"},
			}, despacho.OpcoesExecutar{
				US: uA, OndaID: ondaA.ID, Rodada: i + 1, Papel: papel, Tentativa: 1, TitularExecucao: "r11-adv",
				SHA:              sha,
				Contrato:         contratoPadrao(uA, papel, i+1, sha, tc.harness, tc.modContr, tc.famContr, tc.esfContr, execFams),
				ModeloObservado:  tc.modFlag,
				EsforcoObservado: tc.esfFlag,
				WorkspaceID:      "wA", AgenteNome: "tg-159_worker", PromptTexto: "Prompt proibido", RaizesLimpeza: raizesA,
			})
			if err == nil || !strings.Contains(err.Error(), tc.errSub) {
				t.Fatalf("esperava erro contendo %q, obtive: %v", tc.errSub, err)
			}
			if h.prompts.Load() != 0 {
				t.Fatalf("controle adverso %s enviou %d prompts (esperado 0)", tc.nome, h.prompts.Load())
			}
		})
	}

	// 3. Preservação da conferência manual assistida no agy (como na D8 etapa 2):
	// tela mostra Gemini Neon (Medium), sem catálogo, mas com --modelo-observado gemini-4-neon-medium -> passa!
	ctxM, stM, coordM, ondaM, uM, raizesM := setupTesteFluxo(t)
	hMan := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  linhaAgyMed,
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	resMan, err := despacho.ExecutarDespacho(ctxM, stM, &coordM, despacho.Adaptadores{
		Herdr: hMan, Git: &fakeGit{headSHA: sha, branch: "TG-159"},
	}, despacho.OpcoesExecutar{
		US: uM, OndaID: ondaM.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "r11-man",
		SHA:             sha,
		Contrato:        contratoPadrao(uM, "implementacao", 1, sha, "agy", "gemini-4-neon-medium", "gemini", "medium", nil),
		ModeloObservado: "gemini-4-neon-medium",
		WorkspaceID:     "wA", AgenteNome: "tg-159_executor", PromptTexto: "Executar manual assistido", RaizesLimpeza: raizesM,
	})
	if err != nil || !resMan.PromptEnviado || hMan.prompts.Load() != 1 {
		t.Fatalf("assistência manual legítima no agy deveria passar: res=%+v err=%v prompts=%d", resMan, err, hMan.prompts.Load())
	}

	// 4. Assistência manual legítima para variante numérica explícita no agy (Menor 1 R13):
	// Claude Opus 5.5 (Medium) + --modelo-observado claude-opus-5-5-medium sem catálogo -> passa!
	ctxC, stC, coordC, ondaC, uC, raizesC := setupTesteFluxo(t)
	hClaude := &fakeHerdr{
		suportaSessao: true,
		textoVisivel:  "orq.TG-159 | TG-159 | Claude Opus 5.5 (Medium) | Ctx: 13.8% | 5h: 9.4% | Week: 31% (28/12 08:17) | auto",
		snapshot:      despacho.HerdrSnapshot{Workspaces: []despacho.HerdrWorkspace{{ID: "wA"}}},
	}
	resCl, err := despacho.ExecutarDespacho(ctxC, stC, &coordC, despacho.Adaptadores{
		Herdr: hClaude, Git: &fakeGit{headSHA: sha, branch: "TG-159"},
	}, despacho.OpcoesExecutar{
		US: uC, OndaID: ondaC.ID, Rodada: 1, Papel: "implementacao", Tentativa: 1, TitularExecucao: "r13-claude",
		SHA:             sha,
		Contrato:        contratoPadrao(uC, "implementacao", 1, sha, "agy", "claude-opus-5-5-medium", "claude", "medium", nil),
		ModeloObservado: "claude-opus-5-5-medium",
		WorkspaceID:     "wA", AgenteNome: "tg-159_executor", PromptTexto: "Executar Claude 5.5 assistido", RaizesLimpeza: raizesC,
	})
	if err != nil || !resCl.PromptEnviado || hClaude.prompts.Load() != 1 {
		t.Fatalf("assistência manual Claude Opus 5.5 (Medium) deveria passar: res=%+v err=%v prompts=%d", resCl, err, hClaude.prompts.Load())
	}
}
