package central

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// Valores aceitos para a autorização e a ordem de uma onda.
var (
	Autorizacoes = []string{"plano", "mr-pronta", "merge"}
	Ordens       = []string{"estrita", "livre"}
)

// Limites explica, para quem despacha, até onde cada autorização deixa ir. `done` numa US quer
// dizer que ela chegou a esse limite, e é isso que libera quem depende dela.
var Limites = map[string]string{
	"plano":     "só o planejamento: marque done quando o plano estiver aprovado",
	"mr-pronta": "até a MR pronta para revisão humana, sem merge: marque done com a MR pronta",
	"merge":     "até o merge: marque done com a MR mesclada",
}

// Onda é um grupo de US conduzido por um coordenador com uma autorização declarada.
type Onda struct {
	ID          int64  `json:"id"`
	Coordenador string `json:"coordenador"`
	Titulo      string `json:"titulo"`
	// Nome é o nome da onda no pane do coordenador: o gravado em `orq onda criar --nome` ou, nas
	// ondas antigas, o início do título quando é um nome válido. Vazio quando não há nenhum dos
	// dois: o orq não renomeia o pane por essa onda.
	Nome           string  `json:"nome"`
	AutorizacaoAte string  `json:"autorizacao_ate"`
	Ordem          string  `json:"ordem"`
	Modelo         *string `json:"modelo"`  // id do modelo do coordenador da onda
	Esforco        *string `json:"esforco"` // nível de esforço do coordenador da onda
	CriadaEm       string  `json:"criada_em"`
	EncerradaEm    *string `json:"encerrada_em"`
	// Campos de pausa explícita e monitoramento de inatividade (US #194; aditivos no snapshot v1).
	PausadaEm         *string          `json:"pausada_em,omitempty"`
	PausaMotivo       *string          `json:"pausa_motivo,omitempty"`
	PausadaPor        *string          `json:"pausada_por,omitempty"`
	UltimaAtividadeEm *string          `json:"ultima_atividade_em,omitempty"`
	Inatividade       *InatividadeOnda `json:"inatividade"`
	// Dono é quem criou a onda; nulo só em onda anterior aos usuários.
	Dono *Usuario `json:"dono"`
	// Maquina é onde a onda executa: a de criação. Nula só em onda anterior às máquinas. Com ela
	// offline, o que a onda mostra está vencido.
	Maquina *Maquina `json:"maquina"`
	// Runtime, CanalRuntime, CoreID e VinculoInstanciaID são travados na criação da onda
	// (A1 / R2 #1 / D2) e nunca mudam mesmo se o coordenador renovar o cadastro depois.
	Runtime            string            `json:"runtime,omitempty"`
	CanalRuntime       string            `json:"canal_runtime,omitempty"`
	CoreID             string            `json:"core_id,omitempty"`
	VinculoInstanciaID *int64            `json:"vinculo_instancia_id,omitempty"`
	VinculoInstancia   *VinculoInstancia `json:"vinculo_instancia,omitempty"`
	US                 []US              `json:"us"`
	Mensagens          []Mensagem        `json:"mensagens"`
}

// PaneCoordApresentacao descreve o estado do rótulo real do pane do coordenador de uma onda para
// apresentação na web. É retornado apenas na projeção local SnapshotWeb; não cruza a API nem
// altera o JSON do snapshot.
type PaneCoordApresentacao struct {
	// Rotulo é o rótulo efetivo do pane no Herdr (`label` em `herdr api snapshot`), aparado;
	// vazio quando indisponível, ausente, sem rótulo, com erro de coleta ou sem vínculo com a
	// máquina da onda.
	Rotulo string
	// Indisponivel é verdadeiro quando não há rótulo real utilizável para o pane desta onda.
	Indisponivel bool
	// Motivo detalha a indisponibilidade: "sem_pane", "sem_sessao", "erro_herdr",
	// "maquina_offline", "pane_ausente", "sem_rotulo".
	Motivo string
}

// NovaOnda são os dados de `orq onda criar`.
type NovaOnda struct {
	Titulo  string
	Nome    string // nome da onda no pane do coordenador (NomeValido); vazio só em quem não renomeia o pane
	Projeto string // completa as US sem projeto; vazio usa o projeto padrão do coordenador
	Ate     string // vazio = mr-pronta
	Ordem   string // vazio = livre
	Modelo  *string
	Esforco *string
	US      []refs.US
	Deps    [][2]refs.US // {dependente, dependência}
}

// nomeOndaRe é o nome de agente que o Herdr aceita.
var nomeOndaRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// NomeValido diz se nome serve de nome de onda e de agente do Herdr: `[a-z][a-z0-9_-]{0,31}`.
func NomeValido(nome string) bool { return nomeOndaRe.MatchString(nome) }

// nomeDoTitulo é o nome das ondas antigas: a primeira palavra do título, se for um nome válido.
func nomeDoTitulo(titulo string) string {
	if p := strings.Fields(titulo); len(p) > 0 && NomeValido(p[0]) {
		return p[0]
	}
	return ""
}

// PaneEsperado é o pane de um coordenador e o nome que ele deve ter agora: o da onda aberta
// mais recente dele. Nome vazio quer dizer que essa onda não tem nome (onda antiga com título
// sem nome válido) e o orq não renomeia o pane. Sem onda aberta, o coordenador não aparece.
type PaneEsperado struct {
	Coordenador        string
	Pane               string
	OndaID             int64
	Nome               string
	Runtime            string `json:"runtime,omitempty"`
	CanalRuntime       string `json:"canal_runtime,omitempty"`
	CoreID             string `json:"core_id,omitempty"`
	VinculoInstanciaID *int64 `json:"vinculo_instancia_id,omitempty"`
}

