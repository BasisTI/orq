package cli

import (
	"encoding/json"
	"fmt"

	"github.com/BasisTI/orq/internal/acompanhamento"
	"github.com/BasisTI/orq/internal/output"
)

func (a *App) emitirOndas(r acompanhamento.ResultadoOndas, continuo bool) error {
	if a.mode() == output.JSON {
		if continuo {
			return json.NewEncoder(a.Out).Encode(r.Registros[0])
		}
		return output.WriteJSON(a.Out, r)
	}
	for _, v := range r.Registros {
		if _, err := fmt.Fprintf(a.Out, "%s onda #%d máquina %d autorização %s %s\n", v.Tipo, v.Onda.ID, v.Onda.MaquinaID, v.Onda.AutorizacaoAte, v.Codigo); err != nil {
			return err
		}
		if v.Quadro != nil {
			for _, e := range v.Quadro.Entregas {
				if _, err := fmt.Fprintf(a.Out, "  %s C%d R%d %s %s %s %s\n", output.Quote(e.US), e.Ciclo, e.Rodada, output.Quote(e.Papel), e.Situacao, e.EstadoEnvio, e.TransicaoEstado); err != nil {
					return err
				}
			}
		}
		if v.Lote != nil {
			if err := textoAcompanhamento(a.Out, *v.Lote); err != nil {
				return err
			}
		}
	}
	if !continuo {
		_, err := fmt.Fprintf(a.Out, "Saída %s, ondas pendentes %v\n", r.Motivo, r.Pendentes)
		return err
	}
	return nil
}
