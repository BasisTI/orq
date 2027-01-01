package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/metricas"
	"github.com/BasisTI/orq/internal/oidc"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/web"
	"github.com/spf13/cobra"
)

// escutaServidor é onde o orq servidor escuta sem --escuta nem ORQ_SERVIDOR_ESCUTA.
const escutaServidor = "127.0.0.1:8377"

func (a *App) servidorCmd() *cobra.Command {
	var escuta string
	var escutaMetricas string
	padrao := a.Env("ORQ_SERVIDOR_ESCUTA")
	if padrao == "" {
		padrao = escutaServidor
	}
	padraoMetricas := a.Env("ORQ_METRICAS_ESCUTA")
	cmd := &cobra.Command{
		Use:   "servidor [--escuta 127.0.0.1:8377]",
		Short: "Sobe a Central num servidor só: a web, a página pública das specs e a API, sobre o Postgres",
		Long: `Roda em primeiro plano até SIGTERM ou SIGINT, sobre o PostgreSQL de ORQ_DATABASE_URL (aplica as
migrations pendentes ao abrir). Num endereço só atende:

  - a Central pela web (pendências, ondas, specs, tokens de máquina), com login no Keycloak;
  - a página pública das specs, GET /s/<código>, sem usuário;
  - a API que a CLI, o daemon e o TUI usam (ORQ_SERVIDOR_URL): POST /api/v1/rpc/<Método>, a espera
    longa do daemon em /api/v1/daemon/acoes, /api/v1/versao e /api/v1/snapshot, todos com
    Authorization: Bearer (token do orq login ou token de máquina); GET /api/v1/saude e o login
    das máquinas (/api/v1/auth/*) respondem sem credencial.

O login é OpenID Connect e é obrigatório. Configure no ambiente:

  ORQ_OIDC_EMISSOR         URL do realm (https://<keycloak>/realms/<realm>)
  ORQ_OIDC_CLIENT_ID       client confidencial, com o device flow ligado
  ORQ_OIDC_CLIENT_SEGREDO  segredo do client (só no servidor)
  ORQ_URL_PUBLICA          endereço do orq no navegador (https://<host>; http só no loopback)

No client, registre o redirect <ORQ_URL_PUBLICA>/auth/callback e o post logout redirect
<ORQ_URL_PUBLICA>/auth/saiu.

ORQ_HEARTBEAT (15s) é de quanto em quanto tempo cada daemon dá sinal de vida e ORQ_OFFLINE_APOS
(1m, maior que o primeiro), a idade do último sinal a partir da qual a máquina está offline.
ORQ_INATIVIDADE_PATAMARES (padrão 1h,2h; off desliga) define os patamares progressivos para avisar
quando uma onda aberta ficar parada sem atualizações.

--escuta (também ORQ_SERVIDOR_ESCUTA) aceita <endereço>:<porta> ou unix:<caminho> (unix: usa
$XDG_RUNTIME_DIR/orq/web.sock). O TLS é de um proxy na frente: fora do loopback, só sobe com
ORQ_URL_PUBLICA em https.

O Herdr e os avisos a coordenadores seguem com o orq daemon, na máquina de quem usa.
Opcionalmente, o servidor pode enriquecer MRs (GitLab/GitHub) e Taiga diretamente via HTTP
quando configurado com tokens de leitura:

  ORQ_GITLAB_URL           URL base do GitLab (definido junto com ORQ_GITLAB_TOKEN)
  ORQ_GITLAB_TOKEN         token de leitura do GitLab (PRIVATE-TOKEN, enviado só ao host de ORQ_GITLAB_URL)
  ORQ_GITHUB_TOKEN         token de leitura do GitHub (Bearer, enviado só para PRs de github.com)
  ORQ_GITHUB_API_URL       URL base da API REST/GraphQL do GitHub (opcional; padrão https://api.github.com)
  ORQ_TAIGA_URL            URL base do Taiga (ex. https://agile.basis.com.br)
  ORQ_TAIGA_TOKEN          token de leitura do Taiga (definido junto com ORQ_TAIGA_URL)
  ORQ_TAIGA_AUTH_TIPO      tipo do cabeçalho Authorization do Taiga (opcional; padrão Bearer)
  ORQ_ENRIQUECER_INTERVALO cadência do enriquecimento no servidor (opcional; padrão 30s, mínimo 5s)`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, parar := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer parar()
			heartbeat, offline, err := central.TemposDoAmbiente(a.Env)
			if err != nil {
				return err
			}
			patamaresInat, inatDesligada, err := central.PatamaresInatividadeDoAmbiente(a.Env)
			if err != nil {
				return err
			}
			enrCfg, err := enriquecer.ConfigServidorDoAmbiente(a.Env)
			if err != nil {
				return err
			}
			metCfg, err := metricas.ConfigDoAmbiente(a.Env)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("escuta-metricas") {
				metCfg.Escuta = strings.TrimSpace(escutaMetricas)
			}
			// O login e a escuta vêm antes do banco: configuração recusada ou porta ocupada não podem
			// deixar uma migration para trás.
			auth, err := a.autenticacao()
			if err != nil {
				return err
			}
			esc, err := web.Abrir(escuta, a.Env)
			if err != nil {
				return err
			}
			defer func() { _ = esc.Close() }()
			var escMet *web.Escuta
			if metCfg.Ativo() {
				escMet, err = web.Abrir(metCfg.Escuta, a.Env)
				if err != nil {
					return err
				}
				defer func() { _ = escMet.Close() }()
			}
			if !esc.Loopback && !strings.HasPrefix(auth.URLPublica(), "https://") {
				return &output.Error{Code: "uso", Cause: "fora do loopback o orq servidor exige ORQ_URL_PUBLICA em https", Recovery: "ponha um proxy com TLS na frente e use o endereço https dele, ou escute em 127.0.0.1", Exit: output.ExitUsage}
			}
			st, err := a.banco(ctx)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			st.Heartbeat, st.OfflineApos = heartbeat, offline
			st.InatividadePatamares, st.InatividadeDesligada = patamaresInat, inatDesligada
			if err := st.ConferirEscrita(ctx); err != nil {
				return err
			}
			logw := func(format string, args ...any) {
				fmt.Fprintf(a.Err, "%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
			}
			info := versaoAtual()
			var procMet *metricas.RegistroProcesso
			if metCfg.Ativo() {
				procMet = metricas.NovoRegistroProcesso(metricas.InfoServidor{
					Versao: info.Versao,
					Schema: central.Schema(),
					API:    api.Versao,
				})
			}
			u := &web.Unificado{
				Central: &web.Servidor{St: st, Auth: auth, Porta: esc.Porta, Log: logw,
					API: &web.InfoAPI{Versao: info.Versao, Commit: info.Commit}},
				Publico: &web.Publico{Fonte: st, Log: logw},
			}
			if procMet != nil {
				u.Central.ObservarHTTP = procMet.ObservarHTTP
			}
			var wg sync.WaitGroup
			enrCtx, pararEnr := context.WithCancel(ctx)
			defer func() {
				pararEnr()
				wg.Wait()
			}()
			if escMet != nil {
				exp := &metricas.Expositor{
					Fonte:    st,
					Processo: procMet,
					Token:    metCfg.Token,
					CacheTTL: metCfg.CacheTTL,
					Log:      logw,
				}
				srvMet := &http.Server{
					Handler:           exp.Handler(),
					ReadHeaderTimeout: 5 * time.Second,
					ReadTimeout:       10 * time.Second,
					WriteTimeout:      15 * time.Second,
					IdleTimeout:       60 * time.Second,
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					go func() {
						<-enrCtx.Done()
						c, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancelar()
						_ = srvMet.Shutdown(c)
					}()
					if err := srvMet.Serve(escMet.Listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
						logw("servidor: metricas: %v", err)
					}
				}()
				logw("servidor: métricas em %s (/metrics)", escMet.Descricao)
			}
			if enrCfg.Ativo() {
				enr := &enriquecer.Servidor{St: st, Config: enrCfg, Log: logw}
				if procMet != nil {
					enr.ObservarIntegracao = procMet.ObservarIntegracao
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					enr.Rodar(enrCtx)
				}()
				logw("servidor: enriquecimento ativo para %s (intervalo %s)", enrCfg.DescricaoFontes(), enrCfg.Intervalo)
			}
			if !inatDesligada {
				wg.Add(1)
				go func() {
					defer wg.Done()
					t := time.NewTicker(30 * time.Second)
					defer t.Stop()
					for {
						if err := st.AvaliarInatividade(enrCtx, 0); err != nil && enrCtx.Err() == nil {
							logw("servidor: inatividade: %v", err)
						}
						select {
						case <-enrCtx.Done():
							return
						case <-t.C:
						}
					}
				}()
			}
			logw("servidor: escutando em %s", esc.Descricao)
			return u.Servir(ctx, esc.Listener)
		},
	}
	cmd.Flags().StringVar(&escuta, "escuta", padrao, "endereço: <endereço>:<porta> ou unix:<caminho> (unix: usa $XDG_RUNTIME_DIR/orq/web.sock)")
	cmd.Flags().StringVar(&escutaMetricas, "escuta-metricas", padraoMetricas, "endereço dedicado para /metrics (Prometheus/OpenMetrics); vazio desliga (também ORQ_METRICAS_ESCUTA)")
	cmd.AddCommand(a.importarCmd())
	return cmd
}