// PanesEsperados devolve, por coordenador registrado com pane e com onda aberta, o nome que o
// rótulo e o agente do pane têm de ter. Com várias ondas abertas vale a mais recente (maior id).
func (s *Store) PanesEsperados(ctx context.Context) ([]PaneEsperado, error) {
	var out []PaneEsperado
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		out, err = s.panesEsperados(soProprias(ctx), tx, "")
		return err
	})
	return out, err
}

// PaneEsperadoDe é o PaneEsperado de um coordenador; nulo quando ele não tem pane registrado ou
// não tem onda aberta.
func (s *Store) PaneEsperadoDe(ctx context.Context, coord string) (*PaneEsperado, error) {
	var out []PaneEsperado
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		out, err = s.panesEsperados(soProprias(ctx), tx, coord)
		return err
	})
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

func (s *Store) panesEsperados(ctx context.Context, q querier, coord string) ([]PaneEsperado, error) {
	cs, err := s.listarCoords(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []PaneEsperado
	for _, c := range cs {
		if c.PaneID == nil || *c.PaneID == "" || (coord != "" && c.Nome != coord) {
			continue
		}
		var id int64
		var nome *string
		var titulo, rt, canal, coreID string
		var vinculoID *int64
		filtro, extra := condicaoDono(ctx, "dono_id")
		daqui, a, err := condicaoMaquina(ctx, q, "maquina_id")
		if err != nil {
			return nil, err
		}
		filtro, extra = filtro+daqui, append(extra, a...)
		cols := `id, nome, titulo, runtime, canal_runtime, core_id, vinculo_instancia_id`
		if s.ultima < 37 {
			cols = `id, nome, titulo, 'herdr', '', '', NULL::BIGINT`
		}
		err = q.QueryRowContext(ctx, `SELECT `+cols+` FROM onda WHERE coordenador = ? AND encerrada_em IS NULL`+filtro+` ORDER BY id DESC LIMIT 1`, append([]any{c.Nome}, extra...)...).Scan(&id, &nome, &titulo, &rt, &canal, &coreID, &vinculoID)
		if semLinha(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		pane := *c.PaneID
		if vinculoID != nil && *vinculoID > 0 {
			if v, errV := carregarVinculoInstancia(ctx, q, *vinculoID); errV == nil && v != nil && v.PaneID != "" {
				pane = v.PaneID
			}
		}
		out = append(out, PaneEsperado{
			Coordenador:        c.Nome,
			Pane:               pane,
			OndaID:             id,
			Nome:               nomeEfetivo(nome, titulo),
			Runtime:            rt,
			CanalRuntime:       canal,
			CoreID:             coreID,
			VinculoInstanciaID: vinculoID,
		})
	}
	return out, nil
}

func nomeEfetivo(nome *string, titulo string) string {
	if nome != nil && NomeValido(*nome) {
		return *nome
	}
	return nomeDoTitulo(titulo)
}

// CriarOnda grava a onda e as US dela em wait, na ordem dada. Uma US numa onda aberta não
// entra em outra. Uma US de onda encerrada muda de onda: guarda o status se a onda nova tem o
// mesmo limite (--ate) e volta a wait se o limite é outro, com evento us.status explicando.
func (s *Store) CriarOnda(ctx context.Context, coord Coordenador, n NovaOnda) (Onda, error) {
	titulo := strings.TrimSpace(n.Titulo)
	if titulo == "" || temControle(titulo) {
		return Onda{}, uso("título da onda vazio ou com caractere de controle", "")
	}
	nome := strings.TrimSpace(n.Nome)
	if nome != "" && !NomeValido(nome) {
		return Onda{}, uso(fmt.Sprintf("--nome %q inválido", nome), "use o nome da onda como nome de agente do Herdr: letra minúscula e até 31 letras minúsculas, dígitos, - ou _")
	}
	ate, ordem := valorOu(n.Ate, "mr-pronta"), valorOu(n.Ordem, "livre")
	if !contem(Autorizacoes, ate) {
		return Onda{}, uso(fmt.Sprintf("--ate %q inválido", ate), "use "+strings.Join(Autorizacoes, ", "))
	}
	if !contem(Ordens, ordem) {
		return Onda{}, uso(fmt.Sprintf("--ordem %q inválida", ordem), "use "+strings.Join(Ordens, " ou "))
	}
	if err := validarModelo("--modelo", n.Modelo); err != nil {
		return Onda{}, err
	}
	if err := validarModelo("--esforco", n.Esforco); err != nil {
		return Onda{}, err
	}
	if len(n.US) == 0 {
		return Onda{}, uso("onda sem US", "passe --us 215,216")
	}
	projeto := n.Projeto
	if projeto == "" && coord.ProjetoPadrao != nil {
		projeto = *coord.ProjetoPadrao
	}
	completar := func(u refs.US) (refs.US, error) {
		if u.Projeto != "" {
			return u, nil
		}
		if projeto == "" {
			return u, uso(refs.Exibir(u.Ref)+" sem projeto", "passe --projeto <slug> ou registre o coordenador com --projeto")
		}
		p, err := refs.ValidarProjeto(projeto)
		if err != nil {
			return u, uso(err.Error(), "")
		}
		return refs.US{Projeto: p, Ref: u.Ref}, nil
	}
	posicao := map[refs.US]int{}
	lista := make([]refs.US, 0, len(n.US))
	for _, u := range n.US {
		u, err := completar(u)
		if err != nil {
			return Onda{}, err
		}
		if _, dup := posicao[u]; dup {
			return Onda{}, uso(u.Chave()+" repetida em --us", "")
		}
		posicao[u] = len(lista) + 1
		lista = append(lista, u)
	}
	deps := map[refs.US][]refs.US{}
	for _, d := range n.Deps {
		de, err := completar(d[0])
		if err != nil {
			return Onda{}, err
		}
		para, err := completar(d[1])
		if err != nil {
			return Onda{}, err
		}
		for _, u := range []refs.US{de, para} {
			if _, ok := posicao[u]; !ok {
				return Onda{}, uso(u.Chave()+" está em --depende mas não em --us", "dependências ligam US da mesma onda")
			}
		}
		if de == para {
			return Onda{}, uso(de.Chave()+" depende de si mesma", "")
		}
		if ordem == "estrita" && posicao[para] > posicao[de] {
			return Onda{}, uso(fmt.Sprintf("em ordem estrita, %s não pode depender de %s, que vem depois", de.Chave(), para.Chave()), "reordene --us")
		}
		deps[de] = append(deps[de], para)
	}
	if ciclo := acharCiclo(lista, deps); ciclo != "" {
		return Onda{}, uso("dependência circular: "+ciclo, "")
	}

	var id int64
	err := s.escrever(ctx, func(tx *tx) error {
		quem, _ := UsuarioDoContexto(ctx)
		if err := coordenadorLivre(ctx, tx, coord.Nome); err != nil {
			// Criar onda por ele é operar no que é de outra pessoa: ao Gerente, o 403 da matriz.
			if quem.Gerente && output.AsError(err).Code == codigoCoordenadorAlheio {
				return somenteComunicacao("o coordenador " + coord.Nome + ", que conduz uma onda aberta de outra pessoa")
			}
			return err
		}
		agora := s.agora()
		// A onda executa na máquina em que foi criada.
		maquina, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		modelo, esforco := n.Modelo, n.Esforco
		if modelo == nil {
			modelo, esforco = coord.Modelo, coord.Esforco
			if modelo == nil {
				var cm, ce *string
				if err := tx.QueryRowContext(ctx, `SELECT modelo, esforco FROM coordenador WHERE nome = ?`, coord.Nome).Scan(&cm, &ce); err != nil && !semLinha(err) {
					return err
				}
				modelo, esforco = cm, ce
			}
			if n.Esforco != nil {
				esforco = n.Esforco
			}
		}
		// Fixa o runtime e a chave interna imutável do vínculo de instância na criação da onda (A1 / R2 #1).
		coordAtual, err := s.coordPorNome(ctx, tx, coord.Nome)
		if err != nil && !semLinha(err) {
			return err
		}
		rtOnda := coordAtual.Runtime
		if rtOnda == "" {
			rtOnda = valorOu(coord.Runtime, RuntimeHerdr)
		}
		if rtOnda == RuntimeHerdrCore {
			if err := exigirAPIDesktop(ctx, "CriarOnda"); err != nil {
				return err
			}
		}
		canalOnda := coordAtual.CanalRuntime
		coreOnda := coordAtual.CoreID
		vinculoOnda := coordAtual.VinculoInstanciaID
		if s.ultima < 37 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO onda (coordenador, titulo, nome, autorizacao_ate, ordem, modelo, esforco, criada_em, dono_id, maquina_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
				coord.Nome, titulo, nulo(nome), ate, ordem, modelo, esforco, agora, nulo(quem.ID), nuloInt(maquina)).Scan(&id); err != nil {
				return err
			}
		} else {
			if err := tx.QueryRowContext(ctx, `INSERT INTO onda (coordenador, titulo, nome, autorizacao_ate, ordem, modelo, esforco, criada_em, dono_id, maquina_id, runtime, canal_runtime, core_id, vinculo_instancia_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
				coord.Nome, titulo, nulo(nome), ate, ordem, modelo, esforco, agora, nulo(quem.ID), nuloInt(maquina), rtOnda, canalOnda, coreOnda, vinculoOnda).Scan(&id); err != nil {
				return err
			}
		}
		chaves := make([]string, len(lista))
		movidas := []string{}
		var reiniciadas []evento
		for i, u := range lista {
			chaves[i] = u.Chave()
			if err := s.atribuirTom(ctx, tx, u.Projeto, coord.Nome); err != nil {
				return err
			}
			movida, reinicio, err := s.colocarUS(ctx, tx, coord.Nome, id, ate, u, i+1, agora)
			if movida != "" {
				movidas = append(movidas, movida)
			}
			if reinicio != nil {
				reiniciadas = append(reiniciadas, *reinicio)
			}
			if err != nil {
				return err
			}
		}
		depende := map[string][]string{}
		for de, paras := range deps {
			for _, para := range paras {
				if _, err := tx.ExecContext(ctx, `INSERT INTO dependencia (projeto, ref, dep_projeto, dep_ref) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, de.Projeto, de.Ref, para.Projeto, para.Ref); err != nil {
					return err
				}
				depende[de.Chave()] = append(depende[de.Chave()], para.Chave())
			}
		}
		detalhe := map[string]any{"titulo": titulo, "nome": nome, "autorizacao_ate": ate, "ordem": ordem, "us": chaves, "depende_de": depende}
		if modelo != nil {
			detalhe["modelo"] = *modelo
		}
		if esforco != nil {
			detalhe["esforco"] = *esforco
		}
		if len(movidas) > 0 {
			detalhe["movidas"] = movidas
		}
		return s.entradaOndaTx(ctx, tx, evento{coordenador: coord.Nome, ondaID: id, tipo: "onda.criar", detalhe: detalhe}, reiniciadas)
	})
	if err != nil {
		return Onda{}, err
	}
	return s.VerOnda(ctx, id)
}

