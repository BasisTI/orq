package central

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
)

// Máquinas (US #58). A máquina se identifica por uma chave que ela mesma guarda e vem no contexto
// (ComMaquina), junto do usuário autenticado: o daemon a registra no primeiro heartbeat, e a CLI,
// na primeira escrita que precisa dela. Fica online enquanto o último heartbeat tem menos de
// OfflineApos; o que veio de uma máquina offline sai vencido.

// Os tempos do heartbeat sem ORQ_HEARTBEAT e ORQ_OFFLINE_APOS.
const (
	HeartbeatPadrao = 15 * time.Second
	OfflinePadrao   = time.Minute
)

const limiteChaveMaquina = 64

// MaquinaLocal é como uma máquina se apresenta: a chave dela e o hostname.
type MaquinaLocal struct {
	Chave    string
	Hostname string
}

type chaveMaquina struct{}

// ComMaquina marca o contexto com a máquina que fala. Sem usuário no contexto ela não vale.
func ComMaquina(ctx context.Context, m MaquinaLocal) context.Context {
	return context.WithValue(ctx, chaveMaquina{}, m)
}

// maquinaDoContexto é a máquina que fala e o dono dela, se houver os dois.
func maquinaDoContexto(ctx context.Context) (MaquinaLocal, Usuario, bool) {
	m, ok := ctx.Value(chaveMaquina{}).(MaquinaLocal)
	u, temUsuario := UsuarioDoContexto(ctx)
	if !ok || !temUsuario || !chaveMaquinaValida(m.Chave) {
		return MaquinaLocal{}, Usuario{}, false
	}
	return m, u, true
}

func chaveMaquinaValida(c string) bool {
	return c != "" && len(c) <= limiteChaveMaquina && utf8.ValidString(c) && !temControle(c) && !strings.ContainsAny(c, " \r\n\t")
}

// semRegistro é o id de uma máquina que se apresentou e ainda não foi registrada: não casa com
// nenhuma linha.
const semRegistro = -1

// maquinaLida é o id da máquina do contexto: 0 sem máquina, semRegistro se ela ainda não existe.
func maquinaLida(ctx context.Context, q querier) (int64, error) {
	m, u, ok := maquinaDoContexto(ctx)
	if !ok {
		return 0, nil
	}
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM maquina WHERE usuario_id = ? AND chave = ?`, u.ID, m.Chave).Scan(&id)
	if semLinha(err) {
		return semRegistro, nil
	}
	return id, err
}

// maquinaID é o id da máquina do contexto, registrando-a se for a primeira vez; 0 sem máquina.
func (s *Store) maquinaID(ctx context.Context, tx *tx) (int64, error) {
	id, err := maquinaLida(ctx, tx)
	if err != nil || id != semRegistro {
		return id, err
	}
	m, u, _ := maquinaDoContexto(ctx)
	base := nomeDeMaquina(m.Hostname)
	nome := base
	for n := 2; ; n++ {
		var outra int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE usuario_id = ? AND nome = ?`, u.ID, nome).Scan(&outra)
		if semLinha(err) {
			break
		}
		if err != nil {
			return 0, err
		}
		sufixo := "-" + strconv.Itoa(n)
		nome = cortarBytes(base, limiteMaquina-len(sufixo)) + sufixo
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO maquina (usuario_id, chave, nome, hostname, criada_em) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		u.ID, m.Chave, nome, nomeDeMaquina(m.Hostname), s.agora()).Scan(&id); err != nil {
		return 0, err
	}
	return id, s.registrar(ctx, tx, evento{tipo: "maquina.registrar", detalhe: map[string]any{"id": id, "usuario": u.ID, "maquina": nome}})
}

