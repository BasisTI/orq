package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/spf13/cobra"
)

// ResultadoOndaEsperar é a saída estruturada de `orq onda esperar`.
type ResultadoOndaEsperar struct {
	Sinal   string `json:"sinal"`
	Codigo  int    `json:"codigo"`
	Detalhe string `json:"detalhe"`
}

type alvoEsperar struct {
	agente       string
	relatorio    string
	paradoDesde  time.Time
	comFilho     bool
	posBGDesde   time.Time
	fimTestesUTC string
	falhas       int
	falhasFilhos int
}

var (
	reSHAMetaEspera       = regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?(?:sha(?:\s+(?:do\s+)?head)?|commit(?:\s+head)?|head)(?:\*\*)?\s*[:=-]\s*[*` + "`" + `]*([0-9a-f]{7,40})\b`)
	reSHAEntregaEspera    = regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?entrega(?:\*\*)?\s*:.*\bsha(?:\s+(?:do\s+)?head)?\*{0,2}\s*[:=]?\s*[*` + "`" + `]*([0-9a-f]{7,40})\b`)
	reRodadaMetaEspera    = regexp.MustCompile(`(?i)^\s*[-*]?\s*(?:\*\*)?rodada(?:\*\*)?\s*[:=-]\s*[*` + "`" + `]*r?(\d+)[*` + "`" + `]*\b`)
	reRodadaH1Espera      = regexp.MustCompile(`(?i)^#\s+.*\bR(\d+)\b`)
	reBaseHistoricoEspera = regexp.MustCompile(`(?i)\b(base|merge-base|origin/main|anterior|hist[oó]rico|linha de base|devolvida em)\b`)
	reLinhaIncompletaEsp  = regexp.MustCompile(`(?i)^\s*(?:\[incompleto\]|todo:|pendente de preenchimento)\b`)
	reCampoIncompletoEsp  = regexp.MustCompile(`(?i)^\s*(?:[-*]\s*)?(?:status|estado|situa[çc][ãa]o|testes|evid[êe]ncias|resultado|veredito|conclus[ãa]o)\s*[:=-]\s*(.*)$`)
	reIncompletoValorEsp  = regexp.MustCompile(`(?i)\b(aguardando testes|ainda em andamento|em andamento|incompleto|rascunho|pendente de preenchimento|pendente|todo|tbd)\b`)
	reNegacaoIncompleto   = regexp.MustCompile(`(?i)\b(?:nenhum|nenhuma|sem|zero|0)\s+(?:[a-zà-ÿ0-9_-]+\s+){0,2}(?:pendentes?|pend[êe]ncias?|incompletos?|em andamento|aguardando|todo|rascunhos?)\b`)
	reSecaoEvidenciaEsp   = regexp.MustCompile(`(?i)^#{1,6}\s*(?:evid[êe]ncias?|testes?|valida[çc][ãa]o|o que tentei|resultado|entregas?)`)
	reCampoEvidenciaEsp   = regexp.MustCompile(`(?i)^\s*(?:[-*]\s*)?(?:evid[êe]ncias?|testes?)\s*[:=-]\s*(.*)$`)
	reSecaoQualquerEspera = regexp.MustCompile(`^#{1,6}\s+`)
)

func (a *App) ondaEsperarCmd() *cobra.Command {
	var paradoS, backgroundS, limiteS, intervaloS, rodada, posBGS int
	var onda int64
	var inicioEpoch int64
	var mrURL, shaEsperado, pendAbertaUS string
	var ignorar []string
	var sairPosBG bool

	cmd := &cobra.Command{
		Use:   "esperar [<agente>=<relatorio> ...]",
		Short: "Espera armada da onda: sai no primeiro sinal (relatório, pendência, MR, anomalia ou limite)",
		Long: `Substitui espera-onda.sh em Go. Vigia relatórios de workers, respostas de pendência (--onda,
com consumo exclusivo via Central), estado de MR/PR (--mr) e estado/filhos dos agentes no Herdr.

Códigos de saída (um por sinal):
   0  relatorio          relatório válido gravado
   1  blocked            worker blocked
   2  uso                argumento inválido
   3  limite             limite de tempo atingido
   4  pane-sumido        agente não existe mais (agent_not_found)
   5  parado             idle/done sem relatório por --parado-s
   6  pendencia          resposta nova consumida na onda (--onda)
   7  mr                 MR/PR mesclada ou fechada (--mr)
   8  herdr-indisponivel estado/filhos no Herdr falhou 5 voltas seguidas
   9  fonte-indisponivel Central (--onda) ou forja (--mr) falhou 5 voltas seguidas
  10  parado-background  idle/done com processo em background por --background-s
  11  pos-background     background cessou sem relatório válido (--sair-pos-background)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if paradoS < 0 || paradoS > 7200 {
				return usoErr("--parado-s aceita de 0 a 7200")
			}
			if backgroundS < 0 || backgroundS > 7200 {
				return usoErr("--background-s aceita de 0 a 7200")
			}
			if limiteS < 0 || limiteS > 7200 {
				return usoErr("--limite-s aceita de 0 a 7200")
			}
			if intervaloS < 1 || intervaloS > 600 {
				return usoErr("--intervalo-s precisa ser de 1 a 600")
			}
			if posBGS < 0 || posBGS > 7200 {
				return usoErr("--pos-background-s aceita de 0 a 7200")
			}
			if rodada < 0 || rodada > 999999 {
				return usoErr("--rodada inválido")
			}
			if onda < 0 {
				return usoErr("--onda inválido")
			}
			if len(ignorar) > 0 && onda == 0 {
				return usoErr("--ignorar só vale com --onda")
			}

			alvos := make([]*alvoEsperar, 0, len(args))
			for _, arg := range args {
				ag, rel, ok := strings.Cut(arg, "=")
				if !ok || strings.TrimSpace(ag) == "" || strings.TrimSpace(rel) == "" {
					return usoErr("esperava <agente>=<relatorio>, veio: %s", arg)
				}
				alvos = append(alvos, &alvoEsperar{agente: strings.TrimSpace(ag), relatorio: strings.TrimSpace(rel)})
			}
			if len(alvos) == 0 && onda == 0 && strings.TrimSpace(mrURL) == "" {
				return usoErr("informe ao menos um <agente>=<relatorio>, --onda ou --mr")
			}

			ignSet := map[string]bool{}
			for _, ch := range ignorar {
				ignSet[strings.TrimSpace(ch)] = true
			}

			ctx := cmd.Context()
			var stStore interface {
				ListarPendencias(context.Context, central.FiltroPendencias) ([]central.Pendencia, error)
				ConsumirAviso(context.Context, central.ChaveAvisoEntrega, string) error
			}
			if onda > 0 {
				cl, err := a.store(ctx)
				if err != nil {
					return err
				}
				stStore = cl
			}

			ferr := enriquecer.Ferramentas{Env: a.Env, Timeout: 20 * time.Second}
			inicio := time.Now()
			limite := time.Duration(limiteS) * time.Second
			intervalo := time.Duration(intervaloS) * time.Second
			if a.intervaloOndaEsperar > 0 {
				intervalo = a.intervaloOndaEsperar
			}
			paradoDur := time.Duration(paradoS) * time.Second
			bgDur := time.Duration(backgroundS) * time.Second
			posBGDur := time.Duration(posBGS) * time.Second
			const falhasMax = 5

			emitirFim := func(codigo int, sinal, detalhe string) error {
				res := ResultadoOndaEsperar{Sinal: sinal, Codigo: codigo, Detalhe: detalhe}
				if err := a.emit(res, func(w io.Writer) error {
					_, err := fmt.Fprintf(w, "espera-onda: sinal=%s %s\n", sinal, detalhe)
					return err
				}); err != nil {
					return err
				}
				if codigo == 0 {
					return nil
				}
				return errCodigoSaida{code: codigo}
			}

			if a.mode() == output.Text {
				fmt.Fprintf(a.Out, "espera-onda: armada com %d agente(s), parado %ds, background %ds, limite %ds\n", len(alvos), paradoS, backgroundS, limiteS)
			}

			falhasPend := 0
			falhasMR := 0

			ctxChamada := func() (context.Context, context.CancelFunc) {
				resta := limite - time.Since(inicio)
				t := 20 * time.Second
				if resta > 0 && resta < t {
					t = resta
				}
				if t < time.Second {
					t = time.Second
				}
				return context.WithTimeout(ctx, t)
			}

			for {
				agora := time.Now()

				// 1. Relatórios
				for _, al := range alvos {
					existe, valido, motivo := verificarRelatorioEspera(al.relatorio, shaEsperado, rodada, inicioEpoch)
					if !existe {
						continue
					}
					if valido {
						return emitirFim(0, "relatorio", fmt.Sprintf("agente %s gravou %s", al.agente, al.relatorio))
					}
					if a.mode() == output.Text {
						fmt.Fprintf(a.Out, "espera-onda: aviso=relatorio_invalido agente=%s arquivo=%s motivo=%s\n", al.agente, al.relatorio, motivo)
					}
				}

				// 2. Pendências respondidas (--onda)
				if onda > 0 && stStore != nil {
					cCtx, cancel := ctxChamada()
					pends, err := stStore.ListarPendencias(cCtx, central.FiltroPendencias{Respondidas: true, OndaID: onda})
					cancel()
					if err != nil {
						falhasPend++
						if falhasPend >= falhasMax {
							return emitirFim(9, "fonte-indisponivel", fmt.Sprintf("orq pend list falhou %d voltas seguidas: %s", falhasMax, truncarUmaLinha(err.Error(), 200)))
						}
					} else {
						var chavesGanhas []string
						erroConsumo := ""
						for _, p := range pends {
							if ignSet[p.Chave] {
								continue
							}
							if p.EhLote {
								var itensGanhos []string
								for _, it := range p.Itens {
									if it.RespostaVersao <= it.AvisadaVersao {
										continue
									}
									us := p.RefUS()
									chItem := fmt.Sprintf("aviso:%s:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaItem, p.Chave, it.Codigo, it.RespostaVersao)
									chaveCons := central.ChaveAvisoEntrega{
										Chave:       chItem,
										OndaID:      p.OndaID,
										Projeto:     us.Projeto,
										Ref:         us.Ref,
										Coordenador: p.Coordenador,
										TipoEfeito:  central.TipoEfeitoRespostaItem,
										Referencia:  p.Chave,
										Versao:      it.RespostaVersao,
										TipoAviso:   central.AvisoResposta,
										PendNumero:  p.Numero,
										ItensVersao: map[string]int{it.Codigo: it.RespostaVersao},
									}
									c2, cancel2 := ctxChamada()
									errC := stStore.ConsumirAviso(c2, chaveCons, "espera")
									cancel2()
									if errC == nil {
										itensGanhos = append(itensGanhos, fmt.Sprintf("%s=%d", it.Codigo, it.RespostaVersao))
									} else if !ehDisputaAviso(errC) {
										erroConsumo = errC.Error()
									}
								}
								if len(itensGanhos) > 0 {
									sort.Strings(itensGanhos)
									chavesGanhas = append(chavesGanhas, fmt.Sprintf("%s(%s)", p.Chave, strings.Join(itensGanhos, " ")))
								}
							} else {
								if p.AvisadaEm != nil && *p.AvisadaEm != "" {
									continue
								}
								if p.RespondidaEm == nil || *p.RespondidaEm == "" {
									continue
								}
								tResp, errT := time.Parse(time.RFC3339, *p.RespondidaEm)
								if errT != nil || tResp.Before(inicio.Truncate(time.Second)) {
									continue
								}
								ver := p.RespostaVersao
								if ver < 1 {
									ver = 1
								}
								us := p.RefUS()
								chaveCons := central.ChaveAvisoEntrega{
									Chave:       fmt.Sprintf("aviso:%s:%s:%s:v%d", p.Coordenador, central.TipoEfeitoRespostaPendencia, p.Chave, ver),
									OndaID:      p.OndaID,
									Projeto:     us.Projeto,
									Ref:         us.Ref,
									Coordenador: p.Coordenador,
									TipoEfeito:  central.TipoEfeitoRespostaPendencia,
									Referencia:  p.Chave,
									Versao:      ver,
									TipoAviso:   central.AvisoResposta,
									PendNumero:  p.Numero,
								}
								c2, cancel2 := ctxChamada()
								errC := stStore.ConsumirAviso(c2, chaveCons, "espera")
								cancel2()
								if errC == nil {
									chavesGanhas = append(chavesGanhas, p.Chave)
								} else if !ehDisputaAviso(errC) {
									erroConsumo = errC.Error()
								}
							}
						}
						if len(chavesGanhas) > 0 {
							return emitirFim(6, "pendencia", fmt.Sprintf("%d resposta(s) nova(s) na onda %d: %s", len(chavesGanhas), onda, strings.Join(chavesGanhas, " ")))
						}
						if erroConsumo != "" {
							falhasPend++
							if falhasPend >= falhasMax {
								return emitirFim(9, "fonte-indisponivel", fmt.Sprintf("orq pend consumir-aviso falhou %d voltas seguidas: %s", falhasMax, truncarUmaLinha(erroConsumo, 200)))
							}
						} else {
							falhasPend = 0
						}
					}
				}

				// 3. MR/PR (--mr)
				if strings.TrimSpace(mrURL) != "" {
					cCtx, cancel := ctxChamada()
					var estadoMR string
					var errMR error
					if a.consultarMREsperar != nil {
						estadoMR, errMR = a.consultarMREsperar(cCtx, mrURL)
					} else {
						var v central.ValorMR
						v, errMR = ferr.ConsultarMR(cCtx, mrURL)
						estadoMR = v.Estado
					}
					cancel()
					if errMR != nil {
						falhasMR++
						if falhasMR >= falhasMax {
							return emitirFim(9, "fonte-indisponivel", fmt.Sprintf("consulta da MR %s falhou %d voltas seguidas: %s", mrURL, falhasMax, truncarUmaLinha(errMR.Error(), 200)))
						}
					} else {
						falhasMR = 0
						low := strings.ToLower(strings.TrimSpace(estadoMR))
						if low == "merged" || low == "closed" {
							return emitirFim(7, "mr", fmt.Sprintf("%s está %s", mrURL, low))
						}
					}
				}

				// 4. Estado dos agentes no Herdr
				for _, al := range alvos {
					cCtx, cancel := ctxChamada()
					st, paneID, codErr := lerEstadoAgenteHerdr(cCtx, ferr, al.agente)
					cancel()
					switch st {
					case "blocked":
						return emitirFim(1, "blocked", fmt.Sprintf("agente %s está blocked", al.agente))
					case "sumiu":
						return emitirFim(4, "pane-sumido", fmt.Sprintf("agente %s não existe mais", al.agente))
					case "erro":
						al.falhas++
						if al.falhas >= falhasMax {
							return emitirFim(8, "herdr-indisponivel", fmt.Sprintf("estado de %s sem leitura em %d voltas seguidas (%s)", al.agente, falhasMax, codErr))
						}
						continue
					}
					al.falhas = 0

					if st == "working" {
						al.paradoDesde = time.Time{}
						al.comFilho = false
						al.posBGDesde = time.Time{}
						al.fimTestesUTC = ""
						al.falhasFilhos = 0
						continue
					}

					// Se há pendência humana aberta para a US vigiada, não conta como parado.
					if onda > 0 && strings.TrimSpace(pendAbertaUS) != "" && stStore != nil {
						cP, cancelP := ctxChamada()
						pAb, errP := stStore.ListarPendencias(cP, central.FiltroPendencias{Abertas: true, OndaID: onda})
						cancelP()
						if errP == nil && temPendenciaAbertaParaUS(pAb, pendAbertaUS) {
							al.paradoDesde = time.Time{}
							al.comFilho = false
							al.posBGDesde = time.Time{}
							continue
						}
					}

					// Verifica filhos em background no pane (sempre por descendentes reais das raízes).
					alvoPane := paneID
					if alvoPane == "" {
						alvoPane = al.agente
					}
					cF, cancelF := ctxChamada()
					temBG, pids, errF := lerFilhosPaneHerdr(cF, ferr, alvoPane, a.lerPSEsperar)
					cancelF()
					if errF != nil {
						al.falhasFilhos++
						if a.mode() == output.Text {
							fmt.Fprintf(a.Out, "espera-onda: aviso=observacao_incerta agente=%s erro=%s falhas=%d\n", al.agente, truncarUmaLinha(errF.Error(), 80), al.falhasFilhos)
						}
						if al.falhasFilhos >= falhasMax {
							return emitirFim(8, "herdr-indisponivel", fmt.Sprintf("observação de filhos de %s falhou %d voltas seguidas", al.agente, falhasMax))
						}
						continue
					}
					al.falhasFilhos = 0

					// Transição de background ativo -> cessou sem relatório válido.
					if sairPosBG {
						if al.comFilho && !temBG {
							al.posBGDesde = agora
							al.fimTestesUTC = agora.UTC().Format(time.RFC3339)
						}
						if !al.posBGDesde.IsZero() && !temBG && agora.Sub(al.posBGDesde) >= posBGDur {
							return emitirFim(11, "pos-background", fmt.Sprintf("agente %s %s após fim de background sem relatório válido fim_testes_em=%s", al.agente, st, al.fimTestesUTC))
						}
					}

					if al.paradoDesde.IsZero() || al.comFilho != temBG {
						al.paradoDesde = agora
						if temBG && a.mode() == output.Text {
							fmt.Fprintf(a.Out, "espera-onda: aviso=%s %s com processo em background (%s); conta --background-s=%ds, não --parado-s\n", al.agente, st, pids, backgroundS)
						}
					} else if temBG && agora.Sub(al.paradoDesde) >= bgDur {
						return emitirFim(10, "parado-background", fmt.Sprintf("agente %s %s sem relatório há %ds com processo em background (%s; limite %ds)", al.agente, st, int(agora.Sub(al.paradoDesde).Seconds()), pids, backgroundS))
					} else if !temBG && agora.Sub(al.paradoDesde) >= paradoDur {
						return emitirFim(5, "parado", fmt.Sprintf("agente %s %s sem relatório há %ds (limite %ds)", al.agente, st, int(agora.Sub(al.paradoDesde).Seconds()), paradoS))
					}
					al.comFilho = temBG
				}

				// 5. Limite
				if time.Since(inicio) >= limite {
					return emitirFim(3, "limite", fmt.Sprintf("limite de %ds atingido sem outro sinal", limiteS))
				}

				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(intervalo):
				}
			}
		},
	}

	cmd.Flags().IntVar(&paradoS, "parado-s", 600, "tempo idle/done sem relatório antes de sinalizar parado (máx. 7200)")
	cmd.Flags().IntVar(&backgroundS, "background-s", 3600, "tempo idle/done com processo em background (máx. 7200)")
	cmd.Flags().IntVar(&limiteS, "limite-s", 6600, "limite máximo da espera em segundos (máx. 7200)")
	cmd.Flags().IntVar(&intervaloS, "intervalo-s", 30, "pausa entre voltas em segundos (1 a 600)")
	cmd.Flags().Int64Var(&onda, "onda", 0, "vigia pendência respondida da onda (consumo exclusivo)")
	cmd.Flags().StringSliceVar(&ignorar, "ignorar", nil, "com --onda: chave de pendência a ignorar (repetível)")
	cmd.Flags().StringVar(&mrURL, "mr", "", "URL da MR/PR a vigiar para merge ou fechamento")
	cmd.Flags().StringVar(&shaEsperado, "sha", "", "exige SHA válido no relatório")
	cmd.Flags().IntVar(&rodada, "rodada", 0, "exige rodada válida no relatório")
	cmd.Flags().Int64Var(&inicioEpoch, "inicio-epoch", 0, "rejeita relatório mais antigo que esse epoch Unix")
	cmd.Flags().BoolVar(&sairPosBG, "sair-pos-background", false, "sai com código 11 (pos-background) quando o background cessa sem relatório válido")
	cmd.Flags().IntVar(&posBGS, "pos-background-s", 0, "tolerância após cessar background antes de sair (padrão 0)")
	cmd.Flags().StringVar(&pendAbertaUS, "pendencia-aberta-us", "", "não dispara parado enquanto a US tiver pendência aberta na onda")
	return cmd
}

func contemMarcadorIncompletoEspera(texto string) bool {
	limpo := reNegacaoIncompleto.ReplaceAllString(texto, " ")
	return reIncompletoValorEsp.MatchString(limpo)
}

func temSubitemIndentado(linhas []string, idx int) bool {
	for j := idx + 1; j < len(linhas); j++ {
		raw := linhas[j]
		st := strings.TrimSpace(raw)
		if st == "" {
			continue
		}
		if strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t") {
			return !contemMarcadorIncompletoEspera(st)
		}
		return false
	}
	return false
}

func verificarRelatorioEspera(caminho, shaEsperado string, rodada int, inicioEpoch int64) (existe, valido bool, motivo string) {
	info, err := os.Stat(caminho)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false, false, ""
	}
	if inicioEpoch > 0 && info.ModTime().Unix() < inicioEpoch {
		return true, false, "antigo"
	}
	if shaEsperado == "" && rodada == 0 {
		return true, true, ""
	}
	f, err := os.Open(caminho)
	if err != nil {
		return true, false, "leitura_recusada"
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil {
		return true, false, "leitura_recusada"
	}
	txt := string(b)
	linhasRaw := strings.Split(txt, "\n")
	var linhasNaoVazias []string
	for _, ln := range linhasRaw {
		st := strings.TrimSpace(ln)
		if st != "" {
			linhasNaoVazias = append(linhasNaoVazias, st)
		}
	}
	if len(linhasNaoVazias) < 3 {
		return true, false, "incompleto"
	}
	for i, raw := range linhasRaw {
		st := strings.TrimSpace(raw)
		if st == "" {
			continue
		}
		if reLinhaIncompletaEsp.MatchString(st) {
			return true, false, "incompleto"
		}
		if m := reCampoIncompletoEsp.FindStringSubmatch(strings.ReplaceAll(st, "*", "")); m != nil {
			val := strings.TrimSpace(m[1])
			if val == "" {
				if !temSubitemIndentado(linhasRaw, i) {
					return true, false, "incompleto"
				}
			} else if contemMarcadorIncompletoEspera(val) {
				return true, false, "incompleto"
			}
		}
	}
	if !temEvidenciaPreenchidaEspera(linhasRaw) {
		return true, false, "incompleto"
	}

	if rodada > 0 {
		rodadas := extrairRodadasMetadado(linhasRaw)
		if len(rodadas) == 0 {
			return true, false, "rodada_ausente"
		}
		for _, r := range rodadas {
			if r != rodada {
				return true, false, "rodada_divergente"
			}
		}
	}
	if shaEsperado != "" {
		alvo := strings.ToLower(strings.TrimSpace(shaEsperado))
		shas := extrairSHAsMetadado(linhasRaw)
		if len(shas) == 0 {
			return true, false, "sha_ausente"
		}
		achou := false
		for _, cand := range shas {
			if cand == alvo || (len(alvo) >= 7 && strings.HasPrefix(cand, alvo)) || (len(cand) >= 7 && strings.HasPrefix(alvo, cand)) {
				achou = true
			} else {
				return true, false, "sha_divergente"
			}
		}
		if !achou {
			return true, false, "sha_divergente"
		}
	}
	return true, true, ""
}

func temEvidenciaPreenchidaEspera(linhas []string) bool {
	emSecao := false
	emListaEvid := false
	for _, raw := range linhas {
		st := strings.TrimSpace(raw)
		if st == "" {
			continue
		}
		if reSecaoQualquerEspera.MatchString(st) {
			emSecao = reSecaoEvidenciaEsp.MatchString(st)
			emListaEvid = false
			continue
		}
		if m := reCampoEvidenciaEsp.FindStringSubmatch(strings.ReplaceAll(st, "*", "")); m != nil {
			val := strings.TrimSpace(m[1])
			if val != "" && !contemMarcadorIncompletoEspera(val) {
				return true
			}
			emListaEvid = true
			continue
		}
		if emListaEvid {
			if strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t") {
				if !contemMarcadorIncompletoEspera(st) {
					return true
				}
				continue
			}
			emListaEvid = false
		}
		if emSecao && !strings.HasPrefix(st, "<!--") && !contemMarcadorIncompletoEspera(st) {
			return true
		}
	}
	return false
}

func extrairRodadasMetadado(linhas []string) []int {
	var out []int
	emSecaoSecundaria := false
	for _, raw := range linhas {
		st := strings.TrimSpace(raw)
		if strings.HasPrefix(st, "## ") || strings.HasPrefix(st, "### ") {
			emSecaoSecundaria = true
			continue
		}
		if emSecaoSecundaria || reBaseHistoricoEspera.MatchString(raw) {
			continue
		}
		if m := reRodadaMetaEspera.FindStringSubmatch(raw); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				out = append(out, n)
			}
			continue
		}
		if m := reRodadaH1Espera.FindStringSubmatch(raw); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

func extrairSHAsMetadado(linhas []string) []string {
	var out []string
	emSecaoSecundaria := false
	for _, raw := range linhas {
		st := strings.TrimSpace(raw)
		if strings.HasPrefix(st, "## ") || strings.HasPrefix(st, "### ") {
			emSecaoSecundaria = true
			continue
		}
		if emSecaoSecundaria || reBaseHistoricoEspera.MatchString(raw) {
			continue
		}
		if m := reSHAMetaEspera.FindStringSubmatch(raw); m != nil {
			out = append(out, strings.ToLower(m[1]))
			continue
		}
		if m := reSHAEntregaEspera.FindStringSubmatch(raw); m != nil {
			out = append(out, strings.ToLower(m[1]))
		}
	}
	return out
}

func ehDisputaAviso(err error) bool {
	c := output.AsError(err).Code
	return c == "aviso_ja_reivindicado" || c == "aviso_reservado_em_curso"
}

func temPendenciaAbertaParaUS(pends []central.Pendencia, usRef string) bool {
	alvo := strings.TrimSpace(usRef)
	if parsed, err := refs.ParseUS(alvo); err == nil && parsed.Projeto != "" {
		alvo = parsed.Chave()
	}
	for _, p := range pends {
		if p.US == alvo && p.Estado == "aberta" {
			return true
		}
	}
	return false
}

func lerEstadoAgenteHerdr(ctx context.Context, f enriquecer.Ferramentas, agente string) (estado, paneID, codErro string) {
	out, err := f.Rodar(ctx, "herdr", "agent", "get", agente)
	if err != nil {
		fl := enriquecer.ComoFalha(err)
		for _, b := range [][]byte{fl.Erro, fl.Saida} {
			var e struct {
				Error *struct{ Code string } `json:"error"`
			}
			if json.Unmarshal(b, &e) == nil && e.Error != nil {
				if e.Error.Code == "agent_not_found" {
					return "sumiu", "", e.Error.Code
				}
				return "erro", "", e.Error.Code
			}
		}
		return "erro", "", err.Error()
	}
	var resp struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
				PaneID string `json:"pane_id"`
			} `json:"agent"`
		} `json:"result"`
		Error *struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "erro", "", "json_invalido"
	}
	if resp.Error != nil {
		if resp.Error.Code == "agent_not_found" {
			return "sumiu", "", resp.Error.Code
		}
		return "erro", "", resp.Error.Code
	}
	switch resp.Result.Agent.Status {
	case "working", "idle", "done", "blocked":
		return resp.Result.Agent.Status, resp.Result.Agent.PaneID, ""
	default:
		return "desconhecido", resp.Result.Agent.PaneID, ""
	}
}

func lerFilhosPaneHerdr(ctx context.Context, f enriquecer.Ferramentas, pane string, lerPS func(context.Context) (string, error)) (temFilho bool, resumo string, err error) {
	out, err := f.Rodar(ctx, "herdr", "pane", "process-info", "--pane", pane)
	if err != nil {
		return false, "", err
	}
	var resp struct {
		Result struct {
			ProcessInfo struct {
				ShellPID            int `json:"shell_pid"`
				ForegroundGroupID   int `json:"foreground_process_group_id"`
				ForegroundProcesses []struct {
					PID  int      `json:"pid"`
					Argv []string `json:"argv"`
				} `json:"foreground_processes"`
				Process struct {
					PID int `json:"pid"`
				} `json:"process"`
				PID int `json:"pid"`
			} `json:"process_info"`
		} `json:"result"`
		Error *struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return false, "", err
	}
	if resp.Error != nil {
		return false, "", fmt.Errorf("herdr pane process-info: %s", resp.Error.Code)
	}
	pi := resp.Result.ProcessInfo
	raizes := map[int]bool{}
	for _, fp := range pi.ForegroundProcesses {
		if fp.PID > 0 {
			raizes[fp.PID] = true
		}
	}
	if pi.Process.PID > 0 {
		raizes[pi.Process.PID] = true
	}
	if pi.PID > 0 {
		raizes[pi.PID] = true
	}
	if len(raizes) == 0 {
		return false, "", fmt.Errorf("raizes_ausentes: process-info de %s sem PID raiz", pane)
	}

	var psTexto string
	if lerPS != nil {
		psTexto, err = lerPS(ctx)
	} else {
		var psOut []byte
		psOut, err = exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,comm=").Output()
		psTexto = string(psOut)
	}
	if err != nil {
		return false, "", err
	}

	type procItem struct {
		pid  int
		ppid int
		comm string
	}
	var todos []procItem
	pidsPresentes := map[int]bool{}
	for _, ln := range strings.Split(psTexto, "\n") {
		campos := strings.Fields(ln)
		if len(campos) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(campos[0])
		ppid, e2 := strconv.Atoi(campos[1])
		if e1 != nil || e2 != nil || pid <= 0 {
			continue
		}
		pidsPresentes[pid] = true
		todos = append(todos, procItem{pid: pid, ppid: ppid, comm: campos[2]})
	}

	raizEncontrada := false
	for r := range raizes {
		if pidsPresentes[r] {
			raizEncontrada = true
			break
		}
	}
	if !raizEncontrada {
		return false, "", fmt.Errorf("raizes_ausentes: nenhum PID raiz de %s encontrado no ps", pane)
	}

	visitados := map[int]bool{}
	fila := make([]int, 0, len(raizes))
	for r := range raizes {
		visitados[r] = true
		fila = append(fila, r)
	}
	var descendentes []string
	for len(fila) > 0 {
		atual := fila[0]
		fila = fila[1:]
		for _, pr := range todos {
			if pr.ppid == atual && !visitados[pr.pid] {
				visitados[pr.pid] = true
				fila = append(fila, pr.pid)
				descendentes = append(descendentes, fmt.Sprintf("%s(%d)", pr.comm, pr.pid))
			}
		}
	}
	if len(descendentes) > 0 {
		return true, strings.Join(descendentes, " "), nil
	}
	return false, "", nil
}

func truncarUmaLinha(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}