// colocarUS põe a US na onda `id` (limite `ate`), na posição dada. US nova entra em wait; a de
// onda encerrada muda de onda (movida diz de qual) e perde as dependências antigas, guardando o
// status se o limite é o mesmo e voltando a wait, com o evento devolvido em reinicio, se é outro.
// A de onda aberta é recusada com us_em_outra_onda (us_indisponivel para quem não vê aquela onda),
// e a que já está nesta onda, com us_ja_na_onda.
func (s *Store) colocarUS(ctx context.Context, tx *tx, coord string, id int64, ate string, u refs.US, posicao int, agora string) (movida string, reinicio *evento, err error) {
	var ondaAtual int64
	var encerrada *string
	var ateAntigo, status string
	var ciclo int
	err = tx.QueryRowContext(ctx, `SELECT us.onda_id, onda.encerrada_em, onda.autorizacao_ate, us.status, us.ciclo FROM us JOIN onda ON onda.id = us.onda_id WHERE us.projeto = ? AND us.ref = ?`, u.Projeto, u.Ref).
		Scan(&ondaAtual, &encerrada, &ateAntigo, &status, &ciclo)
	switch {
	case semLinha(err):
		_, err = tx.ExecContext(ctx, `INSERT INTO us (projeto, ref, onda_id, posicao, status, atualizado_em) VALUES (?, ?, ?, ?, 'wait', ?)`, u.Projeto, u.Ref, id, posicao, agora)
	case err != nil:
	case encerrada == nil && ondaAtual == id:
		err = conflito("us_ja_na_onda", fmt.Sprintf("%s já está na onda %d", u.Chave(), id), "")
	case encerrada == nil:
		// Quem não vê a onda onde a US está só fica sabendo que ela não está disponível.
		if _, errVer := verOndaID(ctx, tx, ondaAtual); errVer != nil {
			err = conflito("us_indisponivel", u.Chave()+" não está disponível para esta onda", "tire "+u.Chave()+" da lista")
			break
		}
		err = conflito("us_em_outra_onda", fmt.Sprintf("%s já está na onda %d, aberta", u.Chave(), ondaAtual), fmt.Sprintf("encerre a onda %d ou tire %s da lista", ondaAtual, u.Chave()))
	default:
		if err = s.encerrarEsperasTx(ctx, tx, ondaAtual, coord, "mudança de onda", "AND projeto=? AND ref=?", u.Projeto, u.Ref); err != nil {
			return
		}
		movida = fmt.Sprintf("%s (da onda %d)", u.Chave(), ondaAtual)
		if _, err = tx.ExecContext(ctx, `DELETE FROM dependencia WHERE projeto = ? AND ref = ?`, u.Projeto, u.Ref); err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE us SET onda_id = ?, posicao = ?, atualizado_em = ? WHERE projeto = ? AND ref = ?`, id, posicao, agora, u.Projeto, u.Ref)
		}
		// O pane é da máquina onde a US rodava: noutra, o mesmo id é outro pane.
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE us SET pane_id = NULL WHERE projeto = ? AND ref = ?
				AND (SELECT maquina_id FROM onda WHERE id = ?) IS DISTINCT FROM (SELECT maquina_id FROM onda WHERE id = ?)`, u.Projeto, u.Ref, ondaAtual, id)
		}
		// O status vale para o limite da onda de onde a US veio: com outro limite, ela
		// recomeça em wait (o done de um plano aprovado não é a MR pronta da onda nova)
		// e abre um novo ciclo para preservar o histórico de revisões/telemetria da onda anterior.
		if err == nil && ateAntigo != ate && status != "wait" {
			novoCiclo := proximoCiclo(ciclo, true)
			_, err = tx.ExecContext(ctx, `UPDATE us SET status = 'wait', ciclo = ? WHERE projeto = ? AND ref = ?`, novoCiclo, u.Projeto, u.Ref)
			reinicio = &evento{coordenador: coord, ondaID: id, projeto: u.Projeto, ref: u.Ref, tipo: "us.status",
				detalhe: map[string]any{"de": status, "para": "wait", "status": "wait", "ciclo": novoCiclo,
					"motivo": fmt.Sprintf("veio da onda %d (até %s) para a onda %d (até %s): o status valia para o limite anterior", ondaAtual, ateAntigo, id, ate)}}
		}
	}
	return movida, reinicio, err
}

