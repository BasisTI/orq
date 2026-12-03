package central

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Descrever diz a que banco a URL aponta, sem a senha: é o que o doctor e o log podem mostrar.
func Descrever(u string) string {
	if strings.TrimSpace(u) == "" {
		return "não definida"
	}
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		return "URL inválida"
	}
	d := fmt.Sprintf("postgres://%s@%s:%d/%s", cfg.User, cfg.Host, cfg.Port, cfg.Database)
	if e := cfg.RuntimeParams["search_path"]; e != "" {
		d += " (esquema " + e + ")"
	}
	return d
}

// TemSenha diz se a própria URL carrega uma senha (a do ~/.pgpass e a de PGPASSWORD não contam).
// Na dúvida (texto que não é uma URL postgres://), diz que sim se houver "password".
func TemSenha(u string) bool {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "postgres" && p.Scheme != "postgresql") {
		return strings.Contains(u, "password")
	}
	if _, tem := p.User.Password(); tem {
		return true
	}
	q := p.Query()
	return q.Has("password") || q.Has("sslpassword")
}
