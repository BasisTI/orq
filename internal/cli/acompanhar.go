package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

type adaptadorFonteCLI struct {
	st      api.Central
	cliente *api.Cliente
}

func (f adaptadorFonteCLI) EsperarAcompanhamento(ctx context.Context, coord *central.Coordenador, req central.PedidoConsultaAcompanhamento, espera time.Duration) (central.RespostaAcompanhamento, error) {
	if f.cliente != nil {
		return f.cliente.EsperarAcompanhamento(ctx, coord, req, espera)
	}
	return f.st.ConsultarAcompanhamento(ctx, coord, req)
}

func (f adaptadorFonteCLI) ConfirmarCursorAcompanhamento(ctx context.Context, req central.PedidoConfirmacaoCursor) (central.ResultadoConfirmacaoCursor, error) {
	return f.st.ConfirmarCursorAcompanhamento(ctx, req)
}

func (a *App) ondaAcompanharCmd() *cobra.Command {
	return a.cmdAcompanhar(false)
}

func (a *App) usAcompanharCmd() *cobra.Command {
	return a.cmdAcompanhar(true)
}

func (a *App) cmdAcompanhar(porUS bool) *cobra.Command {
	var consumidor, titular string
	var limiteS, limiteLote, margemReservaS int
	var todas, ateMudanca, continuo, somenteLeitura, exclusivo, confirmarAuto, verificarReservas bool

	uso := "acompanhar [<id>]"
	short := "Acompanha mudanças relevantes da onda por eventos com cursor persistente (API v19+)"
	argsValidator := cobra.MaximumNArgs(1)
	if porUS {
		uso = "acompanhar <ref>"
		short = "Acompanha mudanças relevantes de uma US por eventos com cursor persistente (API v19+)"
		argsValidator = cobra.ExactArgs(1)
	}

	cmd := &cobra.Command{
		Use:   uso,
		Short: short,
		Args:  argsValidator,
		RunE: func(cmd *cobra.Command, args []string) error {
			if todas && (len(args) > 0 || exclusivo && strings.TrimSpace(titular) == "") {
				return usoErr("--todas exige onda implícita e --exclusivo exige --titular")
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
			if todas && coord == nil {
				return usoErr("--todas exige coordenador registrado ou --coord")
			}
			var onda int64
			var usPtr *refs.US
			if porUS {
				u, err := refs.ParseUS(args[0])
				if err != nil {
					return &output.Error{Code: "uso", Cause: err.Error(), Exit: output.ExitUsage}
				}
				usPtr = &u
			} else if len(args) == 1 {
				onda, err = ondaID(args[0])
				if err != nil {
					return err
				}
			}
			if limiteS <= 0 {
				limiteS = 30
			}
			if limiteS > 7200 {
				return &output.Error{Code: "uso", Cause: "--limite-s aceita no máximo 7200", Exit: output.ExitUsage}
			}
			if !continuo {
				ateMudanca = true
			} else if !cmd.Flags().Changed("ate-mudanca") {
				// M2: --continuo sozinho desliga --ate-mudanca para permanecer em fluxo até --limite-s.
				ateMudanca = false
			}

			fonte := adaptadorFonteCLI{st: st, cliente: st}

			opts := acompanhamento.OpcoesConsumidor{
				Coord:            coord,
				Consumidor:       consumidor,
				OndaID:           onda,
				US:               usPtr,
				LimitePorLote:    limiteLote,
				LimiteTotal:      time.Duration(limiteS) * time.Second,
				EsperaPorPedido:  api.EsperaMaxima,
				AteMudanca:       ateMudanca,
				SomenteLeitura:   somenteLeitura,
				Exclusivo:        exclusivo,
				Titular:          titular,
				VerificarReserva: verificarReservas,
				MargemReservaS:   margemReservaS,
				ConfirmarAuto:    confirmarAuto && !somenteLeitura,
			}

			if todas {
				return acompanhamento.AcompanharTodas(ctx, st, acompanhamento.OpcoesOndas{OpcoesConsumidor: opts, Continuo: continuo}, func(r acompanhamento.ResultadoOndas) error { return a.emitirOndas(r, continuo) })
			}
			// B1: onLote é SEMPRE fornecido (modo comum e modo contínuo) para que a saída
			// seja efetivamente gravada e verificada ANTES de ConfirmarCursorAcompanhamento.
			// Se stdout falhar (ex.: /dev/full), Acompanhar retorna erro sem confirmar cursor.
			emitido := false
			onLote := func(resp central.RespostaAcompanhamento) error {
				if continuo {
					if a.mode() == output.JSON {
						b, err := json.Marshal(resp)
						if err != nil {
							return err
						}
						_, err = fmt.Fprintln(a.Out, string(b))
						return err
					}
					return textoAcompanhamento(a.Out, resp)
				}
				// No modo comum (--ate-mudanca), só emite quando há saída terminal do comando
				// (mudança relevante, reconciliação ou fonte degradada), antes de confirmar cursor.
				if len(resp.Eventos) > 0 || resp.ReconciliacaoNecessaria || resp.EstadoEspera != central.EsperaNormal {
					if err := a.emit(resp, func(w io.Writer) error { return textoAcompanhamento(w, resp) }); err != nil {
						return err
					}
					emitido = true
				}
				return nil
			}

			res, err := acompanhamento.Acompanhar(ctx, fonte, opts, onLote)
			if err != nil {
				return err
			}
			if continuo || emitido {
				return nil
			}
			return a.emit(res.UltimaResposta, func(w io.Writer) error { return textoAcompanhamento(w, res.UltimaResposta) })
		},
	}

	if !porUS {
		cmd.Flags().BoolVar(&todas, "todas", false, "acompanha todas as ondas abertas do coordenador (API v20+)")
	}
	cmd.Flags().StringVar(&consumidor, "consumidor", "coordenador", "identificador do consumidor para o cursor persistente")
	cmd.Flags().IntVar(&limiteS, "limite-s", 30, "limite máximo da espera em segundos (máx. 7200)")
	cmd.Flags().IntVar(&limiteLote, "limite", 50, "máximo de eventos por lote (máx. 200)")
	cmd.Flags().BoolVar(&ateMudanca, "ate-mudanca", true, "encerra assim que houver mudança relevante, reconciliação ou fonte indisponível")
	cmd.Flags().BoolVar(&continuo, "continuo", false, "emite cada lote em fluxo contínuo (NDJSON em --output json) até --limite-s")
	cmd.Flags().BoolVar(&somenteLeitura, "somente-leitura", false, "consulta sem registrar oferta nem avançar cursor")
	cmd.Flags().BoolVar(&exclusivo, "exclusivo", false, "reivindica titularidade exclusiva temporária sobre o cursor")
	cmd.Flags().StringVar(&titular, "titular", "", "identificador do titular quando --exclusivo estiver ativo")
	cmd.Flags().BoolVar(&confirmarAuto, "confirmar", true, "confirma explicitamente o prefixo oferecido após emissão")
	cmd.Flags().BoolVar(&verificarReservas, "verificar-reservas", true, "avalia reservas próximas de vencer na onda")
	cmd.Flags().IntVar(&margemReservaS, "margem-reserva-s", 300, "margem em segundos para avisar reserva próxima de vencer")
	return cmd
}

func textoAcompanhamento(w io.Writer, r central.RespostaAcompanhamento) error {
	if _, err := fmt.Fprintf(w, "Acompanhamento onda #%d (%s) — estado: %s | cursor: %d -> %d (max %d)\n",
		r.OndaID, r.EscopoTipo, r.EstadoEspera, r.CursorConfirmado, r.OferecidoAteSeq, r.MaxSeqAtual); err != nil {
		return err
	}
	if r.ReconciliacaoNecessaria {
		if _, err := fmt.Fprintf(w, "  reconciliação necessária (%s, lacuna=%v)\n", r.MotivoReconciliacao, r.LacunaHistorico); err != nil {
			return err
		}
	}
	for _, ev := range r.Eventos {
		obsTag := ""
		if ev.Obsoleto {
			obsTag = " [obsoleto:" + ev.MotivoObsoleto + "]"
		}
		if _, err := fmt.Fprintf(w, "  #%d [%s] %s %s -> %s%s\n", ev.Seq, ev.Tipo, ev.US, ev.OcorridoEm, ev.AcaoPossivel, obsTag); err != nil {
			return err
		}
	}
	for _, sf := range r.SaudeFontes {
		if sf.Status != "saudavel" {
			if _, err := fmt.Fprintf(w, "  fonte %s (%s): %s %s\n", sf.Fonte, sf.US, sf.Status, sf.CodigoErro); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) metricasAcompanhamentoCmd() *cobra.Command {
	var onda int64
	var usRef string
	cmd := &cobra.Command{
		Use:   "acompanhamento",
		Short: "Métricas internas de acompanhamento (chamadas a forjas/Herdr, latência e perdas)",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			var usPtr *refs.US
			if usRef != "" {
				u, err := refs.ParseUS(usRef)
				if err != nil {
					return &output.Error{Code: "uso", Cause: err.Error(), Exit: output.ExitUsage}
				}
				usPtr = &u
			}
			res, err := st.ConsultarMetricasAcompanhamento(ctx, central.FiltroMetricasAcompanhamento{
				OndaID: onda,
				US:     usPtr,
			})
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error {
				fmt.Fprintf(w, "Métricas de acompanhamento — onda #%d (%d amostras)\n", res.OndaID, res.Amostras)
				fmt.Fprintf(w, "  chamadas internas: github=%d gitlab=%d herdr=%d cache_em_dia=%d\n",
					res.ChamadasForjaGitHub, res.ChamadasForjaGitLab, res.ChamadasHerdr, res.ChamadasCacheEmDia)
				fmt.Fprintf(w, "  eventos: emitidos=%d deduplicados=%d reapresentados=%d perdidos=%d\n",
					res.EventosEmitidos, res.EventosDeduplicados, res.EventosReapresentados, res.EventosPerdidos)
				return nil
			})
		},
	}
	cmd.Flags().Int64Var(&onda, "onda", 0, "id da onda")
	cmd.Flags().StringVar(&usRef, "us", "", "filtrar por US específica")
	_ = cmd.MarkFlagRequired("onda")
	return cmd
}