// autenticacao lê a configuração do login. Nenhum erro repete valor de variável: um deles é o
// segredo do client.
func (a *App) autenticacao() (*web.Autenticacao, error) {
	recusa := func(causa string) error {
		return &output.Error{Code: "oidc_nao_configurado", Cause: causa,
			Recovery: "defina ORQ_OIDC_EMISSOR, ORQ_OIDC_CLIENT_ID, ORQ_OIDC_CLIENT_SEGREDO e ORQ_URL_PUBLICA no ambiente do orq servidor (veja o README, \"Login\")", Exit: output.ExitUsage}
	}
	v := map[string]string{}
	var faltam []string
	for _, k := range []string{"ORQ_OIDC_EMISSOR", "ORQ_OIDC_CLIENT_ID", "ORQ_OIDC_CLIENT_SEGREDO", "ORQ_URL_PUBLICA"} {
		if v[k] = strings.TrimSpace(a.Env(k)); v[k] == "" {
			faltam = append(faltam, k)
		}
	}
	if len(faltam) > 0 {
		return nil, recusa("falta definir " + strings.Join(faltam, ", "))
	}
	auth, err := web.NovaAutenticacao(oidc.Config{Emissor: v["ORQ_OIDC_EMISSOR"], ClientID: v["ORQ_OIDC_CLIENT_ID"], Segredo: v["ORQ_OIDC_CLIENT_SEGREDO"]}, v["ORQ_URL_PUBLICA"])
	if err != nil {
		return nil, recusa(err.Error())
	}
	return auth, nil
}
