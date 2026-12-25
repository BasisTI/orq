package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/runtime"
	"github.com/BasisTI/orq/internal/upgrade"
	"github.com/spf13/cobra"
)

// doctorCmd promove `orq doctor` como comando de primeiro nível (D9), mantendo
// `orq plugin doctor` como alias compatível para o ambiente legado.
func (a *App) doctorCmd() *cobra.Command {
	var config string
	cmd := &cobra.Command{
		Use:   "doctor [--config <arquivo>]",
		Short: "Diagnóstico completo do orq: runtime (herdr-core/herdr), saúde, versões, systemd e dependências",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			d := a.doctor(ctx, config)
			// Anexa o bloco de diagnóstico Desktop (hc >= 0.1.23, hello + server.status,
			// orq.env XDG 0600, systemd --user e ambiguidade de runtime — A7 + R2 #3).
			itensDesktop := a.diagnosticarDesktop(ctx)
			for _, it := range itensDesktop {
				it.Bloco = "saude"
				d.Saude.Itens = append(d.Saude.Itens, it)
				d.Itens = append(d.Itens, it)
				if it.Estado == "erro" {
					d.Saude.OK = false
					d.OK = false
				}
				if it.Estado != "ok" {
					p := Problema{Bloco: "saude", Item: it.Nome, Estado: it.Estado, Code: strings.ReplaceAll(it.Nome, " ", "_"), Cause: it.Detalhe}
					if it.Erro != nil {
						if it.Erro.Code != "" {
							p.Code = it.Erro.Code
						}
						if it.Erro.Cause != "" {
							p.Cause = it.Erro.Cause
						}
						p.Recovery = it.Erro.Recovery
					}
					d.Problemas = append(d.Problemas, p)
				}
			}
			if err := a.emit(d, func(w io.Writer) error { return textoDoctor(w, d) }); err != nil {
				return err
			}
			if !d.OK {
				return &output.Error{
					Code:     "doctor_falhou",
					Cause:    "o diagnóstico encontrou problemas na instalação do orq",
					Recovery: "corrija os itens em erro acima e rode orq doctor novamente",
					Exit:     output.ExitConflict,
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&config, "config", "", "caminho do config.toml do Herdr legado (opcional)")
	return cmd
}

// diagnosticarDesktop confere a integração com o Herdr Desktop (hc >= 0.1.23),
// consultando server.status para pid/uptime_ms e aceitando hello válido sem eles (R2 #3),
// além de orq.env XDG (0600), systemd --user e ambiguidade de sessão (A7).
func (a *App) diagnosticarDesktop(ctx context.Context) []Item {
	return DiagnosticarDesktopCom(ctx, a.Env, nil)
}

// DiagnosticarDesktopCom permite injetar um *runtime.HerdrCore falso em testes.
func DiagnosticarDesktopCom(ctx context.Context, env func(string) string, hcCustom *runtime.HerdrCore) []Item {
	var itens []Item
	f := enriquecer.Ferramentas{Env: env}
	_, errHerdr := f.Resolver("herdr")
	resHC, errHC := f.Resolver("hc")

	// 1. Detecção de ambiguidade de runtime (zero efeitos + correção acionável — A1/A7).
	idSess, errDet := runtime.DetectarAmbiente(env, errHerdr == nil, errHC == nil || hcCustom != nil)
	if errDet != nil {
		oe := output.AsError(errDet)
		itens = append(itens, Item{
			Nome:    "runtime",
			Estado:  "aviso",
			Detalhe: oe.Cause,
			Erro:    oe,
		})
	} else {
		itens = append(itens, Item{
			Nome:    "runtime",
			Estado:  "ok",
			Detalhe: fmt.Sprintf("runtime=%s canal=%q", idSess.Runtime, idSess.Canal),
		})
	}

	// 2. hc (herdr-core): versão >= 0.1.23, hello (sem pid/uptime_ms) + server.status (com pid/uptime_ms).
	if hcCustom != nil || errHC == nil {
		hc := hcCustom
		origem := "diretorio"
		if hc == nil {
			hc = &runtime.HerdrCore{Ferramentas: f, Sessao: strings.TrimSpace(env("HC_SESSION"))}
			origem = resHC.Origem
		}
		info, errInfo := hc.CoreInfo(ctx)
		if errInfo != nil {
			itens = append(itens, Item{
				Nome:    "herdr-core",
				Estado:  "aviso",
				Origem:  origem,
				Detalhe: "hc encontrado mas core não respondeu: " + errInfo.Error(),
				Erro: &output.Error{
					Code:     "hc_indisponivel",
					Cause:    errInfo.Error(),
					Recovery: "inicie o core com `hc server start` ou confira HC_SESSION",
				},
			})
		} else {
			ver := extrairVersao(info.Version)
			if ver != "" && compararVersao(ver, runtime.MinHCVersion) < 0 {
				itens = append(itens, Item{
					Nome:    "herdr-core",
					Estado:  "erro",
					Origem:  origem,
					Detalhe: fmt.Sprintf("hc %s abaixo do mínimo %s", ver, runtime.MinHCVersion),
					Erro: &output.Error{
						Code:     "hc_desatualizado",
						Cause:    fmt.Sprintf("hc %s < %s", ver, runtime.MinHCVersion),
						Recovery: "atualize o herdr-core com `hc update`",
					},
				})
			} else {
				linger := "desconhecido"
				if info.KeepsRunningAfterLogout != nil {
					if *info.KeepsRunningAfterLogout {
						linger = "sim"
					} else {
						linger = "nao"
					}
				}
				itens = append(itens, Item{
					Nome:    "herdr-core",
					Estado:  "ok",
					Origem:  origem,
					Detalhe: fmt.Sprintf("hc %s · core_id=%s · pid=%d · uptime_ms=%d · keeps_running_after_logout=%s", info.Version, info.CoreID, info.PID, info.UptimeMs, linger),
				})
			}
		}
	}

	// 3. orq.env XDG (~/.config/orq/orq.env) e permissão 0600 (A7).
	if dirXDG := DirConfigXDG(env); dirXDG != "" {
		arq := filepath.Join(dirXDG, ArquivoAmbientePlugin)
		if st, err := os.Stat(arq); err == nil {
			perm := st.Mode().Perm()
			if perm&0o077 != 0 {
				itens = append(itens, Item{
					Nome:    "orq.env xdg",
					Estado:  "aviso",
					Detalhe: fmt.Sprintf("%s com permissão %04o (recomendado 0600)", arq, perm),
					Erro: &output.Error{
						Code:     "orq_env_permissao",
						Cause:    fmt.Sprintf("%s legível por grupo/outros (%04o)", arq, perm),
						Recovery: "rode `chmod 600 " + arq + "`",
					},
				})
			} else {
				itens = append(itens, Item{
					Nome:    "orq.env xdg",
					Estado:  "ok",
					Detalhe: arq + " (0600)",
				})
			}
		}
	}

	// 4. Serviço systemd --user (A7).
	ds := upgrade.DiagnosticarSystemd(env)
	if ds.SessaoUsuarioOK {
		det := "sessão systemd --user ativa"
		if ds.UnidadeExiste {
			det += " · unidade " + ds.UnidadeCaminho
		}
		itens = append(itens, Item{Nome: "systemd user", Estado: "ok", Detalhe: det})
	} else {
		itens = append(itens, Item{
			Nome:    "systemd user",
			Estado:  "aviso",
			Detalhe: ds.Causa,
			Erro:    &output.Error{Code: "systemd_user_indisponivel", Cause: ds.Causa, Recovery: ds.Correcao},
		})
	}

	return itens
}
