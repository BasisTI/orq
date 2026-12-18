package central

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BasisTI/orq/internal/output"
)

// PrefixoTokenMaquina começa todo token de máquina: distingue-o de um token do Keycloak e ajuda
// um varredor de segredos a reconhecê-lo.
const PrefixoTokenMaquina = "orqm_"

const (
	limiteNomeUsuario = 100
	limiteMaquina     = 60
	limiteIDToken     = 16 << 10
	// intervaloUltimoUso evita uma escrita por chamada: o daemon fala várias vezes por tick.
	intervaloUltimoUso = time.Minute
)

// Usuario é quem usa a Central: o identificador estável do Keycloak e o nome legível.
type Usuario struct {
	ID   string `json:"id"`
	Nome string `json:"nome"`
	// Gerente é o papel lido do token desta requisição (US #57): vale no contexto e nunca é
	// guardado nem cruza a API.
	Gerente bool `json:"-"`
	// TokenID é o token de máquina com que o pedido se identificou (0 com o login): vale no
	// contexto e nunca cruza a API.
	TokenID int64 `json:"-"`
}

type chaveUsuario struct{}

// ComUsuario marca o contexto com o usuário autenticado: as escritas que registram quem agiu o
// usam no lugar do que o cliente disser.
func ComUsuario(ctx context.Context, u Usuario) context.Context {
	return context.WithValue(ctx, chaveUsuario{}, u)
}

// UsuarioDoContexto é o usuário autenticado do contexto, se houver.
func UsuarioDoContexto(ctx context.Context) (Usuario, bool) {
	u, ok := ctx.Value(chaveUsuario{}).(Usuario)
	return u, ok && u.ID != ""
}

func naoAutenticado(cause string) error {
	return &output.Error{Code: "nao_autenticado", Cause: cause,
		Recovery: "rode orq login nesta máquina ou, sem interação, gere um token de máquina novo na web (Tokens de máquina) e ponha em ORQ_TOKEN_MAQUINA", Exit: output.ExitConflict}
}

// segredoNovo são 32 bytes aleatórios em base64 de URL.
func segredoNovo() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hashSegredo(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func idUsuarioValido(id string) error {
	if id == "" || id == PorChat || len(id) > limiteAutor || !utf8.ValidString(id) || temControle(id) || strings.ContainsAny(id, "\n\t") {
		return uso("identificador de usuário inválido", "")
	}
	return nil
}

// nomeSaneado torna guardável o nome que veio do provedor: um nome estranho não pode impedir o
// login.
func nomeSaneado(nome, id string) string {
	nome = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == utf8.RuneError || output.UnsafeRune(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(nome, " "))
	nome = strings.Join(strings.Fields(nome), " ")
	for len(nome) > limiteNomeUsuario {
		_, n := utf8.DecodeLastRuneInString(nome)
		nome = nome[:len(nome)-n]
	}
	if nome = strings.TrimSpace(nome); nome == "" {
		return id
	}
	return nome
}

// EntrarUsuario cria ou atualiza o usuário num login (web ou orq login) e marca o último login.
func (s *Store) EntrarUsuario(ctx context.Context, id, nome string) (Usuario, error) {
	if err := idUsuarioValido(id); err != nil {
		return Usuario{}, err
	}
	u := Usuario{ID: id, Nome: nomeSaneado(nome, id)}
	err := s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `INSERT INTO usuario (id, nome, criado_em, ultimo_login) VALUES (?, ?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET nome = excluded.nome, ultimo_login = excluded.ultimo_login`, u.ID, u.Nome, agora, agora); err != nil {
			return err
		}
		if err := adotarOndasSemDono(ctx, tx, u.ID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{tipo: "usuario.entrar", detalhe: map[string]any{"usuario": u.ID, "nome": u.Nome}})
	})
	return u, err
}

