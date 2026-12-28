package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/retomar"
	"github.com/spf13/cobra"
)

func (a *App) usRetomarCmd() *cobra.Command {
	var agente, relatorioPath, usFlag, papel, chave, sha, prURL, pane string
	var modo, motivo, fimTestes, provaNaoEnvio, decisaoHumana, promptTxt, pendenciasDir string
	var rodada, maxTentativas, timeoutMS int
	var inicioEpoch, onda, despacho, reserva, geracao int64
	var reconciliarAnt, dryRun bool

	cmd := &cobra.Command{
		Use:   "retomar [<ref>]",
		Short: "Classifica o estado de um worker e executa retomada exclusiva via Central",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			usRef := strings.TrimSpace(usFlag)
			if len(args) == 1 {
				argUS := strings.TrimSpace(args[0])
				if usRef != "" && usRef != argUS {
					res := retomar.Resultado{Estado: "uso", Acao: "uso", Resumo: "conflito entre argumento posicional <ref> e --us"}
					if err := a.emit(res.PayloadJSON(), func(w io.Writer) error { return textoRetomar(w, res) }); err != nil {
						return err
					}
					return errCodigoSaida{code: retomar.ExitUso}
				}
				usRef = argUS
			}

			opts := retomar.Opcoes{
				Agente:              agente,
				Relatorio:           relatorioPath,
				US:                  usRef,
				Rodada:              rodada,
				Papel:               papel,
				Chave:               chave,
				SHA:                 sha,
				PRURL:               prURL,
				InicioEpoch:         inicioEpoch,
				Onda:                onda,
				Despacho:            despacho,
				Reserva:             reserva,
				Geracao:             geracao,
				Pane:                pane,
				Modo:                modo,
				Motivo:              motivo,
				FimTestes:           fimTestes,
				MaxTentativas:       maxTentativas,
				ReconciliarAnterior: reconciliarAnt,
				ProvaNaoEnvio:       provaNaoEnvio,
				DecisaoHumana:       decisaoHumana,
				Prompt:              promptTxt,
				TimeoutMS:           timeoutMS,
				DryRun:              dryRun,
			}
			_ = pendenciasDir // mantido por compatibilidade de CLI; intervenção vai direto na Central (P3 1A).

			// Valida uso antes de abrir conexão com a Central.
			prInvalida := strings.TrimSpace(opts.PRURL) != "" && func() bool {
				_, err := refs.ParseMR(strings.TrimSpace(opts.PRURL))
				return err != nil
			}()
			if strings.TrimSpace(opts.Agente) == "" || strings.TrimSpace(opts.Relatorio) == "" ||
				strings.TrimSpace(opts.US) == "" || opts.Rodada < 1 || strings.TrimSpace(opts.Chave) == "" || prInvalida {
				res, rc := retomar.Executar(cmd.Context(), nil, nil, nil, opts)
				if err := a.emit(res.PayloadJSON(), func(w io.Writer) error { return textoRetomar(w, res) }); err != nil {
					return err
				}
				return errCodigoSaida{code: rc}
			}

			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			var h retomar.Herdr = retomar.HerdrExec{Ferramentas: enriquecer.Ferramentas{Env: a.Env}}
			if a.herdrRetomar != nil {
				h = a.herdrRetomar
			}

			res, rc := retomar.Executar(ctx, st, coord, h, opts)
			if err := a.emit(res.PayloadJSON(), func(w io.Writer) error { return textoRetomar(w, res) }); err != nil {
				return err
			}
			if rc != 0 {
				return errCodigoSaida{code: rc}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&agente, "agente", "", "nome do agente no Herdr (obrigatório)")
	cmd.Flags().StringVar(&relatorioPath, "relatorio", "", "caminho do relatório esperado (obrigatório)")
	cmd.Flags().StringVar(&usFlag, "us", "", "referência da US (ex.: orq/189; opcional se passada como argumento)")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "número da rodada (>= 1, obrigatório)")
	cmd.Flags().StringVar(&papel, "papel", "", "papel esperado no despacho (planejamento, implementacao ou revisao)")
	cmd.Flags().StringVar(&chave, "chave", "", "chave determinística de idempotência (obrigatória)")
	cmd.Flags().StringVar(&sha, "sha", "", "SHA esperado da rodada")
	cmd.Flags().StringVar(&prURL, "pr", "", "URL completa da PR/MR alvo (ex.: https://github.com/org/repo/pull/123)")
	cmd.Flags().Int64Var(&inicioEpoch, "inicio-epoch", 0, "epoch mínimo de modificação do relatório")
	cmd.Flags().Int64Var(&onda, "onda", 0, "id da onda para filtrar pendências abertas")
	cmd.Flags().Int64Var(&despacho, "despacho", 0, "id do despacho registrado na Central (despacho_controle.id)")
	cmd.Flags().Int64Var(&reserva, "reserva", 0, "id da reserva ativa para revalidação")
	cmd.Flags().Int64Var(&geracao, "geracao", 0, "geração (fencing) da reserva ativa")
	cmd.Flags().StringVar(&pane, "pane", "", "pane autorizado da sessão (ex.: w1:p31)")
	cmd.Flags().StringVar(&modo, "modo", central.ModoRetomadaAutomatica, "modo: automatica ou manual")
	cmd.Flags().StringVar(&motivo, "motivo", "ocioso_apos_background", "motivo da retomada")
	cmd.Flags().StringVar(&fimTestes, "fim-testes", "", "instante de término dos testes em background (RFC 3339)")
	cmd.Flags().IntVar(&maxTentativas, "max-tentativas", central.MaxTentativasRetomadaPadrao, "limite máximo de tentativas na rodada")
	cmd.Flags().BoolVar(&reconciliarAnt, "reconciliar-anterior", false, "reconcilia tentativa anterior antes de abrir a próxima")
	cmd.Flags().StringVar(&provaNaoEnvio, "prova-nao-envio", "", "prova verificável de que o prompt anterior não foi transmitido")
	cmd.Flags().StringVar(&decisaoHumana, "decisao-humana", "", "chave de pendência de decisão respondida para reconciliar envio incerto")
	cmd.Flags().StringVar(&promptTxt, "prompt", "", "texto customizado do prompt de retomada")
	cmd.Flags().IntVar(&timeoutMS, "timeout-ms", retomar.TimeoutPadraoMS, "timeout de espera do envio no Herdr em ms")
	cmd.Flags().StringVar(&pendenciasDir, "pendencias-dir", "", "compatibilidade: ignorado (intervenções são criadas diretamente na Central)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "valida sem gravar tentativa nem enviar prompt")
	return cmd
}

func textoRetomar(w io.Writer, res retomar.Resultado) error {
	extra := ""
	if res.Impedimento != "" {
		extra += " impedimento=" + q(res.Impedimento)
	}
	if res.Chave != "" {
		extra += " chave=" + q(res.Chave)
	}
	_, err := fmt.Fprintf(w, "retomar estado=%s acao=%s%s — %s\n", res.Estado, res.Acao, extra, res.Resumo)
	return err
}
