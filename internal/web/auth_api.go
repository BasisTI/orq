package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/output"
)

// Padrões das rotas da API que respondem sem credencial: são as que a obtêm.
const (
	rotaDispositivo      = "POST " + api.RotaDispositivo
	rotaTokenDispositivo = "POST " + api.RotaTokenDispositivo
	rotaRenovar          = "POST " + api.RotaRenovar
)

func semCredencial(causa string) *output.Error {
	return &output.Error{Code: "nao_autenticado", Cause: causa,
		Recovery: "rode orq login nesta máquina ou, sem interação, gere um token de máquina novo na web (Tokens de máquina) e ponha em ORQ_TOKEN_MAQUINA", Exit: output.ExitConflict}
}

// falhaStore responde o erro da store como a API responde o de um método: quem ainda não se
// identificou recebe o mesmo recovery.
func (s *Servidor) falhaStore(w http.ResponseWriter, r *http.Request, err error) {
	(&api.Servidor{Log: s.Log}).Falha(w, r.Context(), "autenticação", err)
}

// falhaAutenticacao responde o erro de quem tentou se identificar na API.
func (s *Servidor) falhaAutenticacao(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, oidc.ErrCredencial):
		w.Header().Set("WWW-Authenticate", "Bearer")
		api.EscreverErro(w, http.StatusUnauthorized, semCredencial("o token não vale: venceu, foi revogado ou não é do orq"))
	case errors.Is(err, oidc.ErrIndisponivel):
		if s.Log != nil {
			s.Log("web: api: provedor: %v", err)
		}
		api.EscreverErro(w, http.StatusServiceUnavailable, &output.Error{Code: "provedor_indisponivel", Cause: "o orq servidor não conseguiu falar com o Keycloak",
			Recovery: "tente de novo em instantes; se persistir, veja o log do orq servidor", Exit: output.ExitUnexpected})
	case output.AsError(err).Code == "nao_autenticado":
		w.Header().Set("WWW-Authenticate", "Bearer")
		api.EscreverErro(w, http.StatusUnauthorized, semCredencial(output.AsError(err).Cause))
	default:
		s.falhaStore(w, r, err)
	}
}

// autenticarBearer valida o Bearer da API sem responder nada ao cliente.
func (s *Servidor) autenticarBearer(r *http.Request) (central.Usuario, bool, error) {
	tipo, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(tipo, "Bearer") || token == "" {
		return central.Usuario{}, false, nil
	}
	var u central.Usuario
	var err error
	if strings.HasPrefix(token, central.PrefixoTokenMaquina) {
		u, err = s.St.AutenticarTokenMaquina(r.Context(), token)
	} else {
		var id oidc.Identidade
		if id, err = s.Auth.OIDC.ValidarAcesso(r.Context(), token); err == nil {
			u, err = s.St.GarantirUsuario(r.Context(), id.ID, id.Nome)
			u.Gerente = id.Gerente
		}
	}
	return u, true, err
}

// autenticarBearerSomenteLeitura valida o Bearer da API sem escrever em usuario ou token_maquina.
// Usada exclusivamente no diagnóstico de recusas por versão incompatível, garantindo ausência de
// efeitos colaterais operacionais.
func (s *Servidor) autenticarBearerSomenteLeitura(r *http.Request) (central.Usuario, bool, error) {
	tipo, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(tipo, "Bearer") || token == "" {
		return central.Usuario{}, false, nil
	}
	if strings.HasPrefix(token, central.PrefixoTokenMaquina) {
		u, err := s.St.ConsultarTokenMaquina(r.Context(), token)
		return u, true, err
	}
	id, err := s.Auth.OIDC.ValidarAcesso(r.Context(), token)
	if err != nil {
		return central.Usuario{}, true, err
	}
	u, existe, err := s.St.ConsultarUsuario(r.Context(), id.ID)
	if err != nil {
		return central.Usuario{}, true, err
	}
	if !existe {
		u = central.Usuario{ID: id.ID, Nome: id.Nome}
	}
	u.Gerente = id.Gerente
	return u, true, nil
}

