package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) ondaContextoCmd() *cobra.Command {
	var detalhes []string
	var limiteUS, limiteItens, limiteDeps, limiteLacunas, limiteTexto int
	cmd := &cobra.Command{
		Use:   "contexto [<id>]",
		Short: "Contexto compacto da onda para o coordenador (texto e JSON v1)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			var id int64
			if len(args) == 1 {
				id, err = ondaID(args[0])
				if err != nil {
					return err
				}
			}
			res, err := st.ConsultarContexto(ctx, coord, central.FiltroContexto{
				OndaID:        id,
				Detalhes:      detalhes,
				LimiteUS:      limiteUS,
				LimiteItens:   limiteItens,
				LimiteDeps:    limiteDeps,
				LimiteLacunas: limiteLacunas,
				LimiteTexto:   limiteTexto,
			})
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error { return textoContexto(w, res) })
		},
	}
	cmd.Flags().StringSliceVar(&detalhes, "detalhe", nil, "blocos detalhados sob demanda: mr, ci, pendencias, reservas, revisoes, spec, tudo")
	cmd.Flags().IntVar(&limiteUS, "limite-us", 0, "limite de US retornadas no resumo (padrão: 20, máx: 100)")
	cmd.Flags().IntVar(&limiteItens, "limite-itens", 0, "limite de itens internos por US (padrão: 3, ou 20 com --detalhe)")
	cmd.Flags().IntVar(&limiteDeps, "limite-deps", 0, "limite de dependências/bloqueios por US (padrão: 10)")
	cmd.Flags().IntVar(&limiteLacunas, "limite-lacunas", 0, "limite de lacunas retornadas (padrão: 20)")
	cmd.Flags().IntVar(&limiteTexto, "limite-texto", 0, "limite em runas para campos livres (padrão: 160)")
	return cmd
}

func (a *App) usContextoCmd() *cobra.Command {
	var detalhes []string
	var limiteItens, limiteDeps, limiteLacunas, limiteTexto int
	cmd := &cobra.Command{
		Use:   "contexto <ref>",
		Short: "Contexto compacto de uma US específica (texto e JSON v1)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			u, err := refs.ParseUS(args[0])
			if err != nil {
				return usoDe(err)
			}
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			coord, err := a.coordOpcional(ctx, st)
			if err != nil {
				return err
			}
			res, err := st.ConsultarContexto(ctx, coord, central.FiltroContexto{
				US:            &u,
				Detalhes:      detalhes,
				LimiteItens:   limiteItens,
				LimiteDeps:    limiteDeps,
				LimiteLacunas: limiteLacunas,
				LimiteTexto:   limiteTexto,
			})
			if err != nil {
				return err
			}
			return a.emit(res, func(w io.Writer) error { return textoContexto(w, res) })
		},
	}
	cmd.Flags().StringSliceVar(&detalhes, "detalhe", nil, "blocos detalhados sob demanda: mr, ci, pendencias, reservas, revisoes, spec, tudo")
	cmd.Flags().IntVar(&limiteItens, "limite-itens", 0, "limite de itens internos (padrão: 3, ou 20 com --detalhe)")
	cmd.Flags().IntVar(&limiteDeps, "limite-deps", 0, "limite de dependências/bloqueios (padrão: 10)")
	cmd.Flags().IntVar(&limiteLacunas, "limite-lacunas", 0, "limite de lacunas retornadas (padrão: 20)")
	cmd.Flags().IntVar(&limiteTexto, "limite-texto", 0, "limite em runas para campos livres (padrão: 160)")
	return cmd
}

