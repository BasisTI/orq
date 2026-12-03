package central

import "context"

// Acoes diz ao daemon o que o diário ganhou desde o Cursor anterior e pede trabalho na máquina
// dele. O que há a fazer continua guardado no banco (aviso devido, nome esperado do pane, MR
// mesclada): a ação perdida ou da máquina desligada é entregue quando o daemon voltar a perguntar.
type Acoes struct {
	Cursor int64 `json:"cursor"` // o maior evento visto
	// Avisos: há pendência, resposta ou mensagem que pode pedir aviso ao coordenador.
	Avisos bool `json:"avisos"`
	// Nomes: o nome esperado de um pane de coordenador pode ter mudado.
	Nomes bool `json:"nomes"`
	// Limpeza: uma MR ou o andamento de uma US mudou; pode haver recursos a limpar.
	Limpeza bool `json:"limpeza"`
}

// Alguma diz se há ação a entregar.
func (a Acoes) Alguma() bool { return a.Avisos || a.Nomes || a.Limpeza }

// Os eventos que pedem cada ação. O que o próprio daemon grava ao agir (aviso entregue ou
// falhado, nome do pane, item limpo) fica de fora, para uma ação não acordar a seguinte sem fim.
var (
	eventosDeAviso   = []string{"coord.registrar", "pend.add", "pend.responder", "msg.enviar"}
	eventosDeNome    = []string{"coord.registrar", "onda.criar", "onda.adicionar", "onda.encerrar"}
	eventosDeLimpeza = []string{"mr.estado", "us.status", "pend.resolver", "onda.encerrar", "recursos.gravar", "recursos.reabrir"}
)

// AcoesDesde olha o diário depois do evento desde. Com desde zero, ou maior que o último evento (o
// banco foi trocado), pede tudo.
func (s *Store) AcoesDesde(ctx context.Context, desde int64) (Acoes, error) {
	var a Acoes
	err := s.ler(ctx, func(tx *tx) error {
		// O canal aberto com um token revogado se encerra aqui.
		if err := conferirToken(ctx, tx); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM evento`).Scan(&a.Cursor); err != nil {
			return err
		}
		if desde <= 0 || desde > a.Cursor {
			a.Avisos, a.Nomes, a.Limpeza = true, true, true
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT tipo FROM evento WHERE id > ?`, desde)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tipo string
			if err := rows.Scan(&tipo); err != nil {
				return err
			}
			a.Avisos = a.Avisos || contem(eventosDeAviso, tipo)
			a.Nomes = a.Nomes || contem(eventosDeNome, tipo)
			a.Limpeza = a.Limpeza || contem(eventosDeLimpeza, tipo)
		}
		return rows.Err()
	})
	return a, err
}