// adotarOndasSemDono dá ao primeiro usuário de uma instalação as ondas que já existiam sem dono
// (a migration 0016 não tinha a quem dá-las).
func adotarOndasSemDono(ctx context.Context, tx *tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE onda SET dono_id = ? WHERE dono_id IS NULL AND (SELECT COUNT(*) FROM usuario) = 1`, id)
	return err
}

// ConsultarUsuario lê o usuário sem criar nem atualizar o cadastro.
func (s *Store) ConsultarUsuario(ctx context.Context, id string) (Usuario, bool, error) {
	if err := idUsuarioValido(id); err != nil {
		return Usuario{}, false, err
	}
	var nome string
	var existe bool
	err := s.ler(ctx, func(tx *tx) error {
		err := tx.QueryRowContext(ctx, `SELECT nome FROM usuario WHERE id = ?`, id).Scan(&nome)
		if semLinha(err) {
			return nil
		}
		if err != nil {
			return err
		}
		existe = true
		return nil
	})
	if err != nil || !existe {
		return Usuario{}, false, err
	}
	return Usuario{ID: id, Nome: nome}, true, nil
}

// GarantirUsuario cria o usuário visto pela primeira vez num token, ou troca o nome dele; sem
// mudança não escreve.
func (s *Store) GarantirUsuario(ctx context.Context, id, nome string) (Usuario, error) {
	if err := idUsuarioValido(id); err != nil {
		return Usuario{}, err
	}
	u := Usuario{ID: id, Nome: nomeSaneado(nome, id)}
	var atual string
	err := s.ler(ctx, func(tx *tx) error {
		err := tx.QueryRowContext(ctx, `SELECT nome FROM usuario WHERE id = ?`, id).Scan(&atual)
		if semLinha(err) {
			return nil
		}
		return err
	})
	if err != nil || atual == u.Nome {
		return u, err
	}
	err = s.escrever(ctx, func(tx *tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO usuario (id, nome, criado_em) VALUES (?, ?, ?)
			ON CONFLICT (id) DO UPDATE SET nome = excluded.nome WHERE usuario.nome <> excluded.nome`, u.ID, u.Nome, s.agora())
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if err := adotarOndasSemDono(ctx, tx, u.ID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{tipo: "usuario.registrar", detalhe: map[string]any{"usuario": u.ID, "nome": u.Nome}})
	})
	return u, err
}

// Sessao é uma sessão da web válida.
type Sessao struct {
	Usuario Usuario
	IDToken string
}

// CriarSessao abre uma sessão da web e devolve o segredo do cookie, que o banco não guarda.
// Aproveita a escrita para apagar as sessões vencidas.
func (s *Store) CriarSessao(ctx context.Context, usuarioID, idToken string, validade time.Duration) (string, error) {
	if len(idToken) > limiteIDToken {
		idToken = ""
	}
	seg, err := segredoNovo()
	if err != nil {
		return "", err
	}
	err = s.escrever(ctx, func(tx *tx) error {
		agora := s.agora()
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessao_web WHERE expira_em <= ?`, agora); err != nil {
			return err
		}
		expira := s.Now().Add(validade).UTC().Format(time.RFC3339)
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessao_web (hash, usuario_id, criada_em, expira_em, id_token) VALUES (?, ?, ?, ?, ?)`,
			hashSegredo(seg), usuarioID, agora, expira, nulo(idToken)); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{tipo: "sessao.abrir", detalhe: map[string]any{"usuario": usuarioID}})
	})
	if err != nil {
		return "", err
	}
	return seg, nil
}

// SessaoPorSegredo devolve a sessão do cookie, se ainda vale.
func (s *Store) SessaoPorSegredo(ctx context.Context, segredo string) (Sessao, error) {
	var se Sessao
	err := s.ler(ctx, func(tx *tx) error {
		var idToken *string
		err := tx.QueryRowContext(ctx, `SELECT u.id, u.nome, s.id_token FROM sessao_web s JOIN usuario u ON u.id = s.usuario_id
			WHERE s.hash = ? AND s.expira_em > ?`, hashSegredo(segredo), s.agora()).Scan(&se.Usuario.ID, &se.Usuario.Nome, &idToken)
		if semLinha(err) {
			return naoAutenticado("a sessão não existe ou venceu")
		}
		if idToken != nil {
			se.IDToken = *idToken
		}
		return err
	})
	if err != nil {
		return Sessao{}, err
	}
	return se, nil
}

// EncerrarSessao apaga a sessão e devolve o ID token dela, para o logout no provedor. Sessão que
// não existe não é erro.
func (s *Store) EncerrarSessao(ctx context.Context, segredo string) (string, error) {
	var idToken string
	err := s.escrever(ctx, func(tx *tx) error {
		var usuario string
		var t *string
		err := tx.QueryRowContext(ctx, `DELETE FROM sessao_web WHERE hash = ? RETURNING usuario_id, id_token`, hashSegredo(segredo)).Scan(&usuario, &t)
		if semLinha(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if t != nil {
			idToken = *t
		}
		return s.registrar(ctx, tx, evento{tipo: "sessao.encerrar", detalhe: map[string]any{"usuario": usuario}})
	})
	return idToken, err
}

// TokenMaquina é um token de máquina, sem o segredo.
type TokenMaquina struct {
	ID         int64   `json:"id"`
	Maquina    string  `json:"maquina"`
	CriadoEm   string  `json:"criado_em"`
	UltimoUso  *string `json:"ultimo_uso"`
	RevogadoEm *string `json:"revogado_em"`
}

// TokenGerado traz o segredo, que só existe aqui.
type TokenGerado struct {
	TokenMaquina
	Token string
}

// GerarTokenMaquina cria um token do usuário para a máquina com esse nome. O banco guarda só o
// SHA-256 dele, e o diário não o traz.
func (s *Store) GerarTokenMaquina(ctx context.Context, usuarioID, maquina string) (TokenGerado, error) {
	maquina = strings.TrimSpace(maquina)
	if maquina == "" || len(maquina) > limiteMaquina || !utf8.ValidString(maquina) || temControle(maquina) || strings.ContainsAny(maquina, "\r\n\t") {
		return TokenGerado{}, uso(fmt.Sprintf("o nome da máquina precisa de 1 a %d bytes, numa linha só", limiteMaquina), "")
	}
	seg, err := segredoNovo()
	if err != nil {
		return TokenGerado{}, err
	}
	g := TokenGerado{Token: PrefixoTokenMaquina + seg}
	g.Maquina = maquina
	err = s.escrever(ctx, func(tx *tx) error {
		g.CriadoEm = s.agora()
		if err := tx.QueryRowContext(ctx, `INSERT INTO token_maquina (usuario_id, maquina, hash, criado_em) VALUES (?, ?, ?, ?) RETURNING id`,
			usuarioID, maquina, hashSegredo(g.Token), g.CriadoEm).Scan(&g.ID); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{tipo: "token_maquina.gerar", detalhe: map[string]any{"id": g.ID, "usuario": usuarioID, "maquina": maquina}})
	})
	if err != nil {
		return TokenGerado{}, err
	}
	return g, nil
}

