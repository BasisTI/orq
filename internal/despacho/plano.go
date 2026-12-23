package despacho

import (
	"context"
	"fmt"
	"strings"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// OpcoesPlanoDespacho configura o plano estritamente somente leitura de um despacho.
type OpcoesPlanoDespacho struct {
	US             refs.US
	OndaID         int64
	Ciclo          *int
	Rodada         int
	Papel          string
	Tentativa      int
	VersaoEntrega  int
	PRURL          string
	SHA            string
	RepoDir        string
	WorktreeDir    string
	WorkspaceID    string
	Contrato       *central.ContratoDespacho
	PedidoSeletor  *PedidoSeletor
	PacoteHash     string
	ExigePrevia    bool
	PreviaAprovada bool
}

// ResultadoPlanoDespacho é a saída consolidada (somente leitura) de `orq despacho plano`.
type ResultadoPlanoDespacho struct {
	SomenteLeitura  bool                      `json:"somente_leitura"`
	Elegivel        bool                      `json:"elegivel"`
	Central         central.PlanoDespacho     `json:"central"`
	Contrato        *central.ContratoDespacho `json:"contrato,omitempty"`
	HeadLocal       string                    `json:"head_local,omitempty"`
	BranchLocal     string                    `json:"branch_local,omitempty"`
	WorkspaceOK     bool                      `json:"workspace_ok"`
	EtapasPrevistas []string                  `json:"etapas_previstas"`
	Bloqueios       []central.BloqueioFluxo   `json:"bloqueios,omitempty"`
	Lacunas         []string                  `json:"lacunas,omitempty"`
}

// PlanejarDespacho executa exclusivamente leituras (Store via rota pura, Git --no-optional-locks,
// Herdr snapshot, seletor sem --saida) sem mutar banco, disco, Git ou Herdr.
func PlanejarDespacho(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesPlanoDespacho) (ResultadoPlanoDespacho, error) {
	if opts.Rodada < 1 {
		return ResultadoPlanoDespacho{}, erroUso("--rodada precisa ser 1 ou mais", "")
	}
	if opts.Tentativa < 1 {
		opts.Tentativa = 1
	}
	if opts.VersaoEntrega < 1 {
		opts.VersaoEntrega = 1
	}
	out := ResultadoPlanoDespacho{
		SomenteLeitura: true,
		Elegivel:       true,
		EtapasPrevistas: []string{
			"revalidar_contrato_e_central",
			"reservar_capacidade_e_vincular_despacho",
			"preparar_ou_reutilizar_worktree",
			"gravar_recursos_e_pacote",
			"preparar_aba_e_pane_sem_foco",
			"iniciar_agente_herdr_workers",
			"conferir_modelo_e_sessao_efetivos",
			"reivindicar_envio_e_enviar_prompt_unico",
		},
	}
	addBloq := func(cod, causa, rec string) {
		out.Elegivel = false
		out.Bloqueios = append(out.Bloqueios, central.BloqueioFluxo{Codigo: cod, Causa: causa, Recovery: rec})
	}

	// 1. Consulta somente leitura na Central (PlanejarDespacho) para obter autorizacao_onda antes do seletor (B4).
	var escContratoPrev string
	var polHashPrev string
	if opts.Contrato != nil {
		polHashPrev = opts.Contrato.HashPolitica
		if opts.Contrato.EscopoAutorizacao != nil {
			escContratoPrev = opts.Contrato.EscopoAutorizacao.Escopo
		}
	}
	pl, err := st.PlanejarDespacho(ctx, coord, opts.US, central.PedidoPlanoDespacho{
		OndaID:         opts.OndaID,
		Ciclo:          opts.Ciclo,
		Rodada:         opts.Rodada,
		Papel:          opts.Papel,
		Tentativa:      opts.Tentativa,
		VersaoEntrega:  opts.VersaoEntrega,
		PRURL:          opts.PRURL,
		SHA:            opts.SHA,
		PoliticaHash:   polHashPrev,
		EscopoContrato: escContratoPrev,
		PacoteHash:     opts.PacoteHash,
		ExigePrevia:    opts.ExigePrevia,
		PreviaAprovada: opts.PreviaAprovada,
	})
	if err != nil {
		return out, err
	}
	out.Central = pl
	if !pl.Elegivel {
		out.Elegivel = false
		out.Bloqueios = append(out.Bloqueios, pl.Bloqueios...)
	}

	// 2. Contrato (fornecido ou resolvido pelo seletor em modo estritamente somente leitura com escopo da onda).
	contrato := opts.Contrato
	if contrato == nil && opts.PedidoSeletor != nil {
		if ad.Seletor == nil {
			addBloq("seletor_indisponivel", "adaptador de seleção não configurado", "informe --contrato ou --seletor")
		} else {
			req := *opts.PedidoSeletor
			req.SomenteLeitura = true
			req.SaidaPath = ""
			if req.Onda == "" && pl.OndaID > 0 {
				req.Onda = fmt.Sprintf("%d", pl.OndaID)
			}
			if req.EscopoAutorizacao == "" && pl.AutorizacaoOnda != "" {
				req.EscopoAutorizacao = pl.AutorizacaoOnda
			}
			c, _, serr := ad.Seletor.Selecionar(ctx, req)
			if serr != nil {
				addBloq("seletor_falhou", fmt.Sprintf("selecionar-alias.py falhou: %v", serr), "corrija a configuração ou escolha de aliases")
			} else {
				contrato = &c
			}
		}
	}
	out.Contrato = contrato

	if contrato != nil {
		if _, err := central.ValidarContratoDespacho(*contrato, central.AlvoDespacho{
			Onda:    fmt.Sprintf("%d", pl.OndaID),
			Projeto: opts.US.Projeto,
			US:      opts.US.Chave(),
			Papel:   opts.Papel,
			Rodada:  opts.Rodada,
			SHA:     opts.SHA,
			AteOnda: pl.AutorizacaoOnda,
		}); err != nil {
			addBloq("contrato_invalido", err.Error(), "regenere o contrato via selecionar-alias.py")
		}
	} else {
		out.Lacunas = append(out.Lacunas, "contrato_nao_fornecido")
		addBloq("contrato_ausente", "nenhum contrato de execução validado", "informe --contrato ou --config-orquestrador")
	}

	// 3. Leitura pura de Git (se repo/worktree informado).
	dirGit := strings.TrimSpace(opts.WorktreeDir)
	if dirGit == "" {
		dirGit = strings.TrimSpace(opts.RepoDir)
	}
	if dirGit != "" && ad.Git != nil {
		sha, br, gerr := ad.Git.HeadAtual(ctx, dirGit)
		if gerr != nil {
			out.Lacunas = append(out.Lacunas, "git_indisponivel")
			addBloq("git_leitura_falhou", gerr.Error(), "verifique o diretório Git informado")
		} else {
			out.HeadLocal = sha
			out.BranchLocal = br
			if opts.SHA != "" && !strings.EqualFold(opts.SHA, sha) && opts.WorktreeDir != "" {
				addBloq("sha_local_divergente", fmt.Sprintf("HEAD local %s diverge do SHA esperado %s", sha, opts.SHA), "alinhe o worktree ou revalide o SHA")
			}
		}
	}

	// 4. Leitura pura de Herdr snapshot (se workspace informado).
	if strings.TrimSpace(opts.WorkspaceID) != "" {
		if ad.Herdr == nil {
			out.Lacunas = append(out.Lacunas, "herdr_indisponivel")
			addBloq("herdr_indisponivel", "adaptador Herdr indisponível para conferir workspace", "")
		} else {
			snap, herr := ad.Herdr.Snapshot(ctx)
			if herr != nil {
				out.Lacunas = append(out.Lacunas, "herdr_indisponivel")
				addBloq("herdr_indisponivel", herr.Error(), "verifique se o servidor Herdr está acessível")
			} else {
				for _, ws := range snap.Workspaces {
					if ws.ID == opts.WorkspaceID {
						out.WorkspaceOK = true
						break
					}
				}
				if !out.WorkspaceOK {
					addBloq("workspace_ausente", fmt.Sprintf("workspace %q não encontrado no Herdr", opts.WorkspaceID), "confira HERDR_WORKSPACE_ID")
				}
			}
		}
	}

	return out, nil
}

// OpcoesPlanoTransicao configura o plano somente leitura de uma transição.
type OpcoesPlanoTransicao struct {
	US               refs.US
	Ciclo            *int
	Rodada           int
	OrigemEtapa      string // implementacao | revisao
	PRURL            string
	SHA              string
	VersaoEntrega    int
	RelatorioArquivo string
	InicioEpoch      int64
}

// ResultadoPlanoTransicao é a saída somente leitura de `orq despacho transicao --plano`.
type ResultadoPlanoTransicao struct {
	SomenteLeitura bool                    `json:"somente_leitura"`
	Elegivel       bool                    `json:"elegivel"`
	Central        central.PlanoTransicao  `json:"central"`
	Relatorio      *RelatorioValidado      `json:"relatorio,omitempty"`
	Forja          *EstadoPRForja          `json:"forja,omitempty"`
	Bloqueios      []central.BloqueioFluxo `json:"bloqueios,omitempty"`
	Lacunas        []string                `json:"lacunas,omitempty"`
}

// PlanejarTransicao valida relatório, consulta Central em modo leitura pura e confere forja sem mutar estado.
func PlanejarTransicao(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesPlanoTransicao) (ResultadoPlanoTransicao, error) {
	if opts.Rodada < 1 {
		return ResultadoPlanoTransicao{}, erroUso("--rodada precisa ser 1 ou mais", "")
	}
	out := ResultadoPlanoTransicao{
		SomenteLeitura: true,
		Elegivel:       true,
	}
	addBloq := func(cod, causa, rec string) {
		out.Elegivel = false
		out.Bloqueios = append(out.Bloqueios, central.BloqueioFluxo{Codigo: cod, Causa: causa, Recovery: rec})
	}

	var relHash, veredito string
	versao := opts.VersaoEntrega
	if strings.TrimSpace(opts.RelatorioArquivo) != "" {
		if ad.Validador == nil {
			addBloq("validador_indisponivel", "validador de relatório não configurado", "")
		} else {
			rel, verr := ad.Validador.Validar(ctx, opts.RelatorioArquivo, opts.US.Projeto, opts.PRURL, opts.SHA, opts.Rodada, opts.InicioEpoch)
			out.Relatorio = &rel
			if verr != nil {
				addBloq("relatorio_invalido", verr.Error(), "corrija ou aguarde relatório válido para o SHA atual")
			} else {
				relHash = rel.HashSHA256
				veredito = rel.Veredito
				if rel.VersaoEntrega > 0 {
					if versao > 0 && versao != rel.VersaoEntrega {
						addBloq("versao_divergente", fmt.Sprintf("versão informada (%d) diverge da versão do relatório (%d)", versao, rel.VersaoEntrega), "omita --versao ou alinhe com o relatório")
					} else {
						versao = rel.VersaoEntrega
					}
				}
				if strings.EqualFold(strings.TrimSpace(opts.OrigemEtapa), "revisao") {
					if strings.TrimSpace(rel.Veredito) == "" {
						addBloq("veredito_ausente_no_relatorio", "relatório de revisão sem veredito explícito", "registre o veredito no relatório antes de avançar")
					}
					if rel.Achados == nil {
						addBloq("achados_ausentes_no_relatorio", "relatório de revisão sem contagem explícita de achados", "registre os achados (inclusive 0) no relatório")
					}
				}
			}
		}
	} else {
		addBloq("relatorio_ausente", "caminho do relatório não informado", "informe --relatorio")
	}
	if versao < 1 {
		versao = 1
	}

	pl, err := st.PlanejarTransicao(ctx, coord, opts.US, central.PedidoPlanoTransicao{
		Ciclo:         opts.Ciclo,
		Rodada:        opts.Rodada,
		OrigemEtapa:   opts.OrigemEtapa,
		PRURL:         opts.PRURL,
		SHA:           opts.SHA,
		VersaoEntrega: versao,
		Veredito:      veredito,
		RelatorioHash: relHash,
	})
	if err != nil {
		return out, err
	}
	out.Central = pl
	if !pl.Elegivel {
		out.Elegivel = false
		out.Bloqueios = append(out.Bloqueios, pl.Bloqueios...)
	}

	if strings.TrimSpace(opts.PRURL) != "" {
		if ad.Forja == nil {
			out.Lacunas = append(out.Lacunas, "forja_indisponivel")
			addBloq("forja_indisponivel", "adaptador de forja não configurado para confirmar head e estado da PR", "configure gh/glab ou injete adaptador de forja")
		} else {
			stPR, ferr := ad.Forja.ConsultarPR(ctx, opts.PRURL)
			if ferr != nil {
				out.Lacunas = append(out.Lacunas, "forja_indisponivel")
				addBloq("forja_indisponivel", ferr.Error(), "verifique acesso à forja")
			} else {
				out.Forja = &stPR
				if stPR.Estado != "" && stPR.Estado != "open" {
					addBloq("pr_nao_aberta", fmt.Sprintf("PR %s está %s", opts.PRURL, stPR.Estado), "")
				}
				if stPR.HeadSHA == "" || (opts.SHA != "" && !strings.EqualFold(opts.SHA, stPR.HeadSHA)) {
					addBloq("sha_alterado", fmt.Sprintf("head atual da PR é %s, diferente do relatório %s", stPR.HeadSHA, opts.SHA), "revalide no SHA atual da PR")
				}
			}
		}
	}

	return out, nil
}
