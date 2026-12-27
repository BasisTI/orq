package acompanhamento

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// AlvoObservacaoWorker descreve um worker/tentativa monitorado passivamente pelo produtor local.
type AlvoObservacaoWorker struct {
	Historica      bool
	VenceEm        string
	OndaID         int64
	US             refs.US
	Ciclo          int
	Rodada         int
	Papel          string
	ReservaID      int64
	ReservaGeracao int64
	DespachoID     int64
	Agente         string
	AgenteInferido bool // true quando derivado por convenção sem despacho/recursos/pane confirmados (B5)
	PaneEsperado   string
	SessaoEsperada string
	RelatorioPath  string
	SHAEsperado    string
	PREsperada     string
	InicioEpoch    int64
	VersaoEntrega  int
	ComandoAgyTela string // opcional: se blocked em agy, comando de 1 linha lido passivamente
}

// ConfigProdutor define tolerâncias e limites do produtor passivo de acompanhamento.
type ConfigProdutor struct {
	ParadoS        time.Duration // padrão 600s
	BackgroundS    time.Duration // padrão 3600s
	PosBackgroundS time.Duration // janela de graça pós-background para absorver escrita atômica tardia
	FalhasMax      int           // padrão 5
	MargemReserva  time.Duration // padrão 5m
}

func (c ConfigProdutor) normalizar() ConfigProdutor {
	if c.ParadoS <= 0 {
		c.ParadoS = 600 * time.Second
	}
	if c.BackgroundS <= 0 {
		c.BackgroundS = 3600 * time.Second
	}
	if c.FalhasMax <= 0 {
		c.FalhasMax = 5
	}
	if c.MargemReserva <= 0 {
		c.MargemReserva = central.MargemReservaVencerPadrao
	}
	return c
}

// Produtor observa workers locais de forma estritamente passiva (zero teclas, zero prompts,
// zero consumo de aviso, zero liberação de reserva), persiste estado por tentativa na Store para
// sobreviver a reinícios (inclusive na janela de graça) e registra métricas internas.
type Produtor struct {
	St           api.Central
	Herdr        ObservadorHerdr
	Validador    ValidadorRelatorio
	ClassifAgy   ClassificadorAgyPassivo
	Config       ConfigProdutor
	TrabalhoDir  string // raiz de trabalho (ORQ_TRABALHO_DIR) para resolver recursos.json e relatórios sem PacoteCaminho (B5)
	Now          func() time.Time
	PendAbertaUS func(ctx context.Context, ondaID int64, us refs.US) (bool, error)
}

func chaveEstadoLocal(a AlvoObservacaoWorker) string {
	return fmt.Sprintf("o%d:%s:c%d:r%d:%s:res%d:g%d", a.OndaID, a.US.Chave(), a.Ciclo, a.Rodada, a.Papel, a.ReservaID, a.ReservaGeracao)
}