// NovaAdicao são os dados de `orq onda adicionar`.
type NovaAdicao struct {
	Projeto string // completa as US sem projeto; vazio usa o projeto padrão do coordenador
	US      []refs.US
	Apos    *refs.US // vazio = no fim da onda
}

// AdicionarUS inclui US numa onda aberta, no fim ou logo depois de `Apos`. A US nova entra em wait, ou com o status que já tinha se veio de onda encerrada de mesmo limite. A regra de
// quem já está em outra onda é a de CriarOnda: onda aberta recusa, onda encerrada cede a US.
// Não mexe nas dependências: as da US nova são as que ela já tinha (nenhuma, se veio de onda
// encerrada). `coord` pode ser nulo: o evento é então assinado pelo dono da onda, que também
// dá o projeto padrão.
func (s *Store) AdicionarUS(ctx context.Context, coord *Coordenador, id int64, n NovaAdicao) (Onda, error) {
	if len(n.US) == 0 {
		return Onda{}, uso("nenhuma US para adicionar", "passe as refs: orq onda adicionar <id> 215 216")
	}
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		var dono, ate string
		var encerrada *string
		err := tx.QueryRowContext(ctx, `SELECT coordenador, autorizacao_ate, encerrada_em FROM onda WHERE id = ?`, id).Scan(&dono, &ate, &encerrada)
		if err != nil {
			return err
		}
		if encerrada != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d foi encerrada em %s", id, *encerrada), "crie uma onda com orq onda criar")
		}
		assina, projeto := dono, n.Projeto
		if coord != nil {
			assina = coord.Nome
		}
		if projeto == "" {
			c := coord
			if c == nil || c.ProjetoPadrao == nil {
				d, err := s.coordPorNome(ctx, tx, dono)
				if err != nil {
					return err
				}
				c = &d
			}
			if c.ProjetoPadrao != nil {
				projeto = *c.ProjetoPadrao
			}
		}
		completar := func(u refs.US) (refs.US, error) {
			if u.Projeto != "" {
				return u, nil
			}
			if projeto == "" {
				return u, uso(refs.Exibir(u.Ref)+" sem projeto", "passe --projeto <slug> ou registre o coordenador com --projeto")
			}
			p, err := refs.ValidarProjeto(projeto)
			if err != nil {
				return u, uso(err.Error(), "")
			}
			return refs.US{Projeto: p, Ref: u.Ref}, nil
		}
		novas := make([]refs.US, 0, len(n.US))
		vistas := map[refs.US]bool{}
		for _, u := range n.US {
			u, err := completar(u)
			if err != nil {
				return err
			}
			if vistas[u] {
				return uso(u.Chave()+" repetida", "")
			}
			vistas[u] = true
			novas = append(novas, u)
		}
		posicao := 0
		if n.Apos == nil {
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(posicao), 0) FROM us WHERE onda_id = ?`, id).Scan(&posicao); err != nil {
				return err
			}
		} else {
			a, err := completar(*n.Apos)
			if err != nil {
				return err
			}
			err = tx.QueryRowContext(ctx, `SELECT posicao FROM us WHERE onda_id = ? AND projeto = ? AND ref = ?`, id, a.Projeto, a.Ref).Scan(&posicao)
			if semLinha(err) {
				return uso(a.Chave()+" (--apos) não está na onda "+fmt.Sprint(id), "veja as US da onda com orq onda ver "+fmt.Sprint(id))
			}
			if err != nil {
				return err
			}
		}
		// Abre espaço para as novas; uma US recusada adiante desfaz a transação inteira (rollback).
		if _, err := tx.ExecContext(ctx, `UPDATE us SET posicao = posicao + ? WHERE onda_id = ? AND posicao > ?`, len(novas), id, posicao); err != nil {
			return err
		}
		agora := s.agora()
		chaves := make([]string, len(novas))
		movidas := []string{}
		var reiniciadas []evento
		for i, u := range novas {
			chaves[i] = u.Chave()
			if err := s.atribuirTom(ctx, tx, u.Projeto, assina); err != nil {
				return err
			}
			movida, reinicio, err := s.colocarUS(ctx, tx, assina, id, ate, u, posicao+i+1, agora)
			if err != nil {
				return err
			}
			if movida != "" {
				movidas = append(movidas, movida)
			}
			if reinicio != nil {
				reiniciadas = append(reiniciadas, *reinicio)
			}
		}
		detalhe := map[string]any{"us": chaves}
		if n.Apos != nil {
			a, _ := completar(*n.Apos)
			detalhe["apos"] = a.Chave()
		}
		if len(movidas) > 0 {
			detalhe["movidas"] = movidas
		}
		return s.entradaOndaTx(ctx, tx, evento{coordenador: assina, ondaID: id, tipo: "onda.adicionar", detalhe: detalhe}, reiniciadas)
	})
	if err != nil {
		return Onda{}, err
	}
	return s.VerOnda(ctx, id)
}

// acharCiclo devolve um ciclo do grafo de dependências como "a → b → a", ou "".
func acharCiclo(nos []refs.US, deps map[refs.US][]refs.US) string {
	const (
		branco = iota
		cinza
		preto
	)
	cor := map[refs.US]int{}
	var pilha []refs.US
	var visitar func(u refs.US) string
	visitar = func(u refs.US) string {
		cor[u] = cinza
		pilha = append(pilha, u)
		for _, v := range deps[u] {
			switch cor[v] {
			case cinza:
				var partes []string
				dentro := false
				for _, p := range pilha {
					if p == v {
						dentro = true
					}
					if dentro {
						partes = append(partes, p.Chave())
					}
				}
				return strings.Join(append(partes, v.Chave()), " → ")
			case branco:
				if c := visitar(v); c != "" {
					return c
				}
			}
		}
		pilha = pilha[:len(pilha)-1]
		cor[u] = preto
		return ""
	}
	for _, u := range nos {
		if cor[u] == branco {
			if c := visitar(u); c != "" {
				return c
			}
		}
	}
	return ""
}

// VerOnda devolve a onda com as US, MRs e pendências.
func (s *Store) VerOnda(ctx context.Context, id int64) (Onda, error) {
	var o Onda
	err := s.ler(ctx, func(tx *tx) error {
		os, err := s.carregarOndas(ctx, tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if len(os) == 0 {
			return ondaNaoEncontrada(id)
		}
		o = os[0]
		return nil
	})
	return o, err
}

// OndaAberta devolve a única onda aberta do coordenador; com nenhuma ou várias, pede o id.
func (s *Store) OndaAberta(ctx context.Context, coord string) (Onda, error) {
	var o Onda
	err := s.ler(ctx, func(tx *tx) error {
		os, err := s.carregarOndas(ctx, tx, `WHERE coordenador = ? AND encerrada_em IS NULL`, coord)
		if err != nil {
			return err
		}
		// Com ondas em várias máquinas, vale a única desta.
		if len(os) > 1 {
			var daqui []Onda
			for _, x := range os {
				if x.Maquina != nil && x.Maquina.Esta {
					daqui = append(daqui, x)
				}
			}
			if len(daqui) == 1 {
				os = daqui
			}
		}
		switch len(os) {
		case 0:
			return naoEncontrado("o coordenador "+coord+" não tem onda aberta", "crie uma com orq onda criar")
		case 1:
			o = os[0]
			return nil
		}
		ids := make([]string, len(os))
		for i, x := range os {
			ids[i] = fmt.Sprint(x.ID)
		}
		return uso("o coordenador "+coord+" tem várias ondas abertas: "+strings.Join(ids, ", "), "passe o id: orq onda ver <id>")
	})
	return o, err
}

// FiltroOndas restringe orq onda list.
type FiltroOndas struct {
	Coord   string
	Abertas bool
}

// ListarOndas devolve as ondas por id, com as US.
func (s *Store) ListarOndas(ctx context.Context, f FiltroOndas) ([]Onda, error) {
	var where []string
	var args []any
	if f.Coord != "" {
		where, args = append(where, "coordenador = ?"), append(args, f.Coord)
	}
	if f.Abertas {
		where = append(where, "encerrada_em IS NULL")
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	var os []Onda
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		os, err = s.carregarOndas(ctx, tx, clause, args...)
		return err
	})
	return os, err
}

// EncerrarOnda marca a onda como encerrada; as US ficam como estão.
func (s *Store) EncerrarOnda(ctx context.Context, coord string, id int64) (Onda, error) {
	err := s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		var encerrada *string
		var dono string
		err := tx.QueryRowContext(ctx, `SELECT coordenador, encerrada_em FROM onda WHERE id = ?`, id).Scan(&dono, &encerrada)
		if err != nil {
			return err
		}
		if encerrada != nil {
			return conflito("onda_encerrada", fmt.Sprintf("a onda %d já foi encerrada em %s", id, *encerrada), "")
		}
		if err := s.reconciliarMescladasNulasDaOnda(ctx, tx, id, dono); err != nil {
			return err
		}
		if err := s.encerrarEsperasTx(ctx, tx, id, dono, "onda encerrada", ""); err != nil {
			return err
		}
		if err := s.resolverInatividadeAbertaTx(ctx, tx, id, valorOu(coord, dono), "onda_encerrada", ""); err != nil {
			return err
		}
		qEnc := `UPDATE onda SET encerrada_em = ? WHERE id = ?`
		if s.ultima >= 39 {
			qEnc = `UPDATE onda SET encerrada_em = ?, pausada_em = NULL, pausa_motivo = NULL, pausada_por = NULL WHERE id = ?`
		}
		if _, err := tx.ExecContext(ctx, qEnc, s.agora(), id); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{coordenador: valorOu(coord, dono), ondaID: id, tipo: "onda.encerrar", detalhe: map[string]any{}})
	})
	if err != nil {
		return Onda{}, err
	}
	return s.VerOnda(ctx, id)
}

// EncerrarOndaSePronta encerra a onda só se, dentro da própria transação de escrita, a regra de
// encerramento ainda diz pronta. É o que o daemon usa: a decisão dele vem de um snapshot lido
// antes de limpar o Docker, e uma US adicionada nesse intervalo (orq onda adicionar) tira a onda
// de pronta. Devolve encerrada=false, sem gravar nada, se a onda deixou de estar pronta ou já foi
// encerrada. O `orq onda encerrar` manual segue incondicional (EncerrarOnda).
func (s *Store) EncerrarOndaSePronta(ctx context.Context, coord string, id int64) (encerrada bool, err error) {
	err = s.escrever(ctx, func(tx *tx) error {
		if err := operarOnda(ctx, tx, id); err != nil {
			return err
		}
		os, err := s.carregarOndas(ctx, tx, `WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if len(os) == 0 {
			return ondaNaoEncontrada(id)
		}
		if e := EncerramentoDe(os[0]); e == nil || !e.Pronta {
			return nil
		}
		if err := s.encerrarEsperasTx(ctx, tx, id, os[0].Coordenador, "onda encerrada", ""); err != nil {
			return err
		}
		if err := s.resolverInatividadeAbertaTx(ctx, tx, id, valorOu(coord, os[0].Coordenador), "onda_encerrada", ""); err != nil {
			return err
		}
		qEnc := `UPDATE onda SET encerrada_em = ? WHERE id = ?`
		if s.ultima >= 39 {
			qEnc = `UPDATE onda SET encerrada_em = ?, pausada_em = NULL, pausa_motivo = NULL, pausada_por = NULL WHERE id = ?`
		}
		if _, err := tx.ExecContext(ctx, qEnc, s.agora(), id); err != nil {
			return err
		}
		encerrada = true
		return s.registrar(ctx, tx, evento{coordenador: valorOu(coord, os[0].Coordenador), ondaID: id, tipo: "onda.encerrar", detalhe: map[string]any{}})
	})
	return encerrada, err
}