func textoContexto(w io.Writer, c central.ContextoOnda) error {
	maq := "sem-maquina"
	if c.Onda.Maquina != nil {
		st := "online"
		if !c.Onda.Maquina.Online {
			st = "offline"
		}
		maq = fmt.Sprintf("%s(%s)", c.Onda.Maquina.Nome, st)
	}
	papel := c.Permissoes.PapelUsuario
	if c.Permissoes.SomenteComunicacao {
		papel += ",somente_comunicacao"
	}
	if _, err := fmt.Fprintf(w, "onda #%d %s · ate=%s · ordem=%s · maq=%s · papel=%s\n",
		c.Onda.ID, c.Onda.Nome, c.Onda.AutorizacaoAte, c.Onda.Ordem, maq, papel); err != nil {
		return err
	}
	proxAlvo := ""
	if c.ProximaAcaoOnda.US != nil {
		proxAlvo = " " + *c.ProximaAcaoOnda.US
	}
	restr := ""
	if c.ProximaAcaoOnda.RestritaPorPapel {
		restr = " [restrita_por_papel]"
	}
	if _, err := fmt.Fprintf(w, "proxima_acao: %s%s%s — %s\n",
		c.ProximaAcaoOnda.Acao, proxAlvo, restr, c.ProximaAcaoOnda.Motivo); err != nil {
		return err
	}
	for _, u := range c.US {
		rd := "-"
		if u.Rodada != nil {
			rd = fmt.Sprintf("r%d", *u.Rodada)
		}
		ag := "-"
		if u.Agente.Referencia != nil {
			ag = *u.Agente.Referencia
		}
		if u.Agente.ModeloObservado != nil {
			ag += " " + *u.Agente.ModeloObservado + "(" + u.Agente.Conferencia + ")"
		} else if u.Agente.ModeloEscolhido != nil {
			ag += " esc:" + *u.Agente.ModeloEscolhido + "(" + u.Agente.Conferencia + ")"
		}
		at := "-"
		if u.Atividade.Status != nil {
			at = *u.Atividade.Status
			if !u.Atividade.Confirmada {
				at += "?"
			}
		}
		resStr := "-"
		if u.Reservas.Agente != nil {
			resStr = fmt.Sprintf("#%d:%s", u.Reservas.Agente.ID, u.Reservas.Agente.Classe)
			if u.Reservas.Agente.ExpiradaRetida {
				resStr += "(retida)"
			}
		}
		if u.Reservas.Build != nil {
			resStr += fmt.Sprintf("+build#%d", u.Reservas.Build.ID)
		}
		relStr := u.Relatorio.Status
		if u.Relatorio.RevisaoResultado != nil {
			relStr = *u.Relatorio.RevisaoResultado
		}
		var prs []string
		for _, m := range u.PRs.Itens {
			est := "?"
			if m.Estado != nil {
				est = *m.Estado
			}
			ci := "-"
			if m.CI.EstadoAceite != nil {
				ci = *m.CI.EstadoAceite
				if m.CI.Vencido {
					ci += "!"
				}
			}
			shaTxt := m.SHA.Status
			if m.SHA.Pipeline != nil && len(*m.SHA.Pipeline) >= 7 {
				shaTxt += ":" + (*m.SHA.Pipeline)[:7]
			} else if m.SHA.Revisao != nil && len(*m.SHA.Revisao) >= 7 {
				shaTxt += ":" + (*m.SHA.Revisao)[:7]
			}
			prs = append(prs, fmt.Sprintf("%s(%s,ci=%s,sha=%s)", m.Ref, est, ci, shaTxt))
		}
		prStr := "-"
		if len(prs) > 0 {
			prStr = strings.Join(prs, ",")
			if u.PRs.Truncado {
				prStr += fmt.Sprintf("+%d", u.PRs.Total-len(u.PRs.Itens))
			}
		}
		pendStr := fmt.Sprintf("p=%d/%d/%d", u.Pendencias.Abertas, u.Pendencias.Respondidas, u.Pendencias.Resolvidas)
		depStr := ""
		if len(u.DependeDe.Itens) > 0 {
			depStr = " | dep=" + strings.Join(u.DependeDe.Itens, ",")
			if u.DependeDe.Truncado {
				depStr += fmt.Sprintf("+%d", u.DependeDe.Total-len(u.DependeDe.Itens))
			}
		}
		if _, err := fmt.Fprintf(w, "  %s [%s c%d %s] acao=%s | ag=%s at=%s | res=%s | rel=%s | pr=%s | %s%s\n",
			u.Chave, u.Status, u.Ciclo, rd, u.ProximaAcao.Acao, ag, at, resStr, relStr, prStr, pendStr, depStr); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(w, "    "+descricaoClassificacao(u.Classificacao.Valor)); err != nil {
			return err
		}
		if len(u.BloqueadaPor.Itens) > 0 {
			if _, err := fmt.Fprintf(w, "    bloqueio: %s\n", strings.Join(u.BloqueadaPor.Itens, "; ")); err != nil {
				return err
			}
		}
		// Renderizar blocos detalhados quando solicitados em --detalhe (S6).
		if len(c.Detalhes) > 0 {
			for _, p := range u.Pendencias.Itens {
				if p.Texto != "" {
					if _, err := fmt.Fprintf(w, "    pend %s [%s/%s]: %s\n", p.Chave, p.Tipo, p.Estado, p.Texto); err != nil {
						return err
					}
				}
			}
			for _, r := range u.Revisoes {
				shaR := "-"
				if r.SHA != nil && len(*r.SHA) >= 7 {
					shaR = (*r.SHA)[:7]
				}
				if _, err := fmt.Fprintf(w, "    revisao c%d r%d: %s sha=%s\n", r.Ciclo, r.Rodada, r.Resultado, shaR); err != nil {
					return err
				}
			}
			if u.Spec != nil {
				if _, err := fmt.Fprintf(w, "    spec: %s (%s)\n", u.Spec.Caminho, u.Spec.Estado); err != nil {
					return err
				}
			}
		}
	}
	if c.TruncadoUS {
		if _, err := fmt.Fprintf(w, "  ... truncado (%d de %d US; use `orq us contexto <ref>` ou --limite-us)\n", len(c.US), c.TotalUS); err != nil {
			return err
		}
	}
	var fpartes []string
	for _, k := range []string{"central", central.FonteHerdr, central.FonteMR, central.FonteTaiga} {
		f, ok := c.Fontes[k]
		if !ok {
			continue
		}
		id := "?"
		if f.IdadeS != nil {
			id = fmt.Sprintf("%ds", *f.IdadeS)
		}
		v := ""
		if f.Vencido {
			v = "!"
		}
		fpartes = append(fpartes, fmt.Sprintf("%s=%s%s", k, id, v))
	}
	if _, err := fmt.Fprintf(w, "fontes: %s | lacunas=%d\n", strings.Join(fpartes, " "), c.TotalLacunas); err != nil {
		return err
	}
	for _, l := range c.Lacunas {
		if _, err := fmt.Fprintf(w, "  lacuna [%s/%s] %s: %s\n", l.Escopo, l.Campo, l.Codigo, l.Motivo); err != nil {
			return err
		}
	}
	return nil
}