// adotarSemMaquina roda no heartbeat, antes de gravá-lo: a primeira máquina de uma pessoa em
// que um daemon dá sinal leva as ondas e os coordenadores dela que são anteriores às máquinas.
// Registrar um coordenador ou criar uma onda não adota nada: quem rodava as ondas antigas é a
// máquina do daemon. O que o Herdr publicou sem máquina vai à primeira da instalação.
func adotarSemMaquina(ctx context.Context, tx *tx, usuario string, id int64) error {
	var minhas, todas int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE usuario_id = ?), COUNT(*) FROM maquina WHERE ultimo_heartbeat IS NOT NULL`, usuario).Scan(&minhas, &todas); err != nil {
		return err
	}
	if minhas != 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE onda SET maquina_id = ? WHERE dono_id = ? AND maquina_id IS NULL`, id, usuario); err != nil {
		return err
	}
	// Um registro feito nesta máquina antes do primeiro heartbeat vale mais que o antigo: o
	// coordenador antigo que tinha o mesmo pane é adotado sem ele.
	if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET pane_id = NULL WHERE registrado_por = ? AND maquina_id IS NULL
		AND pane_id IN (SELECT pane_id FROM coordenador_maquina WHERE maquina_id = ?)`, usuario, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO coordenador_maquina (coordenador, maquina_id, pane_id, workspace_id)
		SELECT nome, ?, pane_id, workspace_id FROM coordenador WHERE registrado_por = ? AND maquina_id IS NULL
		ON CONFLICT (coordenador, maquina_id) DO NOTHING`, id, usuario); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE coordenador SET maquina_id = ? WHERE registrado_por = ? AND maquina_id IS NULL`, id, usuario); err != nil {
		return err
	}
	if todas != 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE token_publicado SET maquina_id = ? WHERE maquina_id = 0`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE suspensao SET maquina_id = ? WHERE maquina_id = 0`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE cache SET chave = ? WHERE fonte = ? AND chave = ''`, chaveHerdr(id), FonteHerdr)
	return err
}

// nomeDeMaquina torna guardável o hostname que a máquina mandou.
func nomeDeMaquina(host string) string {
	host = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || output.UnsafeRune(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(host, " "))), " ")
	if host = strings.TrimSpace(cortarBytes(host, limiteMaquina)); host == "" {
		return "maquina"
	}
	return host
}

// cortarBytes corta s em n bytes sem partir runa.
func cortarBytes(s string, n int) string {
	for len(s) > n {
		_, t := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-t]
	}
	return s
}

// Motivos de uma máquina estar offline (ou degradada por versão de API incompatível).
const (
	MotivoOfflineTimeout          = "timeout"
	MotivoOfflineAPIDesatualizada = "api_desatualizada"
)

// Maquina é uma máquina registrada, com o estado derivado do último heartbeat e de eventual
// recusa por versão incompatível da API.
type Maquina struct {
	ID       int64   `json:"id"`
	Nome     string  `json:"nome"`
	Hostname string  `json:"hostname"`
	Dono     Usuario `json:"dono"`
	Online   bool    `json:"online"`
	// UltimoHeartbeat é nulo na máquina que nunca mandou um (ou teve o token revogado).
	UltimoHeartbeat *string `json:"ultimo_heartbeat"`
	CriadaEm        string  `json:"criada_em"`
	// Esta diz se é a máquina de quem pede.
	Esta bool `json:"esta"`
	// MotivoOffline explica por que a máquina está offline: "api_desatualizada" ou "timeout";
	// nulo quando online.
	MotivoOffline *string `json:"motivo_offline"`
	// APICliente e APIServidor são preenchidos quando MotivoOffline é "api_desatualizada".
	APICliente  *int `json:"api_cliente"`
	APIServidor *int `json:"api_servidor"`
	// Compatibilidade resume a versão da API observada por componente (daemon/CLI) frente à
	// janela aceita pelo servidor, preservando api_cliente/api_servidor nulos quando online.
	Compatibilidade *CompatibilidadeAPI `json:"compatibilidade_api,omitempty"`
}

// Pulso é a resposta a um heartbeat: a máquina e de quanto em quanto tempo mandar o próximo.
type Pulso struct {
	Maquina     Maquina `json:"maquina"`
	IntervaloMS int64   `json:"intervalo_ms"`
}

func (s *Store) intervaloHeartbeat() time.Duration {
	if s.Heartbeat > 0 {
		return s.Heartbeat
	}
	return HeartbeatPadrao
}

