package central

import (
	"context"
	"fmt"

	"github.com/BasisTI/orq/internal/output"
)

// Papéis (US #57). Toda onda tem um dono, quem a criou. O Desenvolvedor vê e opera só as
// próprias; o Gerente (client role orq-gerente do Keycloak, em Usuario.Gerente) vê todas e, nas
// alheias, só se comunica: responde pendências e envia mensagens. Este arquivo é o único ponto
// que decide isso.
//
// Contexto sem usuário é chamada de dentro do processo (a página pública, os testes): não há
// recorte. Toda rota autenticada do orq servidor põe o usuário no contexto.

// CodigoSomenteComunicacao é o erro do Gerente que tenta operar uma onda alheia (403 na API).
const CodigoSomenteComunicacao = "somente_comunicacao"

// CodigoOndaNaoEncontrada é o 404 da onda que não existe ou que quem pede não vê.
const CodigoOndaNaoEncontrada = "onda_nao_encontrada"

const codigoCoordenadorAlheio = "coordenador_de_outro_usuario"

type chaveProprias struct{}

// soProprias recorta o contexto às ondas do próprio usuário, mesmo para o Gerente: é o que o
// daemon e o que age na máquina usam (os panes são de cada máquina; o aviso de uma onda alheia
// cairia no pane errado e o dono nunca o receberia).
func soProprias(ctx context.Context) context.Context {
	return context.WithValue(ctx, chaveProprias{}, true)
}

// recorte diz se quem pede vê só as ondas de um dono, e qual.
func recorte(ctx context.Context) (dono string, restrito bool) {
	u, ok := UsuarioDoContexto(ctx)
	if !ok {
		return "", false
	}
	proprias, _ := ctx.Value(chaveProprias{}).(bool)
	if u.Gerente && !proprias {
		return "", false
	}
	return u.ID, true
}

// condicaoDono é o filtro SQL do recorte sobre a coluna de dono; vazio quando não há recorte.
// Onda sem dono não casa.
func condicaoDono(ctx context.Context, coluna string) (string, []any) {
	dono, restrito := recorte(ctx)
	if !restrito {
		return "", nil
	}
	return " AND " + coluna + " = ?", []any{dono}
}

func ve(ctx context.Context, dono string) bool {
	d, restrito := recorte(ctx)
	return !restrito || d == dono
}

func ehDono(ctx context.Context, dono string) bool {
	u, ok := UsuarioDoContexto(ctx)
	return !ok || u.ID == dono
}

func ondaNaoEncontrada(id int64) error {
	return &output.Error{Code: CodigoOndaNaoEncontrada, Cause: fmt.Sprintf("onda %d não existe", id), Recovery: "veja as ondas com orq onda list", Exit: output.ExitNotFound}
}

func somenteComunicacao(alvo string) error {
	return &output.Error{Code: CodigoSomenteComunicacao, Cause: alvo + " é de outra pessoa: como Gerente você vê, responde pendências e envia mensagens, mas não opera",
		Recovery: "peça ao dono da onda; nas suas próprias ondas você opera normalmente", Exit: output.ExitConflict}
}

// verOndaID confere que a onda existe e que quem pede a vê, e devolve o dono dela ("" sem dono).
func verOndaID(ctx context.Context, q querier, id int64) (string, error) {
	var dono *string
	err := q.QueryRowContext(ctx, `SELECT dono_id FROM onda WHERE id = ?`, id).Scan(&dono)
	if semLinha(err) {
		return "", ondaNaoEncontrada(id)
	}
	if err != nil {
		return "", err
	}
	d := ""
	if dono != nil {
		d = *dono
	}
	if !ve(ctx, d) {
		// Para o daemon do Gerente, a onda alheia não é invisível: é só de comunicação.
		if u, ok := UsuarioDoContexto(ctx); ok && u.Gerente {
			return "", somenteComunicacao(fmt.Sprintf("a onda %d", id))
		}
		return "", ondaNaoEncontrada(id)
	}
	return d, nil
}

// operarOnda é verOndaID para quem vai operar a onda: só o dono.
func operarOnda(ctx context.Context, q querier, id int64) error {
	dono, err := verOndaID(ctx, q, id)
	if err != nil {
		return err
	}
	if !ehDono(ctx, dono) {
		return somenteComunicacao(fmt.Sprintf("a onda %d", id))
	}
	return nil
}

