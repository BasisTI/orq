package web

import (
	"testing"

	"github.com/BasisTI/orq/internal/oidc"
)

// O navegador manda o Host em minúsculas e sem a porta padrão: a URL pública escrita de outro
// jeito não pode derrubar todos os pedidos com 421.
func TestURLPublicaNormalizada(t *testing.T) {
	cfg := oidc.Config{Emissor: emissorTeste, ClientID: "orq", Segredo: "s"}
	for entrada, quer := range map[string]string{
		"https://Orq.Exemplo.com":      "https://orq.exemplo.com",
		"https://orq.exemplo.com:443/": "https://orq.exemplo.com",
		"HTTPS://ORQ.exemplo.com:8443": "https://orq.exemplo.com:8443",
		"http://localhost:80":          "http://localhost",
		"http://[::1]:8377":            "http://[::1]:8377",
	} {
		a, err := NovaAutenticacao(cfg, entrada)
		if err != nil {
			t.Errorf("%s: %v", entrada, err)
			continue
		}
		s := &Servidor{Auth: a, Porta: 1}
		if a.URLPublica() != quer || !s.hostPermitido(a.host) {
			t.Errorf("%s: %s (host %q)", entrada, a.URLPublica(), a.host)
		}
		if entrada == "https://Orq.Exemplo.com" && !s.hostPermitido("orq.exemplo.com") {
			t.Errorf("%s: o Host do navegador é recusado", entrada)
		}
	}
}