func (s *Store) offlineApos() time.Duration {
	if s.OfflineApos > 0 {
		return s.OfflineApos
	}
	return OfflinePadrao
}

// online diz se o último heartbeat ainda vale.
func (s *Store) online(ultimo *string) bool {
	if ultimo == nil {
		return false
	}
	t, err := time.Parse(time.RFC3339, *ultimo)
	return err == nil && s.Now().Sub(t) < s.offlineApos()
}

// usEmMaquinaOffline diz se a onda da US executa numa máquina que está fora do ar.
func (s *Store) usEmMaquinaOffline(ctx context.Context, q querier, projeto string, ref int) (bool, error) {
	var maqID int64
	var ultimo, erroEm *string
	err := q.QueryRowContext(ctx, `SELECT m.id, m.ultimo_heartbeat, m.erro_api_em FROM us JOIN onda o ON o.id = us.onda_id JOIN maquina m ON m.id = o.maquina_id
		WHERE us.projeto = ? AND us.ref = ?`, projeto, ref).Scan(&maqID, &ultimo, &erroEm)
	if semLinha(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if erroEm != nil && (ultimo == nil || *erroEm >= *ultimo) {
		return true, nil
	}
	if s.ultima >= 28 {
		var diagSit, diagEm string
		var diagSrv int
		err = q.QueryRowContext(ctx, `SELECT situacao, versao_servidor, observado_em FROM maquina_api_diagnostico WHERE maquina_id = ? AND componente = ?`, maqID, ComponenteDaemon).
			Scan(&diagSit, &diagSrv, &diagEm)
		if err == nil && (diagSit == DiagnosticoClienteAntigo || diagSit == DiagnosticoServidorAntigo) {
			vigente := s.PoliticaAPI == nil || s.PoliticaAPI.Atual <= 0 || diagSrv == s.PoliticaAPI.Atual
			if vigente && (ultimo == nil || diagEm >= *ultimo) {
				return true, nil
			}
		} else if err != nil && !semLinha(err) {
			return false, err
		}
	}
	return !s.online(ultimo), nil
}

// TemposDoAmbiente lê ORQ_HEARTBEAT e ORQ_OFFLINE_APOS (durações do Go, ex. 15s, 2m).
func TemposDoAmbiente(env func(string) string) (heartbeat, offline time.Duration, err error) {
	ler := func(nome string, padrao time.Duration) (time.Duration, error) {
		v := strings.TrimSpace(env(nome))
		if v == "" {
			return padrao, nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return 0, uso(nome+" precisa ser uma duração de pelo menos 1s", "use, por exemplo, "+nome+"="+padrao.String())
		}
		return d, nil
	}
	if heartbeat, err = ler("ORQ_HEARTBEAT", HeartbeatPadrao); err != nil {
		return 0, 0, err
	}
	if offline, err = ler("ORQ_OFFLINE_APOS", OfflinePadrao); err != nil {
		return 0, 0, err
	}
	if offline <= heartbeat {
		return 0, 0, uso(fmt.Sprintf("ORQ_OFFLINE_APOS (%s) precisa ser maior que ORQ_HEARTBEAT (%s)", offline, heartbeat), "toda máquina apareceria offline entre dois heartbeats")
	}
	return heartbeat, offline, nil
}

// conferirToken recusa quem se identificou com um token de máquina que já foi revogado: a
// revogação vale também para o pedido que já tinha passado pela autenticação.
func conferirToken(ctx context.Context, q querier) error {
	u, ok := UsuarioDoContexto(ctx)
	if !ok || u.TokenID == 0 {
		return nil
	}
	var revogado *string
	if err := q.QueryRowContext(ctx, `SELECT revogado_em FROM token_maquina WHERE id = ?`, u.TokenID).Scan(&revogado); err != nil {
		return err
	}
	if revogado != nil {
		return naoAutenticado("token de máquina revogado")
	}
	return nil
}

// PulsarMaquina é o heartbeat da máquina que fala, registrada na primeira vez. O heartbeat não é
// estado da Central e não gera evento.
func (s *Store) PulsarMaquina(ctx context.Context) (Pulso, error) {
	m, u, ok := maquinaDoContexto(ctx)
	if !ok {
		return Pulso{}, uso("o pedido não diz de que máquina vem", "rode o orq daemon com um diretório de estado (ORQ_STATE_DIR) que ele possa escrever")
	}
	var out Maquina
	err := s.escrever(ctx, func(tx *tx) error {
		if err := conferirToken(ctx, tx); err != nil {
			return err
		}
		id, err := s.maquinaID(ctx, tx)
		if err != nil {
			return err
		}
		if err := adotarSemMaquina(ctx, tx, u.ID, id); err != nil {
			return err
		}
		agora := s.agora()
		if s.ultima >= 28 {
			var pulsoVersao any
			var pulsoEm any
			if v, ok := VersaoAPIDoContexto(ctx); ok {
				pulsoVersao = v
				pulsoEm = agora
			}
			if _, err := tx.ExecContext(ctx, `UPDATE maquina SET ultimo_heartbeat = ?, token_id = ?, hostname = ?, erro_api_versao = NULL, erro_api_servidor = NULL, erro_api_em = NULL,
				api_pulso_versao = COALESCE(?, api_pulso_versao), api_pulso_em = COALESCE(?, api_pulso_em) WHERE id = ?`,
				agora, nuloInt(u.TokenID), nomeDeMaquina(m.Hostname), pulsoVersao, pulsoEm, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM maquina_api_diagnostico WHERE maquina_id = ? AND componente = ?`, id, ComponenteDaemon); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE maquina SET ultimo_heartbeat = ?, token_id = ?, hostname = ?, erro_api_versao = NULL, erro_api_servidor = NULL, erro_api_em = NULL WHERE id = ?`,
				agora, nuloInt(u.TokenID), nomeDeMaquina(m.Hostname), id); err != nil {
				return err
			}
		}
		out, err = s.verMaquina(ctx, tx, id)
		return err
	})
	if err != nil {
		return Pulso{}, err
	}
	return Pulso{Maquina: out, IntervaloMS: s.intervaloHeartbeat().Milliseconds()}, nil
}

// RegistrarAPIDesatualizada anota que a máquina autenticada no contexto tentou falar com uma
// versão antiga da API. Só atualiza máquina já registrada (sem criar registro nem gravar evento
// no diário) e é limpo no próximo heartbeat válido.
func (s *Store) RegistrarAPIDesatualizada(ctx context.Context, versaoCliente, versaoServidor int) error {
	m, _, ok := maquinaDoContexto(ctx)
	if !ok {
		return nil
	}
	return s.escrever(ctx, func(tx *tx) error {
		if err := conferirToken(ctx, tx); err != nil {
			return err
		}
		id, err := maquinaLida(ctx, tx)
		if err != nil || id <= 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE maquina SET hostname = ?, erro_api_versao = ?, erro_api_servidor = ?, erro_api_em = ? WHERE id = ?`,
			nomeDeMaquina(m.Hostname), versaoCliente, versaoServidor, s.agora(), id)
		return err
	})
}

// carregarMaquinas lê as máquinas do WHERE em clause, por dono e nome.
func (s *Store) carregarMaquinas(ctx context.Context, q querier, clause string, args ...any) ([]Maquina, error) {
	esta, err := maquinaLida(ctx, q)
	if err != nil {
		return nil, err
	}
	comCompat := s.ultima >= 28
	sel := `SELECT m.id, m.nome, m.hostname, u.id, u.nome, m.ultimo_heartbeat, m.criada_em,
		m.erro_api_versao, m.erro_api_servidor, m.erro_api_em`
	if comCompat {
		sel += `, m.api_pulso_versao, m.api_pulso_em`
	}
	rows, err := q.QueryContext(ctx, sel+`
		FROM maquina m JOIN usuario u ON u.id = m.usuario_id `+clause+` ORDER BY u.nome, u.id, m.nome`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type itemBruto struct {
		m            Maquina
		erroCliente  *int
		erroServidor *int
		erroEm       *string
		pulsoVersao  *int
		pulsoEm      *string
	}
	var brutos []itemBruto
	var ids []int64
	for rows.Next() {
		var b itemBruto
		var scanErr error
		if comCompat {
			scanErr = rows.Scan(&b.m.ID, &b.m.Nome, &b.m.Hostname, &b.m.Dono.ID, &b.m.Dono.Nome, &b.m.UltimoHeartbeat, &b.m.CriadaEm,
				&b.erroCliente, &b.erroServidor, &b.erroEm, &b.pulsoVersao, &b.pulsoEm)
		} else {
			scanErr = rows.Scan(&b.m.ID, &b.m.Nome, &b.m.Hostname, &b.m.Dono.ID, &b.m.Dono.Nome, &b.m.UltimoHeartbeat, &b.m.CriadaEm,
				&b.erroCliente, &b.erroServidor, &b.erroEm)
		}
		if scanErr != nil {
			return nil, scanErr
		}
		brutos = append(brutos, b)
		ids = append(ids, b.m.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var diagsPorMaq map[int64]map[string]linhaDiagnosticoAPI
	if comCompat {
		diagsPorMaq, err = s.carregarDiagnosticosAPI(ctx, q, ids)
		if err != nil {
			return nil, err
		}
	}
	ms := make([]Maquina, 0, len(brutos))
	for _, b := range brutos {
		m := b.m
		m.Esta = m.ID == esta
		diags := diagsPorMaq[m.ID]
		var daemonIncompat *linhaDiagnosticoAPI
		if d, ok := diags[ComponenteDaemon]; ok && (d.situacao == DiagnosticoClienteAntigo || d.situacao == DiagnosticoServidorAntigo) {
			vigente := s.PoliticaAPI == nil || s.PoliticaAPI.Atual <= 0 || d.versaoServidor == s.PoliticaAPI.Atual
			if vigente && (m.UltimoHeartbeat == nil || d.observadoEm >= *m.UltimoHeartbeat) {
				copia := d
				daemonIncompat = &copia
			}
		}
		apiDesatLegado := b.erroEm != nil && b.erroCliente != nil && b.erroServidor != nil &&
			(m.UltimoHeartbeat == nil || *b.erroEm >= *m.UltimoHeartbeat)
		switch {
		case daemonIncompat != nil:
			vc, vs := daemonIncompat.versaoCliente, daemonIncompat.versaoServidor
			m.Online = false
			m.MotivoOffline = ptr(MotivoOfflineAPIDesatualizada)
			m.APICliente = &vc
			m.APIServidor = &vs
		case apiDesatLegado:
			m.Online = false
			m.MotivoOffline = ptr(MotivoOfflineAPIDesatualizada)
			m.APICliente = b.erroCliente
			m.APIServidor = b.erroServidor
		case !s.online(m.UltimoHeartbeat):
			m.Online = false
			m.MotivoOffline = ptr(MotivoOfflineTimeout)
		default:
			m.Online = true
		}
		m.Compatibilidade = montarCompatibilidadeAPI(s.PoliticaAPI, b.pulsoVersao, b.pulsoEm, b.erroCliente, b.erroServidor, apiDesatLegado, diags, daemonIncompat)
		ms = append(ms, m)
	}
	return ms, nil
}

func (s *Store) verMaquina(ctx context.Context, q querier, id int64) (Maquina, error) {
	ms, err := s.carregarMaquinas(ctx, q, `WHERE m.id = ?`, id)
	if err != nil {
		return Maquina{}, err
	}
	if len(ms) == 0 {
		return Maquina{}, maquinaNaoExiste()
	}
	return ms[0], nil
}

// maquinasVisiveis são as de quem pede; o Gerente vê as de todos.
func (s *Store) maquinasVisiveis(ctx context.Context, q querier) ([]Maquina, error) {
	filtro, args := condicaoDono(ctx, "m.usuario_id")
	return s.carregarMaquinas(ctx, q, `WHERE TRUE`+filtro, args...)
}

// ListarMaquinas devolve as máquinas que quem pede vê, por dono e nome.
func (s *Store) ListarMaquinas(ctx context.Context) ([]Maquina, error) {
	var ms []Maquina
	err := s.ler(ctx, func(tx *tx) error {
		var err error
		ms, err = s.maquinasVisiveis(ctx, tx)
		return err
	})
	return ms, err
}

func maquinaNaoExiste() error {
	return naoEncontrado("essa máquina não existe", "veja as máquinas com orq maquina listar")
}

// nomeMaquinaValido diz se o nome serve para uma máquina.
func nomeMaquinaValido(nome string) bool {
	return nome != "" && len(nome) <= limiteMaquina && utf8.ValidString(nome) && !temControle(nome) && !strings.ContainsAny(nome, "\r\n\t")
}

// RenomearMaquina troca o nome de uma máquina de quem pede; id 0 é a máquina que fala. Duas
// máquinas da mesma pessoa não têm o mesmo nome.
func (s *Store) RenomearMaquina(ctx context.Context, id int64, nome string) (Maquina, error) {
	nome = strings.TrimSpace(nome)
	if !nomeMaquinaValido(nome) {
		return Maquina{}, uso(fmt.Sprintf("o nome da máquina precisa de 1 a %d bytes, numa linha só", limiteMaquina), "")
	}
	var out Maquina
	err := s.escrever(ctx, func(tx *tx) error {
		alvo := id
		if alvo == 0 {
			var err error
			if alvo, err = maquinaLida(ctx, tx); err != nil {
				return err
			}
			if alvo <= 0 {
				return naoEncontrado("esta máquina ainda não está registrada", "suba o orq daemon nela, ou renomeie outra pelo --id de orq maquina listar")
			}
		}
		var dono, antes string
		err := tx.QueryRowContext(ctx, `SELECT usuario_id, nome FROM maquina WHERE id = ?`, alvo).Scan(&dono, &antes)
		if semLinha(err) {
			return maquinaNaoExiste()
		}
		if err != nil {
			return err
		}
		if !ehDono(ctx, dono) {
			if u, ok := UsuarioDoContexto(ctx); ok && u.Gerente {
				return somenteComunicacao("a máquina " + antes)
			}
			return maquinaNaoExiste()
		}
		if antes != nome {
			var outra int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM maquina WHERE usuario_id = ? AND nome = ?`, dono, nome).Scan(&outra)
			if err == nil {
				return conflito("maquina_nome_em_uso", fmt.Sprintf("você já tem uma máquina chamada %q", nome), "escolha outro nome (veja orq maquina listar)")
			}
			if !semLinha(err) {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE maquina SET nome = ? WHERE id = ?`, nome, alvo); err != nil {
				return err
			}
			if err := s.registrar(ctx, tx, evento{tipo: "maquina.renomear", detalhe: map[string]any{"id": alvo, "usuario": dono, "de": antes, "para": nome}}); err != nil {
				return err
			}
		}
		out, err = s.verMaquina(ctx, tx, alvo)
		return err
	})
	return out, err
}

// derrubarMaquinas deixa offline as máquinas cujo último heartbeat veio com o token revogado.
func (s *Store) derrubarMaquinas(ctx context.Context, tx *tx, token int64) error {
	if s.ultima >= 28 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM maquina_api_diagnostico WHERE maquina_id IN (SELECT id FROM maquina WHERE token_id = ?)`, token); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE maquina SET ultimo_heartbeat = NULL, token_id = NULL, erro_api_versao = NULL, erro_api_servidor = NULL, erro_api_em = NULL, api_pulso_versao = NULL, api_pulso_em = NULL WHERE token_id = ?`, token)
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE maquina SET ultimo_heartbeat = NULL, token_id = NULL, erro_api_versao = NULL, erro_api_servidor = NULL, erro_api_em = NULL WHERE token_id = ?`, token)
	return err
}

// chaveHerdr é a chave do cache do Herdr da máquina; "" é a sessão sem máquina.
func chaveHerdr(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}
