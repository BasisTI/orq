package cli

import (
	"fmt"
	"io"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hora"
	"github.com/spf13/cobra"
)

func (a *App) usClassificarCmd() *cobra.Command {
	var p central.PedidoClassificacao
	cmd := &cobra.Command{Use: "classificar <ref>", Short: "Registra a classificação da US no pré-voo", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := p.ValidarTexto(); err != nil {
			return err
		}
		ctx, st, coord, ref, err := a.preparar(cmd, args[0])
		if err != nil {
			return err
		}
		res, err := st.RegistrarClassificacao(ctx, coord, ref, p)
		if err != nil {
			return err
		}
		return a.emit(res, func(w io.Writer) error { return textoClassificacao(w, res) })
	}}
	f := cmd.Flags()
	f.Int64Var(&p.OndaID, "onda", 0, "onda atual")
	f.IntVar(&p.Ciclo, "ciclo", 0, "ciclo atual")
	f.StringVar(&p.Complexidade, "complexidade", "", "simples, media ou alta")
	f.StringVar(&p.Fluxo, "fluxo", "", "direto, roteiro ou antecipado")
	f.StringVar(&p.Origem, "origem", "", "identificador da fonte")
	f.StringVar(&p.Justificativa, "justificativa", "", "justificativa em linha única")
	f.BoolVar(&p.Escalar, "escalar", false, "escalar de media para alta antes da implementação")
	f.IntVar(&p.VersaoEsperada, "versao-esperada", 0, "versão anterior (0 para registro inicial)")
	return cmd
}

func descricaoClassificacao(c *central.Classificacao) string {
	if c == nil {
		return "classificação ausente"
	}
	registro := func(r central.RegistroClassificacao) string {
		return fmt.Sprintf("%s/%s v%d (onda %d, %s, %s) — %s", r.Complexidade, r.Fluxo, r.Versao, r.OndaID, r.Origem, hora.DataHoraRFC(r.RegistradoEm), r.Justificativa)
	}
	s := registro(c.RegistroClassificacao)
	if c.Inicial != nil {
		s += " | inicial " + registro(*c.Inicial)
	}
	return s
}

func textoClassificacao(w io.Writer, c central.ClassificacaoCiclo) error {
	_, err := fmt.Fprintf(w, "%s/%d ciclo %d — %s\n", c.Projeto, c.Ref, c.Ciclo, descricaoClassificacao(c.Classificacao))
	return err
}