// ObservarAlvos executa uma passada passiva sobre os alvos informados, reconstruindo estado
// persistido da Store (sobrevivendo a reinício do daemon) e contabilizando chamadas internas.
func (p *Produtor) ObservarAlvos(ctx context.Context, ondaID int64, alvos []AlvoObservacaoWorker) (ContadoresChamadas, error) {
	cfg := p.Config.normalizar()
	agora := AgoraUTC(p.Now)
	agoraStr := agora.Format(time.RFC3339)
	var cont ContadoresChamadas

	// Reconstroi estado persistido na Store (sobrevive a reinício durante janela de graça).
	estadosMap := map[string]central.EstadoObservacaoLocal{}
	if persistidos, err := p.St.ListarEstadosObservacaoAcompanhamento(ctx, ondaID); err == nil {
		for _, st := range persistidos {
			k := fmt.Sprintf("o%d:%s:c%d:r%d:%s:res%d:g%d", st.OndaID, refs.US{Projeto: st.Projeto, Ref: st.Ref}.Chave(), st.Ciclo, st.Rodada, st.Papel, st.ReservaID, st.ReservaGeracao)
			estadosMap[k] = st
		}
	}

	var primeiroErro error
	for _, alvo := range alvos {
		k := chaveEstadoLocal(alvo)
		st, ok := estadosMap[k]
		if !ok {
			st = central.EstadoObservacaoLocal{
				OndaID:          alvo.OndaID,
				Projeto:         alvo.US.Projeto,
				Ref:             alvo.US.Ref,
				Ciclo:           alvo.Ciclo,
				Rodada:          alvo.Rodada,
				Papel:           alvo.Papel,
				ReservaID:       alvo.ReservaID,
				ReservaGeracao:  alvo.ReservaGeracao,
				EstadoObservado: central.ObsEstadoWorking,
			}
		}

		// 1. Quando há Herdr configurado, verifica a identidade efetiva do agente ANTES da leitura
		// atômica do relatório (B6: divergência de sessão/pane bloqueia recomendação de transição e
		// jamais converte SessaoEsperada em sessão observada).
		var estAntes LeituraEstadoAgente
		herdrConsultado := false
		if !alvo.Historica && p.Herdr != nil && strings.TrimSpace(alvo.Agente) != "" {
			var errEst error
			estAntes, errEst = p.Herdr.Estado(ctx, alvo.Agente)
			cont.Herdr += estAntes.ChamadasHerdr
			herdrConsultado = true
			if errEst != nil || estAntes.Estado == "erro" {
				st.FalhasEstado++
				st.EstadoObservado = central.ObsEstadoDesconhecido
				if st.FalhasEstado >= cfg.FalhasMax {
					st.EstadoObservado = central.ObsEstadoFonteIndisponivel
					f := st.FalhasEstado
					_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
						OndaID:         alvo.OndaID,
						US:             &alvo.US,
						Ciclo:          alvo.Ciclo,
						Rodada:         alvo.Rodada,
						Papel:          alvo.Papel,
						ReservaID:      alvo.ReservaID,
						ReservaGeracao: alvo.ReservaGeracao,
						Tipo:           central.TipoEventoFonteIndisponivel,
						OcorridoEm:     agoraStr,
						Evidencia: central.EvidenciaObservacaoLocal{
							Fonte:              central.FonteHerdr,
							MotivoCodigo:       "herdr_estado_falhou",
							FalhasConsecutivas: &f,
							OcorrenciaID:       fmt.Sprintf("herdr-est-%d", st.FalhasEstado/cfg.FalhasMax),
						},
						EstadoLocal: &st,
					})
				} else {
					_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
				}
				continue
			}
			st.FalhasEstado = 0
			st.PaneObservado, st.SessaoObservada = estAntes.PaneID, estAntes.SessaoID

			// B6: verifica vínculo esperado de pane/sessão ANTES de aceitar qualquer relatório ou transição.
			paneDivergente := alvo.PaneEsperado != "" && estAntes.PaneID != "" && estAntes.PaneID != alvo.PaneEsperado
			sessaoDivergente := alvo.SessaoEsperada != "" && estAntes.SessaoID != "" && estAntes.SessaoID != alvo.SessaoEsperada
			sessaoAusenteQuandoEsperada := alvo.SessaoEsperada != "" && estAntes.Estado != "sumiu" && estAntes.SessaoID == ""
			if paneDivergente || sessaoDivergente || sessaoAusenteQuandoEsperada {
				st.EstadoObservado = central.ObsEstadoDesconhecido
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoEstadoDesconhecido,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						Fonte:        central.FonteHerdr,
						EstadoAgente: estAntes.Estado,
						MotivoCodigo: "vinculo_sessao_ou_pane_divergente",
						OcorrenciaID: fmt.Sprintf("vinc-%d", agora.Unix()/60),
					},
					EstadoLocal: &st,
				})
				continue
			}
		}

		// 2. Conferência atômica de relatório local (somente após vínculo efetivo conferido).
		if alvo.Rodada > 0 && p.Validador != nil && strings.TrimSpace(alvo.RelatorioPath) != "" {
			vr, err := p.Validador.Validar(ctx, PedidoValidacaoRelatorio{
				Raiz:        p.TrabalhoDir,
				Arquivo:     alvo.RelatorioPath,
				Projeto:     alvo.US.Projeto,
				Ref:         alvo.US.Ref,
				SHAEsperado: alvo.SHAEsperado,
				Rodada:      alvo.Rodada,
				Papel:       alvo.Papel,
				InicioEpoch: alvo.InicioEpoch,
				PREsperada:  alvo.PREsperada,
			})
			if err != nil {
				vr = ResultadoValidacaoRelatorio{Existe: true, Motivo: "leitura_recusada"}
			}
			if vr.Existe {
				if vr.Valido {
					// B6: dupla conferência de identidade DEPOIS da leitura atômica do relatório.
					// A leitura de identidade é sempre repetida, mesmo sem sessão/pane esperados,
					// para recusar troca de sessão/pane entre as duas extremidades da leitura e
					// nunca converter a sessão esperada em sessão observada.
					sessaoObservada := estAntes.SessaoID
					if herdrConsultado {
						estRelDepois, errDep := p.Herdr.Estado(ctx, alvo.Agente)
						cont.Herdr += estRelDepois.ChamadasHerdr
						motivoDiv := ""
						switch {
						case errDep != nil || estRelDepois.Estado == "erro":
							motivoDiv = "herdr_estado_falhou_apos_relatorio"
						case estRelDepois.Estado == "sumiu":
							motivoDiv = "agente_sumiu_durante_leitura_relatorio"
						case alvo.PaneEsperado != "" && estRelDepois.PaneID != alvo.PaneEsperado:
							motivoDiv = "pane_trocado_durante_leitura_relatorio"
						case alvo.SessaoEsperada != "" && estRelDepois.SessaoID != alvo.SessaoEsperada:
							motivoDiv = "sessao_trocada_durante_leitura_relatorio"
						case estAntes.SessaoID != estRelDepois.SessaoID:
							motivoDiv = "sessao_trocada_durante_leitura_relatorio"
						case estAntes.PaneID != estRelDepois.PaneID:
							motivoDiv = "pane_trocado_durante_leitura_relatorio"
						}
						if motivoDiv != "" {
							st.EstadoObservado = central.ObsEstadoDesconhecido
							_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
								OndaID:         alvo.OndaID,
								US:             &alvo.US,
								Ciclo:          alvo.Ciclo,
								Rodada:         alvo.Rodada,
								Papel:          alvo.Papel,
								ReservaID:      alvo.ReservaID,
								ReservaGeracao: alvo.ReservaGeracao,
								Tipo:           central.TipoEventoEstadoDesconhecido,
								OcorridoEm:     agoraStr,
								Evidencia: central.EvidenciaObservacaoLocal{
									Fonte:        central.FonteHerdr,
									EstadoAgente: estRelDepois.Estado,
									MotivoCodigo: motivoDiv,
									OcorrenciaID: fmt.Sprintf("rel-vinc-%d", agora.Unix()/60),
								},
								EstadoLocal: &st,
							})
							continue
						}
						sessaoObservada = estRelDepois.SessaoID
					}
					tardia := st.EstadoObservado == central.ObsEstadoBackgroundAtivo ||
						st.EstadoObservado == central.ObsEstadoPosBackgroundGraca ||
						st.EstadoObservado == central.ObsEstadoParado ||
						st.EstadoObservado == central.ObsEstadoOcioso
					if tardia && st.AlertaSuperadoEm == nil {
						s := agoraStr
						st.AlertaSuperadoEm = &s
					}
					st.EstadoObservado = central.ObsEstadoEntregaTardia
					h := vr.SHA256
					st.RelatorioHash = &h
					st.ParadoDesde = nil
					st.PosBGDesde = nil
					obs := central.ObservacaoLocalAcompanhamento{
						OndaID:         alvo.OndaID,
						US:             &alvo.US,
						Ciclo:          alvo.Ciclo,
						Rodada:         alvo.Rodada,
						Papel:          alvo.Papel,
						ReservaID:      alvo.ReservaID,
						ReservaGeracao: alvo.ReservaGeracao,
						DespachoID:     alvo.DespachoID,
						SessaoID:       sessaoObservada,
						Tipo:           central.TipoEventoRelatorioEntregue,
						OcorridoEm:     agoraStr,
						Evidencia: central.EvidenciaObservacaoLocal{
							RelatorioHash:      vr.SHA256,
							ModificadoEm:       vr.ModificadoEm,
							SomenteMetrica:     alvo.Historica || (alvo.SessaoEsperada != "" && !herdrConsultado),
							RelatorioPapel:     alvo.Papel,
							RelatorioVeredito:  vr.Veredito,
							AchadosBloqueantes: vr.AchadosBloqueantes,
							AchadosSerios:      vr.AchadosSerios,
							AchadosMenores:     vr.AchadosMenores,
							SHAAlvo:            vr.SHAEncontrado,
							PRURL:              vr.PRURL,
							VersaoEntrega:      alvo.VersaoEntrega,
							EntregaTardia:      tardia,
						},
						EstadoLocal: &st,
					}
					_, _, errReg := p.St.RegistrarObservacaoAcompanhamento(ctx, obs)
					if errReg != nil && output.AsError(errReg).Code == central.CodigoReservaNaoAtiva {
						errReg = p.St.RegistrarEntregaVencida(ctx, obs)
						// A vigilância recebe a entrega vencida. Só recuperar também
						// a métrica se o arquivo já existia na vigência do despacho.
						// A Store reconfere a janela e a identidade da tentativa.
						if errReg == nil && alvo.DespachoID > 0 && vr.ModificadoEm != "" && vr.ModificadoEm <= alvo.VenceEm {
							obs.Evidencia.SomenteMetrica = true
							obs.EstadoLocal = nil
							_, _, errReg = p.St.RegistrarObservacaoAcompanhamento(ctx, obs)
						}
					}
					if errReg != nil {
						if primeiroErro == nil {
							primeiroErro = errReg
						}
					}
					continue
				} else if !alvo.Historica && vr.Motivo != "arquivo_temporario_ignorado" && vr.Motivo != "ausente" && vr.Motivo != "vazio_ou_nao_regular" {
					// O alvo é a fonte preferencial de identidade para um arquivo inválido.
					pr := alvo.PREsperada
					if pr == "" {
						if mr, err := refs.ParseMR(vr.PRURL); err == nil {
							pr = mr.URL
						}
					}
					_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
						OndaID:         alvo.OndaID,
						US:             &alvo.US,
						Ciclo:          alvo.Ciclo,
						Rodada:         alvo.Rodada,
						Papel:          alvo.Papel,
						ReservaID:      alvo.ReservaID,
						ReservaGeracao: alvo.ReservaGeracao,
						DespachoID:     alvo.DespachoID,
						Tipo:           central.TipoEventoRelatorioInvalido,
						OcorridoEm:     agoraStr,
						Evidencia: central.EvidenciaObservacaoLocal{
							PRURL:          pr,
							VersaoEntrega:  alvo.VersaoEntrega,
							RelatorioHash:  vr.SHA256,
							RelatorioPapel: alvo.Papel,
							MotivoCodigo:   vr.Motivo,
						},
					})
				}
			}
		}

		if !herdrConsultado {
			continue
		}

		switch estAntes.Estado {
		case "sumiu":
			// B5: desaparecimento exige existência anterior comprovada ou identidade confirmada.
			// Um estado salvo anteriormente como `estado_desconhecido` NÃO prova que o agente existiu!
			existenciaAnteriorComprovada := ok &&
				st.EstadoObservado != "" &&
				st.EstadoObservado != central.ObsEstadoDesconhecido &&
				st.EstadoObservado != central.ObsEstadoFonteIndisponivel
			if alvo.AgenteInferido && !existenciaAnteriorComprovada {
				st.EstadoObservado = central.ObsEstadoDesconhecido
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoEstadoDesconhecido,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						Fonte:        central.FonteHerdr,
						EstadoAgente: "sumiu",
						MotivoCodigo: "identidade_agente_indeterminada",
						OcorrenciaID: fmt.Sprintf("indet-%d", alvo.ReservaID),
					},
					EstadoLocal: &st,
				})
				continue
			}
			st.EstadoObservado = central.ObsEstadoPaneSumido
			_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID:         alvo.OndaID,
				US:             &alvo.US,
				Ciclo:          alvo.Ciclo,
				Rodada:         alvo.Rodada,
				Papel:          alvo.Papel,
				ReservaID:      alvo.ReservaID,
				ReservaGeracao: alvo.ReservaGeracao,
				Tipo:           central.TipoEventoPaneSumido,
				OcorridoEm:     agoraStr,
				Evidencia: central.EvidenciaObservacaoLocal{
					EstadoAgente: "sumiu",
					MotivoCodigo: "agent_not_found",
					OcorrenciaID: "pane-sumido",
				},
				EstadoLocal: &st,
			})
			continue

		case "blocked":
			st.EstadoObservado = central.ObsEstadoBloqueado
			classif := ""
			if p.ClassifAgy != nil && strings.TrimSpace(alvo.ComandoAgyTela) != "" {
				// Classificação estritamente passiva (nunca envia Enter nem aprova).
				if cl, errCl := p.ClassifAgy.Classificar(ctx, alvo.ComandoAgyTela); errCl == nil {
					classif = cl
				} else {
					classif = "desconhecido"
				}
			}
			_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID:         alvo.OndaID,
				US:             &alvo.US,
				Ciclo:          alvo.Ciclo,
				Rodada:         alvo.Rodada,
				Papel:          alvo.Papel,
				ReservaID:      alvo.ReservaID,
				ReservaGeracao: alvo.ReservaGeracao,
				Tipo:           central.TipoEventoWorkerBloqueado,
				OcorridoEm:     agoraStr,
				Evidencia: central.EvidenciaObservacaoLocal{
					EstadoAgente:     "blocked",
					ClassificacaoAgy: classif,
					MotivoCodigo:     "worker_blocked",
					OcorrenciaID:     fmt.Sprintf("blocked-%s", classif),
				},
				EstadoLocal: &st,
			})
			continue

		case "desconhecido":
			st.EstadoObservado = central.ObsEstadoDesconhecido
			_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID:         alvo.OndaID,
				US:             &alvo.US,
				Ciclo:          alvo.Ciclo,
				Rodada:         alvo.Rodada,
				Papel:          alvo.Papel,
				ReservaID:      alvo.ReservaID,
				ReservaGeracao: alvo.ReservaGeracao,
				Tipo:           central.TipoEventoEstadoDesconhecido,
				OcorridoEm:     agoraStr,
				Evidencia: central.EvidenciaObservacaoLocal{
					Fonte:        central.FonteHerdr,
					EstadoAgente: "desconhecido",
					MotivoCodigo: "agent_status_nao_classificado",
					OcorrenciaID: fmt.Sprintf("status-desc-%d", agora.Unix()/60),
				},
				EstadoLocal: &st,
			})
			continue

		case "working":
			estavaDegradado := st.EstadoObservado == central.ObsEstadoDesconhecido || st.EstadoObservado == central.ObsEstadoFonteIndisponivel
			st.EstadoObservado = central.ObsEstadoWorking
			st.ComFilhos = false
			st.ParadoDesde = nil
			st.PosBGDesde = nil
			st.FimTestesEm = nil
			st.FalhasFilhos = 0
			if estavaDegradado {
				// S5: ao recuperar atividade após estado_desconhecido/fonte_indisponivel, emite fonte_recuperada.
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoFonteRecuperada,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						Fonte:        central.FonteHerdr,
						EstadoAgente: "working",
						MotivoCodigo: "worker_retomou_atividade",
						OcorrenciaID: fmt.Sprintf("rec-%d", agora.UnixNano()),
					},
					EstadoLocal: &st,
				})
			} else {
				_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
			}
			continue
		}

		// 3. idle / done: pendência humana aberta para a US classifica como espera_decisao (espera_normal).
		if p.PendAbertaUS != nil {
			if aberta, errP := p.PendAbertaUS(ctx, alvo.OndaID, alvo.US); errP == nil && aberta {
				st.EstadoObservado = central.ObsEstadoEsperaDecisao
				st.ParadoDesde = nil
				st.PosBGDesde = nil
				_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
				continue
			}
		}

		// 4. idle / done sem pendência aberta: inspecionar filhos com dupla conferência de vínculo (antes e depois).
		filhos, errFilhos := p.Herdr.Filhos(ctx, alvo.Agente)
		cont.Herdr += filhos.ChamadasHerdr
		estDepois, errDep := p.Herdr.Estado(ctx, alvo.Agente)
		cont.Herdr += estDepois.ChamadasHerdr

		// S1: se a sessão/pane mudou OU ficou ausente na segunda leitura (quando esperada), manter estado_desconhecido.
		sessaoAusenteDepois := (alvo.SessaoEsperada != "" || estAntes.SessaoID != "") && estDepois.SessaoID == ""
		if errDep != nil || sessaoAusenteDepois ||
			(estAntes.SessaoID != "" && estDepois.SessaoID != "" && estAntes.SessaoID != estDepois.SessaoID) ||
			(estAntes.PaneID != "" && estDepois.PaneID != "" && estAntes.PaneID != estDepois.PaneID) {
			st.EstadoObservado = central.ObsEstadoDesconhecido
			motivoSess := "sessao_trocada_durante_leitura_filhos"
			if sessaoAusenteDepois {
				motivoSess = "sessao_ausente_na_segunda_leitura"
			}
			_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID:         alvo.OndaID,
				US:             &alvo.US,
				Ciclo:          alvo.Ciclo,
				Rodada:         alvo.Rodada,
				Papel:          alvo.Papel,
				ReservaID:      alvo.ReservaID,
				ReservaGeracao: alvo.ReservaGeracao,
				Tipo:           central.TipoEventoEstadoDesconhecido,
				OcorridoEm:     agoraStr,
				Evidencia: central.EvidenciaObservacaoLocal{
					Fonte:        central.FonteHerdr,
					EstadoAgente: estDepois.Estado,
					MotivoCodigo: motivoSess,
					OcorrenciaID: fmt.Sprintf("sessao-troca-%d", agora.Unix()/60),
				},
				EstadoLocal: &st,
			})
			continue
		}

		// Falha de leitura de filhos ou raízes ausentes NUNCA prova fim de background (S2/S6 + parecer Sério 1).
		if errFilhos != nil || filhos.Status == "erro" || filhos.Status == "raizes_ausentes" {
			st.FalhasFilhos++
			st.EstadoObservado = central.ObsEstadoDesconhecido
			motivo := "herdr_filhos_falhou"
			if filhos.Status == "raizes_ausentes" {
				motivo = "raizes_processo_ausentes"
			}
			if st.FalhasFilhos >= cfg.FalhasMax {
				st.EstadoObservado = central.ObsEstadoFonteIndisponivel
				f := st.FalhasFilhos
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoFonteIndisponivel,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						Fonte:              central.FonteHerdr,
						EstadoAgente:       estDepois.Estado,
						MotivoCodigo:       motivo,
						FalhasConsecutivas: &f,
						OcorrenciaID:       fmt.Sprintf("filhos-falha-%d", st.FalhasFilhos/cfg.FalhasMax),
					},
					EstadoLocal: &st,
				})
			} else {
				f := st.FalhasFilhos
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoEstadoDesconhecido,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						Fonte:              central.FonteHerdr,
						EstadoAgente:       estDepois.Estado,
						MotivoCodigo:       motivo,
						FalhasConsecutivas: &f,
						OcorrenciaID:       fmt.Sprintf("filhos-inc-%d", st.FalhasFilhos),
					},
					EstadoLocal: &st,
				})
			}
			continue
		}

		st.FalhasFilhos = 0
		bgAtivo := filhos.Status == "com_filhos"
		if bgAtivo {
			// Com processo ativo (inclusive agy done com shell ou processo direto): espera_normal até teto BackgroundS.
			if !st.ComFilhos || st.ParadoDesde == nil {
				s := agoraStr
				st.ParadoDesde = &s
			}
			st.ComFilhos = true
			st.PosBGDesde = nil
			st.FimTestesEm = nil
			st.EstadoObservado = central.ObsEstadoBackgroundAtivo
			if tDesde, errT := time.Parse(time.RFC3339, *st.ParadoDesde); errT == nil && agora.Sub(tDesde) >= cfg.BackgroundS {
				dur := int64(agora.Sub(tDesde).Seconds())
				cf := true
				qf := filhos.QtdFilhos
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					Tipo:           central.TipoEventoWorkerParado,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						EstadoAgente:   estDepois.Estado,
						ComFilhos:      &cf,
						QtdFilhos:      &qf,
						DuracaoParadoS: &dur,
						MotivoCodigo:   "teto_background_excedido",
						OcorrenciaID:   fmt.Sprintf("bg-teto-%d", tDesde.Unix()),
					},
					EstadoLocal: &st,
				})
			} else {
				_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
			}
			continue
		}

		// Transição comprovada com_filhos -> sem_filhos (ou já em janela de graça após reinício).
		if st.ComFilhos || st.PosBGDesde != nil {
			if st.PosBGDesde == nil {
				s := agoraStr
				st.PosBGDesde = &s
				st.FimTestesEm = &s
			}
			st.ComFilhos = false
			st.EstadoObservado = central.ObsEstadoPosBackgroundGraca
			tPos, errT := time.Parse(time.RFC3339, *st.PosBGDesde)
			if errT == nil && agora.Sub(tPos) >= cfg.PosBackgroundS {
				fimT := *st.FimTestesEm
				cf := false
				_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
					OndaID:         alvo.OndaID,
					US:             &alvo.US,
					Ciclo:          alvo.Ciclo,
					Rodada:         alvo.Rodada,
					Papel:          alvo.Papel,
					ReservaID:      alvo.ReservaID,
					ReservaGeracao: alvo.ReservaGeracao,
					DespachoID:     alvo.DespachoID,
					Tipo:           central.TipoEventoFimBackground,
					OcorridoEm:     agoraStr,
					Evidencia: central.EvidenciaObservacaoLocal{
						EstadoAgente: estDepois.Estado,
						ComFilhos:    &cf,
						FimTestesEm:  fimT,
						PRURL:        alvo.PREsperada,
						SHAAlvo:      alvo.SHAEsperado,
						MotivoCodigo: "pos_background_sem_relatorio",
					},
					EstadoLocal: &st,
				})
			} else {
				_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
			}
			continue
		}

		// Sem filhos: conta tolerância ParadoS antes de emitir worker_parado.
		if st.ParadoDesde == nil {
			s := agoraStr
			st.ParadoDesde = &s
			st.EstadoObservado = central.ObsEstadoOcioso
			_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
			continue
		}
		if tDesde, errT := time.Parse(time.RFC3339, *st.ParadoDesde); errT == nil && agora.Sub(tDesde) >= cfg.ParadoS {
			dur := int64(agora.Sub(tDesde).Seconds())
			cf := false
			st.EstadoObservado = central.ObsEstadoParado
			_, _, _ = p.St.RegistrarObservacaoAcompanhamento(ctx, central.ObservacaoLocalAcompanhamento{
				OndaID:         alvo.OndaID,
				US:             &alvo.US,
				Ciclo:          alvo.Ciclo,
				Rodada:         alvo.Rodada,
				Papel:          alvo.Papel,
				ReservaID:      alvo.ReservaID,
				ReservaGeracao: alvo.ReservaGeracao,
				Tipo:           central.TipoEventoWorkerParado,
				OcorridoEm:     agoraStr,
				Evidencia: central.EvidenciaObservacaoLocal{
					EstadoAgente:   estDepois.Estado,
					ComFilhos:      &cf,
					DuracaoParadoS: &dur,
					MotivoCodigo:   "ocioso_sem_relatorio",
					OcorrenciaID:   fmt.Sprintf("parado-%d", tDesde.Unix()),
				},
				EstadoLocal: &st,
			})
		} else {
			st.EstadoObservado = central.ObsEstadoOcioso
			_ = p.St.SalvarEstadoObservacaoAcompanhamento(ctx, st)
		}
	}

	// Verifica reservas próximas de vencer na onda (sem nunca liberar por relógio).
	_, _ = p.St.VerificarReservasAcompanhamento(ctx, ondaID, cfg.MargemReserva)

	// Registra amostra deduplicada de custos internos do ciclo.
	if cont.Herdr > 0 || cont.ForjaGitHub > 0 || cont.ForjaGitLab > 0 || cont.CacheEmDia > 0 {
		_, _ = p.St.RegistrarMetricaAcompanhamento(ctx, central.AmostraMetricaAcompanhamento{
			ChaveAmostra:        fmt.Sprintf("prod:o%d:%d", ondaID, agora.UnixNano()),
			OndaID:              ondaID,
			Origem:              "daemon",
			ChamadasForjaGitHub: cont.ForjaGitHub,
			ChamadasForjaGitLab: cont.ForjaGitLab,
			ChamadasHerdr:       cont.Herdr,
			ChamadasCacheEmDia:  cont.CacheEmDia,
		})
	}
	return cont, primeiroErro
}