// ConferirOperacao diz se quem pede pode operar a onda; quem age na máquina o pergunta antes de
// remover qualquer coisa.
func (s *Store) ConferirOperacao(ctx context.Context, ondaID int64) error {
	return s.ler(ctx, func(tx *tx) error { return operarOnda(ctx, tx, ondaID) })
}

// coordenadorLivre recusa usar o coordenador que conduz uma onda aberta de outra pessoa: o nome
// é de todos, e registrá-lo de novo ou criar uma onda nele desviaria os avisos do dono.
func coordenadorLivre(ctx context.Context, q querier, nome string) error {
	u, ok := UsuarioDoContexto(ctx)
	if !ok {
		return nil
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM onda WHERE coordenador = ? AND encerrada_em IS NULL AND dono_id IS DISTINCT FROM ?`, nome, u.ID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return conflito(codigoCoordenadorAlheio, "o coordenador "+nome+" conduz uma onda aberta de outra pessoa", "registre um coordenador com outro nome")
	}
	return nil
}

// paneDeAviso é o pane a que os avisos da onda podem ir, na máquina dela; nulo quando não há
// destino. O nome do coordenador é de todos e pode ter sido reutilizado (ou a onda criada num que
// outra pessoa registrou): o pane de outro usuário não recebe o aviso, que segue devido. O
// coordenador sem registrante é anterior aos papéis e continua valendo.
func paneDeAviso(ctx context.Context, q querier, ondaID int64) (*string, error) {
	var pane *string
	err := q.QueryRowContext(ctx, `SELECT CASE WHEN cm.maquina_id IS NOT NULL THEN cm.pane_id WHEN c.maquina_id IS NULL OR o.maquina_id IS NULL THEN c.pane_id END
		FROM onda o JOIN coordenador c ON c.nome = o.coordenador LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = o.maquina_id
		WHERE o.id = ? AND (c.registrado_por IS NULL OR c.registrado_por = o.dono_id)`, ondaID).Scan(&pane)
	if semLinha(err) {
		return nil, nil
	}
	return pane, err
}

// agindo diz se o contexto é o de quem age na máquina (soProprias).
func agindo(ctx context.Context) bool {
	proprias, _ := ctx.Value(chaveProprias{}).(bool)
	return proprias
}

// condicaoMaquina restringe, para quem age numa máquina, às ondas que executam nela. Sem máquina
// no contexto, ou fora do recorte de quem age, não restringe.
func condicaoMaquina(ctx context.Context, q querier, coluna string) (string, []any, error) {
	if !agindo(ctx) {
		return "", nil, nil
	}
	m, err := maquinaLida(ctx, q)
	if err != nil || m == 0 {
		return "", nil, err
	}
	return " AND " + coluna + " = ?", []any{m}, nil
}

// condicaoDaqui é o recorte de quem age na máquina sobre a tabela onda (ou o apelido dela): as
// ondas do usuário que executam ali. É o que o daemon recebe: ação de outra máquina fica guardada
// até ela voltar.
func condicaoDaqui(ctx context.Context, q querier, onda string) (string, []any, error) {
	ctx = soProprias(ctx)
	filtro, args := condicaoDono(ctx, onda+".dono_id")
	f, a, err := condicaoMaquina(ctx, q, onda+".maquina_id")
	return filtro + f, append(args, a...), err
}

// condicaoCoord é o recorte sobre coordenador: o que tem onda de quem pede ou foi registrado por
// quem pede.
func condicaoCoord(ctx context.Context) (string, []any) {
	dono, restrito := recorte(ctx)
	if !restrito {
		return "", nil
	}
	proprias, _ := ctx.Value(chaveProprias{}).(bool)
	registrado := "coordenador.registrado_por = ?"
	if proprias {
		// Para o daemon, o coordenador registrado só conta enquanto não conduz onda alheia.
		registrado = "coordenador.registrado_por = ? AND NOT EXISTS (SELECT 1 FROM onda a WHERE a.coordenador = coordenador.nome AND a.encerrada_em IS NULL)"
	}
	return " AND (" + registrado + " OR EXISTS (SELECT 1 FROM onda o WHERE o.coordenador = coordenador.nome AND o.dono_id = ?))", []any{dono, dono}
}