// Bloqueio é uma US em wait que ainda não pode sair, com o motivo.
type Bloqueio struct {
	US     string `json:"us"`
	Motivo string `json:"motivo"`
}

// Proxima é a resposta de orq onda proxima. US nula quer dizer que nada é elegível agora, e
// Motivo diz por quê.
type Proxima struct {
	OndaID         int64      `json:"onda_id"`
	AutorizacaoAte string     `json:"autorizacao_ate"`
	Limite         string     `json:"limite"`
	Ordem          string     `json:"ordem"`
	US             *US        `json:"us"`
	Elegiveis      []string   `json:"elegiveis"`
	Bloqueadas     []Bloqueio `json:"bloqueadas"`
	Motivo         string     `json:"motivo"`
	// Encerramento é o próximo passo da onda aberta com todas as US no limite; nulo antes disso.
	Encerramento *Encerramento `json:"encerramento"`
}

// Encerramento diz se a onda pode ser encerrada. Pronta quer dizer toda US no limite (done),
// toda MR mesclada ou fechada e nenhuma pendência aberta; aí Comando traz o `orq onda
// encerrar`. Senão, Faltam lista o que impede, com a chave completa da US (`projeto/312`) e
// da pendência (`projeto/312#P2`): o id curto (`TG-312#P2`) resolve pelo projeto padrão do
// coordenador e erra a US numa onda de outro projeto ou com dois projetos de mesmo número. A onda `plano` não olha as MRs: o plano
// aprovado encerra a onda, e as US seguem para a onda de implementação. O orq só sugere: quem
// encerra é o coordenador.
type Encerramento struct {
	Pronta  bool     `json:"pronta"`
	Comando *string  `json:"comando"`
	Faltam  []string `json:"faltam"`
	Passo   string   `json:"passo"`
}

