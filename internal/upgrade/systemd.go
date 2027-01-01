package upgrade

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// NomeUnidadeSystemd é o nome padrão do serviço systemd --user do orq daemon (D3 + D7 + A7).
const NomeUnidadeSystemd = "orq-daemon.service"

// CaminhoUnidadeSystemd devolve o caminho da unit de usuário ($XDG_CONFIG_HOME/systemd/user/orq-daemon.service).
func CaminhoUnidadeSystemd(env func(string) string) string {
	if env == nil {
		env = os.Getenv
	}
	if x := strings.TrimSpace(env("XDG_CONFIG_HOME")); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "systemd", "user", NomeUnidadeSystemd)
	}
	if h := strings.TrimSpace(env("HOME")); h != "" {
		return filepath.Join(h, ".config", "systemd", "user", NomeUnidadeSystemd)
	}
	return ""
}

// RenderizarUnidadeSystemd gera o conteúdo da unit systemd --user rodando `orq daemon`
// em primeiro plano (sem --detach), lendo o orq.env XDG e preservando daemon.lock (A7).
func RenderizarUnidadeSystemd(binOrq, envFile string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=orq daemon (Central de US)\n")
	b.WriteString("After=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	if strings.TrimSpace(envFile) != "" {
		fmt.Fprintf(&b, "EnvironmentFile=-%s\n", envFile)
	}
	fmt.Fprintf(&b, "ExecStart=%s daemon --espera-servidor 10m\n", binOrq)
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5s\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

// DiagnosticoSystemd resume a prontidão da sessão systemd --user (A7).
type DiagnosticoSystemd struct {
	SessaoUsuarioOK bool   `json:"sessao_usuario_ok"`
	UnidadeExiste   bool   `json:"unidade_existe"`
	UnidadeCaminho  string `json:"unidade_caminho,omitempty"`
	Causa           string `json:"causa,omitempty"`
	Correcao        string `json:"correcao,omitempty"`
}

// DiagnosticarSystemd verifica presença de XDG_RUNTIME_DIR/bus e da unit orq-daemon.service.
func DiagnosticarSystemd(env func(string) string) DiagnosticoSystemd {
	if env == nil {
		env = os.Getenv
	}
	d := DiagnosticoSystemd{
		UnidadeCaminho: CaminhoUnidadeSystemd(env),
	}
	if d.UnidadeCaminho != "" {
		if _, err := os.Stat(d.UnidadeCaminho); err == nil {
			d.UnidadeExiste = true
		}
	}
	rtDir := strings.TrimSpace(env("XDG_RUNTIME_DIR"))
	if rtDir == "" {
		d.Causa = "XDG_RUNTIME_DIR ausente: sessão systemd --user indisponível"
		d.Correcao = "garanta sessão de usuário com D-Bus e habilite linger com `loginctl enable-linger $USER`"
		return d
	}
	if _, err := os.Stat(filepath.Join(rtDir, "bus")); err != nil {
		d.Causa = "barramento D-Bus da sessão de usuário ausente em " + filepath.Join(rtDir, "bus")
		d.Correcao = "inicie a sessão systemd --user e habilite `loginctl enable-linger $USER`"
		return d
	}
	d.SessaoUsuarioOK = true
	if !d.UnidadeExiste {
		d.Causa = "unidade " + NomeUnidadeSystemd + " não instalada em " + d.UnidadeCaminho
		d.Correcao = "instale a unidade com `orq daemon instalar-servico`"
	}
	return d
}
