package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

func (a *App) variantesCmd(registrar bool) *cobra.Command {
	var p central.AlvoVariantes
	var arquivo string
	cmd := &cobra.Command{Use: "variantes <ref>", Short: "Consulta a cobertura por variante da entrega", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ref, err := refs.ParseUS(args[0])
		if err != nil {
			return usoDe(err)
		}
		var lote central.LoteVariantes
		if registrar {
			f, e := os.Open(arquivo)
			if e != nil {
				return usoDe(e)
			}
			defer f.Close()
			const limite = 2 << 20
			b, e := io.ReadAll(io.LimitReader(f, limite+1))
			if e != nil {
				return usoDe(e)
			}
			if len(b) > limite {
				return usoDe(fmt.Errorf("matriz acima do limite de 2 MiB"))
			}
			d := json.NewDecoder(bytes.NewReader(b))
			d.DisallowUnknownFields()
			if e = d.Decode(&lote); e != nil {
				return usoDe(fmt.Errorf("matriz inválida: %w", e))
			}
			if e = d.Decode(new(any)); e != io.EOF {
				return usoDe(fmt.Errorf("conteúdo adicional após a matriz JSON"))
			}
		} else if p.Ciclo < 1 || p.Rodada < 1 || p.VersaoEntrega < 1 || p.PRURL == "" || len(p.SHA) != 40 {
			return usoDe(fmt.Errorf("informe ciclo, rodada, PR, SHA integral e versão da entrega"))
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
		var m central.MatrizVariantes
		if registrar {
			m, err = st.RegistrarValidacaoVariantes(ctx, coord, ref, lote)
		} else {
			m, err = st.ConsultarValidacaoVariantes(ctx, coord, ref, p)
		}
		if err != nil {
			return err
		}
		return a.emit(m, func(w io.Writer) error {
			fmt.Fprintf(w, "%s %s r%d v%d cobertura_completa=%t\n", m.PRURL, m.SHA, m.Rodada, m.VersaoEntrega, m.Completa)
			for _, v := range m.Variantes {
				fmt.Fprintf(w, "%s / %s %v %s\n", v.Classe, v.Variante, v.Achados, v.Estado)
			}
			for _, l := range m.Lacunas {
				fmt.Fprintln(w, l)
			}
			return nil
		})
	}}
	if registrar {
		cmd.Use = "validar-variantes <ref>"
		cmd.Short = "Registra provas do executor por variante"
		cmd.Flags().StringVar(&arquivo, "arquivo", "", "matriz JSON do executor")
	} else {
		cmd.Flags().IntVar(&p.Ciclo, "ciclo", 0, "ciclo vigente")
		cmd.Flags().IntVar(&p.Rodada, "rodada", 0, "rodada de revisão")
		cmd.Flags().StringVar(&p.PRURL, "pr", "", "URL da PR")
		cmd.Flags().StringVar(&p.SHA, "sha", "", "SHA integral")
		cmd.Flags().IntVar(&p.VersaoEntrega, "versao-entrega", 1, "versão da entrega")
	}
	return cmd
}
