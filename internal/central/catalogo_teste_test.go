package central

import (
	"context"
	"encoding/json"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// codigoErro devolve o código do envelope de erro ("" sem erro), sem quebrar com err nil.
func codigoErro(err error) string {
	if err == nil {
		return ""
	}
	return output.AsError(err).Code
}

// responderOpcaoCatalogo adapta os controles positivos legados à regra R12 (O2/O7): a Central não
// interpreta texto livre ("Sim, autorizo…"), então a pendência passa a exibir as opções tipadas do
// catálogo controlado e a pessoa escolhe a opção 1 (ação e título com origem comum).
func responderOpcaoCatalogo(st *Store, c *Coordenador, ref refs.Pend, acao, titulo string) error {
	ctx := context.Background()
	opcoes := []Opcao{
		{ID: 1, Titulo: titulo, Descricao: "Escolha do catálogo controlado.", Recomendada: true, Acao: acao},
		{ID: 2, Titulo: "Recusar", Descricao: "Recusar a proposta.", Acao: AcaoRecusar},
	}
	b, err := json.Marshal(opcoes)
	if err != nil {
		return err
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE pendencia SET opcoes = $1 WHERE projeto = $2 AND ref = $3 AND numero = $4`,
		string(b), ref.US.Projeto, ref.US.Ref, ref.Numero); err != nil {
		return err
	}
	op := 1
	_, err = st.ResponderPendencia(ctx, c, ref, Resposta{Opcao: &op, Por: "chat"})
	return err
}