// EncerramentoDe aplica a regra de encerramento à onda. Nulo se a onda está encerrada, vazia
// ou com alguma US antes do limite. MR sem estado (o daemon ainda não consultou a forja, ou
// não roda) entra em Faltam como "falta conferir": não conta como mesclada.
func EncerramentoDe(o Onda) *Encerramento {
	if o.EncerradaEm != nil || len(o.US) == 0 {
		return nil
	}
	e := &Encerramento{Faltam: []string{}}
	for _, u := range o.US {
		if u.Status != "done" {
			return nil
		}
		if u.vetoTecnico {
			e.Faltam = append(e.Faltam, u.Chave+": impedimento técnico")
		}
		if o.AutorizacaoAte != "plano" {
			for _, m := range u.MRs {
				switch {
				case m.Estado == nil:
					e.Faltam = append(e.Faltam, fmt.Sprintf("%s: MR %s sem estado conhecido (falta conferir)", u.Chave, m.URL))
				case *m.Estado != "mesclada" && *m.Estado != "fechada":
					e.Faltam = append(e.Faltam, fmt.Sprintf("%s: MR %s %s (falta merge ou fechamento)", u.Chave, m.URL, *m.Estado))
				}
			}
		}
		for _, p := range u.Pendencias {
			if p.Aberta {
				e.Faltam = append(e.Faltam, fmt.Sprintf("%s#P%d: pendência aberta (resolva ou leve para outra onda ou para o Taiga, registrando no diário)", u.Chave, p.Numero))
			}
		}
	}
	if len(e.Faltam) > 0 {
		e.Passo = "falta concluir antes de encerrar a onda"
		return e
	}
	cmd := fmt.Sprintf("orq onda encerrar %d", o.ID)
	e.Pronta, e.Comando = true, &cmd
	e.Passo = "encerre a onda: " + cmd
	if o.AutorizacaoAte == "plano" {
		e.Passo += ", e crie a onda de implementação com as mesmas US"
	}
	return e
}

