package api

import (
	"context"
	"encoding/json"

	"github.com/BasisTI/orq/internal/central"
)

// Rotas do login das máquinas. Respondem sem credencial: são as que a obtêm.
const (
	RotaDispositivo      = "/api/v1/auth/device"
	RotaTokenDispositivo = "/api/v1/auth/token"
	RotaRenovar          = "/api/v1/auth/renovar"
)

// Dispositivo é um device flow iniciado. DeviceCode é segredo e só serve para perguntar pela
// aprovação; UserCode e as URLs são o que a pessoa vê.
type Dispositivo struct {
	DeviceCode  string `json:"device_code"`
	UserCode    string `json:"user_code"`
	URL         string `json:"verification_uri"`
	URLCompleta string `json:"verification_uri_complete"`
	ValidadeS   int    `json:"expires_in"`
	IntervaloS  int    `json:"interval"`
}

// Tokens são os do Keycloak para uma máquina.
type Tokens struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	ValidadeS    int             `json:"expires_in"`
	Usuario      central.Usuario `json:"usuario"`
}

// Estados de um device flow.
const (
	LoginPendente = "pendente"
	LoginDevagar  = "devagar"
	LoginAprovado = "aprovado"
)

// EstadoLogin é a resposta a uma pergunta pela aprovação.
type EstadoLogin struct {
	Estado string  `json:"estado"`
	Tokens *Tokens `json:"tokens,omitempty"`
}

// PedidoToken e PedidoRenovar são os corpos dos pedidos.
type PedidoToken struct {
	DeviceCode string `json:"device_code"`
}

// PedidoRenovar é o corpo do refresh.
type PedidoRenovar struct {
	RefreshToken string `json:"refresh_token"`
}

// Credencial fornece o Bearer das chamadas. Token devolve "" quando não há credencial (o servidor
// responde o 401 que explica o que fazer). recusado é o token que o servidor acabou de recusar:
// a credencial que sabe se renovar devolve outro.
type Credencial interface {
	Token(ctx context.Context, recusado string) (string, error)
}

// CredencialFixa é um token que não se renova (o de máquina).
type CredencialFixa string

// Token implementa Credencial.
func (c CredencialFixa) Token(context.Context, string) (string, error) { return string(c), nil }

func (c *Cliente) login(ctx context.Context, rota string, corpo, destino any) error {
	dados, err := c.enviarCom(ctx, rota, corpo, false, c.prazo, "")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(dados, destino); err != nil {
		return c.indisponivel(errRespostaIlegivel, false)
	}
	return nil
}

// IniciarDispositivo começa o orq login.
func (c *Cliente) IniciarDispositivo(ctx context.Context) (Dispositivo, error) {
	var d Dispositivo
	err := c.login(ctx, RotaDispositivo, struct{}{}, &d)
	return d, err
}

// TokenDispositivo pergunta uma vez se a pessoa aprovou.
func (c *Cliente) TokenDispositivo(ctx context.Context, deviceCode string) (EstadoLogin, error) {
	var e EstadoLogin
	err := c.login(ctx, RotaTokenDispositivo, PedidoToken{deviceCode}, &e)
	return e, err
}

// Renovar troca o refresh token por tokens novos.
func (c *Cliente) Renovar(ctx context.Context, refresh string) (Tokens, error) {
	var t Tokens
	err := c.login(ctx, RotaRenovar, PedidoRenovar{refresh}, &t)
	return t, err
}