// RevogarTokenMaquina revoga, para sempre, um token do próprio usuário. Revogar de novo não muda
// nada.
func (s *Store) RevogarTokenMaquina(ctx context.Context, usuarioID string, id int64) error {
	return s.escrever(ctx, func(tx *tx) error {
		var maquina string
		var revogado *string
		err := tx.QueryRowContext(ctx, `SELECT maquina, revogado_em FROM token_maquina WHERE id = ? AND usuario_id = ?`, id, usuarioID).Scan(&maquina, &revogado)
		if semLinha(err) {
			return naoEncontrado("esse token de máquina não existe", "")
		}
		if err != nil || revogado != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE token_maquina SET revogado_em = ? WHERE id = ?`, s.agora(), id); err != nil {
			return err
		}
		if err := s.derrubarMaquinas(ctx, tx, id); err != nil {
			return err
		}
		return s.registrar(ctx, tx, evento{tipo: "token_maquina.revogar", detalhe: map[string]any{"id": id, "usuario": usuarioID, "maquina": maquina}})
	})
}

// ListarTokensMaquina lista os tokens do usuário, do mais novo ao mais antigo.
func (s *Store) ListarTokensMaquina(ctx context.Context, usuarioID string) ([]TokenMaquina, error) {
	ts := []TokenMaquina{}
	err := s.ler(ctx, func(tx *tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, maquina, criado_em, ultimo_uso, revogado_em FROM token_maquina WHERE usuario_id = ? ORDER BY id DESC`, usuarioID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t TokenMaquina
			if err := rows.Scan(&t.ID, &t.Maquina, &t.CriadoEm, &t.UltimoUso, &t.RevogadoEm); err != nil {
				return err
			}
			ts = append(ts, t)
		}
		return rows.Err()
	})
	return ts, err
}

// ConsultarTokenMaquina valida o token de máquina sem atualizar ultimo_uso (somente leitura,
// usado para diagnóstico em recusas sem efeitos colaterais).
func (s *Store) ConsultarTokenMaquina(ctx context.Context, token string) (Usuario, error) {
	u, _, err := s.lerTokenMaquina(ctx, token)
	return u, err
}

func (s *Store) lerTokenMaquina(ctx context.Context, token string) (Usuario, *string, error) {
	var u Usuario
	var id int64
	var ultimo *string
	h := hashSegredo(token)
	err := s.ler(ctx, func(tx *tx) error {
		var revogado *string
		err := tx.QueryRowContext(ctx, `SELECT t.id, u.id, u.nome, t.ultimo_uso, t.revogado_em FROM token_maquina t JOIN usuario u ON u.id = t.usuario_id WHERE t.hash = ?`, h).
			Scan(&id, &u.ID, &u.Nome, &ultimo, &revogado)
		if semLinha(err) {
			return naoAutenticado("token de máquina desconhecido")
		}
		if err != nil {
			return err
		}
		if revogado != nil {
			return naoAutenticado("token de máquina revogado")
		}
		return nil
	})
	if err != nil {
		return Usuario{}, nil, err
	}
	u.TokenID = id
	return u, ultimo, nil
}

// AutenticarTokenMaquina devolve o dono do token, se ele não foi revogado, e marca o último uso
// (no máximo uma vez por minuto, fora do diário).
func (s *Store) AutenticarTokenMaquina(ctx context.Context, token string) (Usuario, error) {
	u, ultimo, err := s.lerTokenMaquina(ctx, token)
	if err != nil {
		return Usuario{}, err
	}
	limite := s.Now().Add(-intervaloUltimoUso).UTC().Format(time.RFC3339)
	if ultimo == nil || *ultimo < limite {
		// Um banco que não aceita escrita não pode derrubar a autenticação de quem só lê.
		_ = s.escrever(ctx, func(tx *tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE token_maquina SET ultimo_uso = ? WHERE id = ? AND revogado_em IS NULL`, s.agora(), u.TokenID)
			return err
		})
	}
	return u, nil
}