// registrarRecusaAPI anota o diagnóstico isolado na máquina quando um cliente autenticado fala
// uma versão fora da janela suportada. Usa autenticação somente leitura e nunca altera hostname,
// ultimo_heartbeat, ultimo_uso do token ou o cadastro do usuário; nenhum token vai ao log.
func (s *Servidor) registrarRecusaAPI(r *http.Request, versaoCliente int, situacao string) {
	if r.Header.Get(api.CabecalhoMaquina) == "" {
		return
	}
	origem := api.ClassificarOrigem(r)
	if !origem.PodeRegistrarRecusa() {
		return
	}
	u, tem, err := s.autenticarBearerSomenteLeitura(r)
	if !tem || err != nil {
		return
	}
	ctx := api.ComMaquina(comQuem(r, u))
	if err := s.St.RegistrarDiagnosticoAPI(ctx, origem.Componente, situacao, versaoCliente, api.Versao); err != nil && s.Log != nil {
		s.Log("web: api: registrar diagnostico api: %s", output.AsError(err).Code)
	}
}

// autenticarAPI exige o Bearer: um token de máquina ou o token de acesso do Keycloak. O cookie de
// sessão não vale aqui.
func (s *Servidor) autenticarAPI(w http.ResponseWriter, r *http.Request, next http.Handler) {
	// Rotas exclusivas de pré-voo somente leitura (C4): anunciam capacidade via cabeçalho e usam
	// exclusivamente autenticarBearerSomenteLeitura, sem registrar diagnóstico, ultimo_uso ou usuário.
	if r.URL.Path == api.RotaPreflightVersao || strings.HasPrefix(r.URL.Path, api.RotaPreflightRPC) {
		w.Header().Set(api.CabecalhoPreflightLeitura, "1")
		if metodo, ok := strings.CutPrefix(r.URL.Path, api.RotaPreflightRPC); ok {
			if !api.ConferirVersao(w, r) {
				return
			}
			if versaoCliente, okVer := api.VersaoNegociada(r); okVer {
				if errVer := api.ConferirMetodoNaVersao(versaoCliente, metodo); errVer != nil {
					_, tem, err := s.autenticarBearerSomenteLeitura(r)
					if !tem {
						w.Header().Set("WWW-Authenticate", "Bearer")
						api.EscreverErro(w, http.StatusUnauthorized, semCredencial("pedido sem credencial"))
						return
					}
					if err != nil {
						s.falhaAutenticacao(w, r, err)
						return
					}
					api.EscreverErro(w, http.StatusConflict, errVer)
					return
				}
			}
		}
		u, tem, err := s.autenticarBearerSomenteLeitura(r)
		if !tem {
			w.Header().Set("WWW-Authenticate", "Bearer")
			api.EscreverErro(w, http.StatusUnauthorized, semCredencial("pedido sem credencial"))
			return
		}
		if err != nil {
			s.falhaAutenticacao(w, r, err)
			return
		}
		next.ServeHTTP(w, comQuem(r, u))
		return
	}

	// Um orq fora da janela da API precisa saber disso antes de saber que falta credencial: é o
	// que leva o daemon antigo a sair pedindo o upgrade.
	if strings.HasPrefix(r.URL.Path, api.RotaRPC) || r.URL.Path == api.RotaAcoes || r.URL.Path == api.RotaAcompanhamento {
		if v, sit, fora := api.DiagnosticoRecusa(r); fora {
			s.registrarRecusaAPI(r, v, sit)
		}
		if !api.ConferirVersao(w, r) {
			return
		}
		// Validação de disponibilidade do método ou rota dedicada antes de qualquer escrita da
		// autenticação (ultimo_uso de token de máquina ou GarantirUsuario), preservando a
		// identificação via autenticação somente leitura.
		if versaoCliente, okVer := api.VersaoNegociada(r); okVer {
			var errVer *output.Error
			if metodo, ok := strings.CutPrefix(r.URL.Path, api.RotaRPC); ok {
				errVer = api.ConferirMetodoNaVersao(versaoCliente, metodo)
			} else {
				errVer = api.ConferirRotaNaVersao(versaoCliente, r.URL.Path)
			}
			if errVer != nil {
				_, tem, err := s.autenticarBearerSomenteLeitura(r)
				if !tem {
					w.Header().Set("WWW-Authenticate", "Bearer")
					api.EscreverErro(w, http.StatusUnauthorized, semCredencial("pedido sem credencial"))
					return
				}
				if err != nil {
					s.falhaAutenticacao(w, r, err)
					return
				}
				api.EscreverErro(w, http.StatusConflict, errVer)
				return
			}
		}
	}
	u, tem, err := s.autenticarBearer(r)
	if !tem {
		w.Header().Set("WWW-Authenticate", "Bearer")
		api.EscreverErro(w, http.StatusUnauthorized, semCredencial("pedido sem credencial"))
		return
	}
	if err != nil {
		s.falhaAutenticacao(w, r, err)
		return
	}
	next.ServeHTTP(w, comQuem(r, u))
}