// ProximaUS escolhe a próxima US em wait que pode ser despachada. Uma US está liberada quando
// todas as dependências estão em done; em ordem estrita, nenhuma US sai enquanto houver outra
// ativa em qualquer posição da onda, e só a primeira US ainda não concluída é candidata. Done
// é o limite da autorização da onda (veja Limites), que vem junto na resposta para quem
// despacha saber até onde ir.
//
// Esta proteção atua apenas na seleção de leitura; não substitui uma reserva transacional
// contra corrida entre dois coordenadores.
func (s *Store) ProximaUS(ctx context.Context, id int64) (Proxima, error) {
	o, err := s.VerOnda(ctx, id)
	if err != nil {
		return Proxima{}, err
	}
	return proxima(o), nil
}

func proxima(o Onda) Proxima {
	p := Proxima{OndaID: o.ID, AutorizacaoAte: o.AutorizacaoAte, Limite: Limites[o.AutorizacaoAte], Ordem: o.Ordem, Elegiveis: []string{}, Bloqueadas: []Bloqueio{}}
	if o.EncerradaEm != nil {
		p.Motivo = "onda encerrada em " + *o.EncerradaEm
		return p
	}
	if o.Ordem == "estrita" {
		for _, u := range o.US {
			if u.Status != "done" && u.Status != "wait" {
				p.Motivo = fmt.Sprintf("ordem estrita: %s ainda em %s", u.ID, u.Status)
				return p
			}
		}
	}
	status := map[string]string{}
	for _, u := range o.US {
		status[u.Chave] = u.Status
	}
	pendentes := func(u US) []string {
		var faltam []string
		for _, d := range u.DependeDe {
			if st, ok := status[d]; !ok || st != "done" {
				if !ok {
					st = "fora da onda"
				}
				faltam = append(faltam, fmt.Sprintf("%s (%s)", d, st))
			}
		}
		return faltam
	}
	var andamento []string
	for _, u := range o.US {
		switch u.Status {
		case "done":
			continue
		case "wait":
		default:
			andamento = append(andamento, fmt.Sprintf("%s em %s", u.ID, u.Status))
			continue
		}
		if u.vetoTecnico {
			p.Bloqueadas = append(p.Bloqueadas, Bloqueio{US: u.ID, Motivo: "impedimento técnico"})
			if o.Ordem == "estrita" {
				p.Motivo = u.Chave + " com impedimento técnico"
				return p
			}
			continue
		}
		if faltam := pendentes(u); len(faltam) > 0 {
			b := Bloqueio{US: u.ID, Motivo: "depende de " + strings.Join(faltam, ", ")}
			p.Bloqueadas = append(p.Bloqueadas, b)
			if o.Ordem == "estrita" {
				p.Motivo = u.ID + " " + b.Motivo
				return p
			}
			continue
		}
		p.Elegiveis = append(p.Elegiveis, u.Chave)
		if p.US == nil {
			x := u
			p.US = &x
		}
		if o.Ordem == "estrita" {
			return p
		}
	}
	if p.US != nil {
		return p
	}
	switch {
	case len(andamento) == 0 && len(p.Bloqueadas) == 0:
		p.Motivo = "onda concluída até " + o.AutorizacaoAte
		p.Encerramento = EncerramentoDe(o)
	case len(p.Bloqueadas) == 0:
		p.Motivo = "nenhuma US em wait; em andamento: " + strings.Join(andamento, ", ")
	default:
		p.Motivo = "nenhuma US em wait está liberada"
	}
	return p
}

