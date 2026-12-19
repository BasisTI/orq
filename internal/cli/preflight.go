package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/preflight"
	"github.com/spf13/cobra"
)

func (a *App) despachoPreflightCmd() *cobra.Command {
	var operacao, contrato, repo, worktree, base, pane, workspace, agente string
	var modelo, esforco, harness, familia, origemEvidencia, classe string
	var ondaID int64
	var ttl time.Duration
	var lerPane bool

	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Pré-voo estritamente somente leitura de versões, ferramentas, identidade, Git e limites de reserva",
		Long: "Executa verificações somente leitura antes do despacho sem mutar banco, Herdr, Git ou arquivos locais. " +
			"Bloqueia apenas a operação afetada. Com --operacao <op>, sai 0 se liberada e 4 se bloqueada ou não verificada, " +
			"preservando a saída estruturada. Sem --operacao, sai 0 ao produzir o diagnóstico sem autorizar operação.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			info := versaoAtual()
			coord := strings.TrimSpace(a.flagCoord)
			if coord == "" {
				coord = strings.TrimSpace(a.Env("ORQ_COORD"))
			}
			rel, err := preflight.Executar(cmd.Context(), preflight.Opcoes{
				Env:             a.Env,
				EnvProcesso:     a.processo(),
				ArquivoEnv:      a.arquivoEnv,
				Ferramentas:     enriquecer.Ferramentas{Env: a.Env, Timeout: 5 * time.Second},
				VersaoCLI:       preflight.VersaoLocal{Versao: info.Versao, Commit: info.Commit, API: info.API, APIMin: info.APIMin},
				ProcRaiz:        a.procRaiz,
				ConfirmarDaemon: a.confirmarDaemon,
				OperacaoAlvo:    strings.TrimSpace(operacao),
				OndaID:          ondaID,
				CoordNome:       coord,
				ContratoPath:    contrato,
				RepoDir:         repo,
				WorktreeDir:     worktree,
				BranchBase:      base,
				PaneAlvo:        pane,
				WorkspaceAlvo:   workspace,
				AgenteAlvo:      agente,
				ModeloObs:       modelo,
				EsforcoObs:      esforco,
				HarnessObs:      harness,
				FamiliaObs:      familia,
				OrigemEvidencia: origemEvidencia,
				TTLInformado:    cmd.Flags().Changed("ttl"),
				TTL:             ttl,
				Classe:          classe,
				LerPaneTexto:    lerPane,
			})
			if err != nil {
				return err
			}
			if err := a.emit(rel, func(w io.Writer) error { return textoPreflight(w, rel) }); err != nil {
				return err
			}
			if code := rel.CodigoSaida(); code != 0 {
				return errCodigoSaida{code: code}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&operacao, "operacao", "", "operação alvo para decisão: "+strings.Join(preflight.OperacoesConhecidas, ", "))
	cmd.Flags().Int64Var(&ondaID, "onda", 0, "id da onda para conferir fotografia de capacidade")
	cmd.Flags().StringVar(&contrato, "contrato", "", "caminho do JSON do contrato de seleção")
	cmd.Flags().StringVar(&repo, "repo", "", "caminho do repositório Git alvo")
	cmd.Flags().StringVar(&worktree, "worktree", "", "caminho do worktree Git alvo")
	cmd.Flags().StringVar(&base, "base", "", "branch base local esperada para conferência somente leitura")
	cmd.Flags().StringVar(&pane, "pane", "", "pane_id real do worker alvo (para envio_worker)")
	cmd.Flags().StringVar(&workspace, "workspace", "", "workspace_id esperado do alvo")
	cmd.Flags().StringVar(&agente, "agente", "", "nome esperado do agente alvo no Herdr")
	cmd.Flags().StringVar(&modelo, "modelo", "", "modelo real observado no alvo (para envio_worker)")
	cmd.Flags().StringVar(&esforco, "esforco", "", "nível de esforço real observado no alvo")
	cmd.Flags().StringVar(&harness, "harness", "", "harness real observado no alvo")
	cmd.Flags().StringVar(&familia, "familia", "", "família real observada no alvo")
	cmd.Flags().StringVar(&origemEvidencia, "origem-evidencia", "", "origem declarada da observação do modelo real")
	cmd.Flags().DurationVar(&ttl, "ttl", 0, "validade pretendida da reserva para conferência local (5s a 1h)")
	cmd.Flags().StringVar(&classe, "classe", "executor", "classe da reserva: executor, revisor ou build_pesado")
	cmd.Flags().BoolVar(&lerPane, "ler-pane", false, "exercita leitura textual sanitizada de `herdr pane read` no --pane alvo")
	return cmd
}

func textoPreflight(w io.Writer, r preflight.Relatorio) error {
	cab := fmt.Sprintf("preflight v%d (somente leitura) · erros=%d avisos=%d nao_verificados=%d",
		r.Versao, r.Resumo.Erros, r.Resumo.Avisos, r.Resumo.NaoVerificados)
	if r.Resumo.OperacaoAlvo != "" {
		cab += fmt.Sprintf(" · alvo=%s(%s)", r.Resumo.OperacaoAlvo, r.Resumo.EstadoAlvo)
	}
	if _, err := fmt.Fprintln(w, cab); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "nota: %s\n", r.Resumo.NotaAutorizacao); err != nil {
		return err
	}
	var ops []string
	for _, op := range preflight.OperacoesConhecidas {
		st := r.Operacoes[op]
		ops = append(ops, fmt.Sprintf("%s=%s", op, st.Estado))
	}
	if _, err := fmt.Fprintf(w, "operacoes: %s\n", strings.Join(ops, " ")); err != nil {
		return err
	}
	for _, it := range r.Itens {
		if it.Estado == "ok" {
			continue
		}
		if _, err := fmt.Fprintf(w, "  [%s] %s/%s (%s): %s", it.Estado, it.Categoria, it.Nome, it.Codigo, it.Causa); err != nil {
			return err
		}
		if it.Impacto != "" {
			if _, err := fmt.Fprintf(w, " | impacto: %s", it.Impacto); err != nil {
				return err
			}
		}
		if it.Correcao != "" {
			if _, err := fmt.Fprintf(w, " | correcao: %s", it.Correcao); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	return nil
}