// rotasLoginAPI são o device flow e o refresh do orq login. Passam pelo servidor para o segredo
// do client não ir às máquinas; nenhum corpo delas vai ao log.
func (s *Servidor) rotasLoginAPI(mux *http.ServeMux) {
	mux.HandleFunc(rotaDispositivo, s.iniciarDispositivo)
	mux.HandleFunc(rotaTokenDispositivo, s.tokenDispositivo)
	mux.HandleFunc(rotaRenovar, s.renovar)
}

func lerPedido(w http.ResponseWriter, r *http.Request, destino any) bool {
	if !api.ConferirVersao(w, r) {
		return false
	}
	if err := api.Decodificar(http.MaxBytesReader(w, r.Body, 32<<10), destino); err != nil {
		api.EscreverErro(w, http.StatusBadRequest, &output.Error{Code: "uso", Cause: "pedido que não é JSON", Exit: output.ExitUsage})
		return false
	}
	return true
}

func (s *Servidor) iniciarDispositivo(w http.ResponseWriter, r *http.Request) {
	var p struct{}
	if !lerPedido(w, r, &p) {
		return
	}
	d, err := s.Auth.OIDC.IniciarDispositivo(r.Context())
	if err != nil {
		s.falhaAutenticacao(w, r, err)
		return
	}
	responderJSON(w, http.StatusOK, api.Dispositivo{DeviceCode: d.DeviceCode, UserCode: d.UserCode, URL: d.URL, URLCompleta: d.URLCompleta,
		ValidadeS: int(d.Validade / time.Second), IntervaloS: int(d.Intervalo / time.Second)})
}

func tokensDaAPI(t oidc.Tokens, u central.Usuario) *api.Tokens {
	return &api.Tokens{AccessToken: t.Acesso, RefreshToken: t.Refresh, ValidadeS: int(t.Validade / time.Second), Usuario: u}
}

func (s *Servidor) tokenDispositivo(w http.ResponseWriter, r *http.Request) {
	var p api.PedidoToken
	if !lerPedido(w, r, &p) {
		return
	}
	t, err := s.Auth.OIDC.TokenDispositivo(r.Context(), p.DeviceCode)
	recusa := func(code, causa string) {
		api.EscreverErro(w, http.StatusUnauthorized, &output.Error{Code: code, Cause: causa, Recovery: "rode orq login de novo", Exit: output.ExitConflict})
	}
	switch {
	case errors.Is(err, oidc.ErrPendente):
		responderJSON(w, http.StatusOK, api.EstadoLogin{Estado: api.LoginPendente})
	case errors.Is(err, oidc.ErrDevagar):
		responderJSON(w, http.StatusOK, api.EstadoLogin{Estado: api.LoginDevagar})
	case errors.Is(err, oidc.ErrNegado):
		recusa("login_negado", "a aprovação foi negada no Keycloak")
	case errors.Is(err, oidc.ErrExpirado), errors.Is(err, oidc.ErrCredencial):
		recusa("login_expirado", "o código de verificação venceu antes da aprovação")
	case err != nil:
		s.falhaAutenticacao(w, r, err)
	default:
		u, err := s.St.EntrarUsuario(r.Context(), t.Identidade.ID, t.Identidade.Nome)
		if err != nil {
			s.falhaStore(w, r, err)
			return
		}
		responderJSON(w, http.StatusOK, api.EstadoLogin{Estado: api.LoginAprovado, Tokens: tokensDaAPI(t, u)})
	}
}

func (s *Servidor) renovar(w http.ResponseWriter, r *http.Request) {
	var p api.PedidoRenovar
	if !lerPedido(w, r, &p) {
		return
	}
	t, err := s.Auth.OIDC.Renovar(r.Context(), p.RefreshToken)
	if err != nil {
		s.falhaAutenticacao(w, r, err)
		return
	}
	u := central.Usuario{ID: t.Identidade.ID, Nome: t.Identidade.Nome}
	// Sem escrever no banco: a renovação funciona com ele só para leitura.
	if g, err := s.St.GarantirUsuario(r.Context(), u.ID, u.Nome); err == nil {
		u = g
	}
	responderJSON(w, http.StatusOK, tokensDaAPI(t, u))
}
