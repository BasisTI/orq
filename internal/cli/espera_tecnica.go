package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

type flagsEspera struct {
	p       central.PedidoEspera
	tecnica bool
	prazo   string
}

func (f *flagsEspera) ligar(cmd *cobra.Command, operacao string) {
	flags := cmd.Flags()
	if operacao == "espera" || operacao == "status" {
		flags.BoolVar(&f.tecnica, "tecnica", false, "registrar impedimento técnico")
	}
	flags.StringVar(&f.p.Chave, "chave", "", "chave de repetição da operação")
	if operacao == "atualizar" || operacao == "resolver" {
		flags.Int64Var(&f.p.ID, "id", 0, "ID da espera")
		flags.Int64Var(&f.p.Revisao, "revisao", 0, "revisão observada")
		flags.StringVar(&f.p.Evidencia, "evidencia", "", "justificativa da reprogramação ou evidência de resolução")
	}
	if operacao == "resolver" {
		return
	}
	if operacao != "espera" {
		flags.StringVar(&f.p.Motivo, "motivo", "", "motivo técnico")
	}
	flags.StringVar(&f.p.Responsavel, "responsavel", "", "responsável pela correção")
	flags.StringVar(&f.p.ProximaAcao, "proxima-acao", "", "próxima ação")
	flags.StringVar(&f.p.Condicao, "condicao", "", "condição verificável de reavaliação")
	flags.StringVar(&f.prazo, "reavaliar-em", "", "prazo RFC3339 com fuso")
}

func (f flagsEspera) validar(cmd *cobra.Command) error {
	if !f.tecnica {
		for _, nome := range []string{"chave", "responsavel", "proxima-acao", "condicao", "reavaliar-em", "motivo"} {
			if cmd.Flags().Changed(nome) {
				return usoErr("--%s exige --tecnica", nome)
			}
		}
	}
	return nil
}

func prazoEspera(valor string) (*time.Time, error) {
	if valor == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, valor)
	if err != nil {
		return nil, usoErr("--reavaliar-em exige data e hora RFC3339 com fuso")
	}
	return &t, nil
}

func (f flagsEspera) pedido(ctx context.Context, st api.Central, coord *central.Coordenador, ref refs.US) (central.PedidoEspera, error) {
	p := f.p
	_, u, err := st.LocalizarUS(ctx, coord, ref)
	if err != nil {
		return p, err
	}
	p.OndaID, p.Ciclo = u.OndaID, u.Ciclo
	if p.Chave == "" {
		p.Chave = rand.Text()
	}
	p.ReavaliarEm, err = prazoEspera(f.prazo)
	return p, err
}

func escreverEspera(w io.Writer, e central.EsperaTecnica) error {
	estado := "aberta"
	switch {
	case e.ID == 0:
		estado = "natureza não informada"
	case e.EncerradaEm != "":
		estado = "encerrada"
	case e.Legado:
		estado = "incompleta (" + strings.Join(e.Ausentes, ", ") + ")"
	case e.Vencida:
		estado = "vencida"
	}
	prazo := e.Condicao
	if e.ReavaliarEm != nil {
		prazo += " " + hora.DataHora(*e.ReavaliarEm)
	}
	if e.VetoClasse {
		estado += " • veto da classe"
	}
	_, err := fmt.Fprintf(w, "%s/%d ciclo %d • %s %s R%d %s • espera %d revisão %d • %s • %s • %s → %s • reavaliar %s • escalada %s\n", e.Projeto, e.Ref, e.Ciclo, e.Origem, e.PRURL, e.Rodada, e.Classe, e.ID, e.Revisao, estado, e.Motivo, e.Responsavel, e.ProximaAcao, prazo, hora.DataHoraRFC(e.EscaladaEm))
	return err
}

func (a *App) emitirEspera(e central.EsperaTecnica, err error) error {
	if err != nil {
		return err
	}
	return a.emit(e, func(w io.Writer) error { return escreverEspera(w, e) })
}

func (a *App) impedimentoCmd() *cobra.Command {
	grupo := &cobra.Command{Use: "impedimento", Short: "Conduz esperas técnicas da onda"}
	for _, op := range []string{"listar", "verificar"} {
		var onda int64
		c := &cobra.Command{Use: op + " --onda ID", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			st, err := a.store(ctx)
			if err != nil {
				return err
			}
			if op == "verificar" {
				ev, err := st.VerificarEsperasTecnicas(ctx, onda)
				if err != nil {
					return err
				}
				return a.emit(ev, func(w io.Writer) error { _, err := fmt.Fprintf(w, "%d alertas novos\n", len(ev)); return err })
			}
			lista, err := st.ConsultarEsperasTecnicas(ctx, onda, nil)
			if err != nil {
				return err
			}
			return a.emit(lista, func(w io.Writer) error {
				for _, e := range lista {
					if err := escreverEspera(w, e); err != nil {
						return err
					}
				}
				return nil
			})
		}}
		c.Flags().Int64Var(&onda, "onda", 0, "onda a consultar")
		_ = c.MarkFlagRequired("onda")
		grupo.AddCommand(c)
	}
	for _, op := range []string{"atualizar", "resolver"} {
		var f flagsEspera
		c := &cobra.Command{Use: op + " <ref>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			ctx, st, coord, ref, err := a.preparar(cmd, args[0])
			if err != nil {
				return err
			}
			p, err := f.pedido(ctx, st, coord, ref)
			if err != nil {
				return err
			}
			if op == "resolver" {
				return a.emitirEspera(st.ResolverEsperaTecnica(ctx, coord, ref, p))
			}
			return a.emitirEspera(st.AtualizarEsperaTecnica(ctx, coord, ref, p))
		}}
		f.ligar(c, op)
		grupo.AddCommand(c)
	}
	return grupo
}