func (s *Store) carregarOndas(ctx context.Context, q querier, clause string, args ...any) ([]Onda, error) {
	os, _, err := s.carregarOndasComPanesCoord(ctx, q, clause, args...)
	return os, err
}

func (s *Store) carregarOndasComPanesCoord(ctx context.Context, q querier, clause string, args ...any) ([]Onda, map[int64]*string, error) {
	// O recorte de quem pede vale em toda leitura de ondas.
	filtro, extra := condicaoDono(ctx, "o.dono_id")
	daqui, a, err := condicaoMaquina(ctx, q, "o.maquina_id")
	if err != nil {
		return nil, nil, err
	}
	filtro, extra = filtro+daqui, append(extra, a...)
	maquinas, err := s.carregarMaquinas(ctx, q, "")
	if err != nil {
		return nil, nil, err
	}
	colsOnda := `o.runtime, o.canal_runtime, o.core_id, o.vinculo_instancia_id`
	if s.ultima < 37 {
		colsOnda = `'herdr', '', '', NULL::BIGINT`
	}
	colsPausa := `o.pausada_em, o.pausa_motivo, COALESCE(up.nome, o.pausada_por), COALESCE(o.ultima_atividade_em, o.criada_em)`
	joinPausa := ` LEFT JOIN usuario up ON up.id = o.pausada_por`
	if s.ultima < 39 {
		colsPausa = `NULL::TEXT, NULL::TEXT, NULL::TEXT, o.criada_em`
		joinPausa = ``
	}
	rows, err := q.QueryContext(ctx, `SELECT o.id, o.coordenador, o.titulo, o.nome, o.autorizacao_ate, o.ordem,
		COALESCE(o.modelo, c.modelo), CASE WHEN o.modelo IS NOT NULL THEN o.esforco ELSE c.esforco END,
		o.criada_em, o.encerrada_em, u.id, u.nome, o.maquina_id, `+colsOnda+`, `+colsPausa+`,
		CASE
			WHEN c.registrado_por IS NOT NULL AND o.dono_id IS NOT NULL AND c.registrado_por <> o.dono_id THEN NULL
			WHEN o.maquina_id IS NOT NULL THEN CASE
				WHEN cm.maquina_id IS NOT NULL THEN cm.pane_id
				WHEN c.maquina_id IS NULL THEN c.pane_id
			END
			WHEN c.maquina_id IS NULL THEN c.pane_id
		END
		FROM (SELECT * FROM onda `+clause+`) o
		LEFT JOIN coordenador c ON c.nome = o.coordenador
		LEFT JOIN coordenador_maquina cm ON cm.coordenador = c.nome AND cm.maquina_id = o.maquina_id
		LEFT JOIN usuario u ON u.id = o.dono_id`+joinPausa+` WHERE TRUE`+filtro+` ORDER BY o.id`, append(args, extra...)...)
	if err != nil {
		return nil, nil, err
	}
	os := []Onda{}
	panes := map[int64]*string{}
	for rows.Next() {
		var o Onda
		var nome, donoID, donoNome, paneCoord *string
		var maquina *int64
		if err := rows.Scan(&o.ID, &o.Coordenador, &o.Titulo, &nome, &o.AutorizacaoAte, &o.Ordem, &o.Modelo, &o.Esforco, &o.CriadaEm, &o.EncerradaEm, &donoID, &donoNome, &maquina, &o.Runtime, &o.CanalRuntime, &o.CoreID, &o.VinculoInstanciaID, &o.PausadaEm, &o.PausaMotivo, &o.PausadaPor, &o.UltimaAtividadeEm, &paneCoord); err != nil {
			rows.Close()
			return nil, nil, err
		}
		o.Nome = nomeEfetivo(nome, o.Titulo)
		panes[o.ID] = paneCoord
		if maquina != nil {
			for _, m := range maquinas {
				if m.ID == *maquina {
					o.Maquina = &m
					break
				}
			}
		}
		if donoID != nil {
			o.Dono = &Usuario{ID: *donoID, Nome: *donoNome}
		}
		os = append(os, o)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for i := range os {
		if os[i].VinculoInstanciaID != nil && *os[i].VinculoInstanciaID > 0 {
			v, errV := carregarVinculoInstancia(ctx, q, *os[i].VinculoInstanciaID)
			if errV != nil {
				return nil, nil, errV
			}
			os[i].VinculoInstancia = v
		}
		us, err := s.carregarUS(ctx, q, `WHERE onda_id = ?`, os[i].ID)
		if err != nil {
			return nil, nil, err
		}
		os[i].US = us
		ms, err := carregarMensagens(ctx, q, `WHERE m.onda_id = ? ORDER BY m.id DESC`, os[i].ID)
		if err != nil {
			return nil, nil, err
		}
		os[i].Mensagens = ms
	}
	if err := s.projetarInatividadeOndas(ctx, q, os); err != nil {
		return nil, nil, err
	}
	return os, panes, nil
}

func valorOu(s, padrao string) string {
	if s == "" {
		return padrao
	}
	return s
}

func contem(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}
