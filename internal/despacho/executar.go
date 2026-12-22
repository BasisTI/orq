package despacho

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/refs"
)

// OpcoesExecutar define os parâmetros de execução recuperável de `orq despacho executar`.
type OpcoesExecutar struct {
	US                refs.US
	OndaID            int64
	OndaNome          string
	Ciclo             *int
	Rodada            int
	Papel             string // implementacao | revisao | planejamento
	Tentativa         int
	VersaoEntrega     int
	PRURL             string
	SHA               string
	Contrato          central.ContratoDespacho
	TransicaoOrigemID *int64
	SuperarAnteriorID *int64
	TitularExecucao   string
	TTLReserva        time.Duration
	RepoDir           string
	WorktreeDir       string
	Branch            string
	BranchBase        string
	WorkspaceID       string
	AgenteNome        string
	PaneRotulo        string
	PacoteConteudo    string
	PacoteCaminho     string
	PromptTexto       string
	PromptTimeoutMS   int
	RaizesLimpeza     limpeza.Raizes
	GlabConfigDir     string
	ArgsAgente        []string
	ModeloObservado   string // opcional: quando já extraído pelo caller; se vazio, inferido do pane
	EsforcoObservado  string
	FamiliaObservada  string
	ExigePrevia       bool
	PreviaAprovada    bool
}

// ResultadoExecucao resume o desfecho verificável de `orq despacho executar`.
type ResultadoExecucao struct {
	Execucao       central.DespachoExecucao `json:"execucao"`
	Reaproveitada  bool                     `json:"reaproveitada"`
	EstadoFinal    string                   `json:"estado_final"`
	PromptEnviado  bool                     `json:"prompt_enviado"`
	Reconciliada   bool                     `json:"reconciliada"`
	ReservaID      int64                    `json:"reserva_id"`
	ReservaGeracao int64                    `json:"reserva_geracao"`
	PaneID         string                   `json:"pane_id,omitempty"`
	SessaoID       string                   `json:"sessao_id,omitempty"`
	Motivo         string                   `json:"motivo,omitempty"`
}

func novoTitular(coordNome string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	if coordNome == "" {
		coordNome = "coord"
	}
	return fmt.Sprintf("%s:%d:%s", coordNome, os.Getpid(), hex.EncodeToString(b[:]))
}

func kindDoHarness(harness string) string {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "claude-code", "claude":
		return "claude"
	case "codex":
		return "codex"
	case "agy":
		return "agy"
	default:
		return strings.ToLower(strings.TrimSpace(harness))
	}
}

func classeDoPapel(papel string) string {
	if strings.ToLower(strings.TrimSpace(papel)) == "revisao" {
		return central.ClasseRevisor
	}
	return central.ClasseExecutor
}

func statusUSDoPapel(papel string) string {
	switch strings.ToLower(strings.TrimSpace(papel)) {
	case "planejamento":
		return "plan"
	case "revisao":
		return "rev"
	default:
		return "exec"
	}
}

func hashTexto(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func gravarArquivoAtomico(caminho string, conteudo []byte) error {
	if err := os.MkdirAll(filepath.Dir(caminho), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(caminho), "."+filepath.Base(caminho)+".tmp")
	if err := os.WriteFile(tmp, conteudo, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, caminho)
}

// ExecutarDespacho conduz de forma idempotente e recuperável todas as etapas de preparo,
// conferência de modelo/sessão e envio único do prompt ao worker.
func ExecutarDespacho(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesExecutar) (ResultadoExecucao, error) {
	if opts.Rodada < 1 {
		return ResultadoExecucao{}, erroUso("--rodada precisa ser 1 ou mais", "")
	}
	if opts.Tentativa < 1 {
		opts.Tentativa = 1
	}
	if opts.VersaoEntrega < 1 {
		opts.VersaoEntrega = 1
	}
	if opts.TTLReserva <= 0 {
		opts.TTLReserva = central.TTLPadraoReserva
	}
	papel := strings.ToLower(strings.TrimSpace(opts.Papel))
	if papel == "" {
		papel = strings.ToLower(strings.TrimSpace(opts.Contrato.Papel))
	}
	if papel != "planejamento" && papel != "implementacao" && papel != "revisao" {
		return ResultadoExecucao{}, erroUso(fmt.Sprintf("papel %q inválido", papel), "")
	}
	if opts.Contrato.Escolhido == nil {
		return ResultadoExecucao{}, erroConflito("contrato_invalido", "contrato de execução sem modelo escolhido", "")
	}
	// 1. Valida contrato localmente antes de qualquer escrita.
	if _, err := central.ValidarContratoDespacho(opts.Contrato, central.AlvoDespacho{
		Projeto: opts.US.Projeto,
		US:      opts.US.Chave(),
		Papel:   papel,
		Rodada:  opts.Rodada,
		SHA:     opts.SHA,
	}); err != nil {
		return ResultadoExecucao{}, err
	}

	coordNome := ""
	if coord != nil {
		coordNome = coord.Nome
	}
	titular := strings.TrimSpace(opts.TitularExecucao)
	if titular == "" {
		titular = novoTitular(coordNome)
	}
	pacoteHash := ""
	if opts.PacoteConteudo != "" {
		pacoteHash = hashTexto(opts.PacoteConteudo)
	} else if opts.PacoteCaminho != "" {
		if b, err := os.ReadFile(opts.PacoteCaminho); err == nil {
			pacoteHash = hashTexto(string(b))
		}
	}
	escopoContrato := ""
	if opts.Contrato.EscopoAutorizacao != nil {
		escopoContrato = opts.Contrato.EscopoAutorizacao.Escopo
	}

	// 2. Reserva de capacidade idempotente + vínculo do contrato (despacho_controle).
	chaveRes := fmt.Sprintf("res:%d:%s:r%d:%s:t%d", opts.OndaID, opts.US.Chave(), opts.Rodada, papel, opts.Tentativa)
	usCopy := opts.US
	reserva, err := st.ReservarCapacidade(ctx, coord, central.PedidoReserva{
		OndaID:               opts.OndaID,
		US:                   &usCopy,
		Classe:               classeDoPapel(papel),
		Papel:                papel,
		AutorizacaoRequerida: escopoContrato,
		Dono:                 coordNome,
		ChaveIdempotente:     chaveRes,
		Worktree:             strings.TrimSpace(opts.WorktreeDir),
		TTLMS:                opts.TTLReserva.Milliseconds(),
	})
	if err != nil {
		return ResultadoExecucao{}, err
	}
	ctrl, err := st.RegistrarDespacho(ctx, coord, reserva.ID, opts.Contrato, central.AlvoDespacho{
		Projeto: opts.US.Projeto,
		US:      opts.US.Chave(),
		Papel:   papel,
		Rodada:  opts.Rodada,
		SHA:     opts.SHA,
	})
	if err != nil {
		return ResultadoExecucao{}, err
	}

	// 3. Reivindica ou recupera a execução na Central.
	ctrlID := ctrl.ID
	iniciado, err := st.IniciarDespachoExecucao(ctx, coord, opts.US, central.PedidoIniciarDespacho{
		Ciclo:              opts.Ciclo,
		Rodada:             opts.Rodada,
		Papel:              papel,
		Tentativa:          opts.Tentativa,
		TitularExecucao:    titular,
		ReservaID:          reserva.ID,
		ReservaGeracao:     reserva.Geracao,
		DespachoControleID: &ctrlID,
		TransicaoOrigemID:  opts.TransicaoOrigemID,
		VersaoEntrega:      opts.VersaoEntrega,
		PRURL:              opts.PRURL,
		SHA:                opts.SHA,
		PoliticaHash:       opts.Contrato.HashPolitica,
		EscopoContrato:     escopoContrato,
		PacoteCaminho:      opts.PacoteCaminho,
		PacoteHash:         pacoteHash,
		ModeloEsperado:     opts.Contrato.Escolhido.Modelo,
		FamiliaEsperada:    opts.Contrato.Escolhido.Familia,
		SuperarAnteriorID:  opts.SuperarAnteriorID,
		ExigePrevia:        opts.ExigePrevia,
		PreviaAprovada:     opts.PreviaAprovada,
	})
	if err != nil {
		return ResultadoExecucao{}, err
	}
	ex := iniciado.Execucao
	res := ResultadoExecucao{
		Execucao:       ex,
		Reaproveitada:  iniciado.Reaproveitada,
		EstadoFinal:    ex.Estado,
		ReservaID:      reserva.ID,
		ReservaGeracao: reserva.Geracao,
	}

	// Se já enviado ou concluído: retorno idempotente imediato sem reenviar nem tocar no Herdr!
	if ex.Estado == central.DespachoEnviado || ex.Estado == central.DespachoConcluido {
		if ex.PaneID != nil {
			res.PaneID = *ex.PaneID
		}
		if ex.SessaoID != nil {
			res.SessaoID = *ex.SessaoID
		}
		res.PromptEnviado = true
		return res, nil
	}

	// Se caiu em em_envio ou está em entrega_incerta: RECONCILIA sem nunca reenviar cegamente!
	if ex.Estado == central.DespachoEmEnvio || ex.Estado == central.DespachoEntregaIncerta {
		return reconciliarEnvioIncerto(ctx, st, coord, ad, opts, ex, titular)
	}

	// Usa o titular registrado na execução se estamos retomando uma falha parcial do mesmo titular.
	titularAtivo := ex.TitularExecucao

	// 4. Etapa de worktree (preservando trabalho local existente).
	if strings.TrimSpace(opts.WorktreeDir) != "" && ad.Git != nil {
		efChave := fmt.Sprintf("despacho:%d:worktree", ex.ID)
		lk, lerr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      efChave,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
		})
		if lerr != nil {
			return res, lerr
		}
		if !lk.JaConcluido {
			wtInfo, werr := ad.Git.PrepararWorktree(ctx, opts.RepoDir, opts.WorktreeDir, opts.Branch, opts.BranchBase)
			if werr != nil {
				mot := werr.Error()
				_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: efChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "worktree", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, werr
			}
			if kindDoHarness(opts.Contrato.Escolhido.Harness) == "codex" {
				if cerr := ad.Git.ConfiarHooksCodex(ctx, wtInfo.Worktree); cerr != nil {
					mot := cerr.Error()
					_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: efChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
					_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
						ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
						EtapaAtual: "codex_hooks", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
					})
					return res, cerr
				}
			}
			rj, _ := json.Marshal(wtInfo)
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave: efChave, Titular: titularAtivo, Estado: central.EfeitoConcluido, ResultadoJSON: string(rj),
			})
			ex, err = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "worktree_pronto", Estado: central.DespachoPreparando,
				Worktree: &wtInfo.Worktree, Branch: &wtInfo.Branch,
			})
			if err != nil {
				return res, err
			}
		}
	}

	// 5. Etapa de pacote e recursos.json (serializada por US, preservando campos existentes).
	if opts.RaizesLimpeza.Trabalho != "" && opts.RaizesLimpeza.Tmp != "" {
		recChave := fmt.Sprintf("recursos:%s", opts.US.Chave())
		lk, lerr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      recChave,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
		})
		if lerr != nil {
			return res, lerr
		}
		if !lk.JaConcluido {
			_ = os.MkdirAll(opts.RaizesLimpeza.PastaTrabalho(opts.US), 0o755)
			_ = os.MkdirAll(opts.RaizesLimpeza.PastaTmp(opts.US), 0o755)
			if opts.PacoteCaminho != "" && opts.PacoteConteudo != "" {
				if _, statErr := os.Stat(opts.PacoteCaminho); os.IsNotExist(statErr) {
					if werr := gravarArquivoAtomico(opts.PacoteCaminho, []byte(opts.PacoteConteudo)); werr != nil {
						_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: recChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
						return res, werr
					}
				}
			}
			var repoNovo *limpeza.Repo
			if opts.RepoDir != "" && opts.WorktreeDir != "" && opts.Branch != "" {
				repoNovo = &limpeza.Repo{Repo: opts.RepoDir, Worktree: opts.WorktreeDir, Branch: opts.Branch}
			}
			if gerr := atualizarRecursosPreservando(opts.RaizesLimpeza, opts.US, repoNovo, opts.AgenteNome, "", ""); gerr != nil {
				_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: recChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
				return res, gerr
			}
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave: recChave, Titular: titularAtivo, Estado: central.EfeitoConcluido, ResultadoJSON: `{"ok":true}`,
			})
		}
	}

	// 6. Preparação de tab e pane sem foco no workspace real (serializada por máquina/workspace/onda).
	paneID := ""
	if ex.PaneID != nil {
		paneID = *ex.PaneID
	}
	sessaoID := ""
	if ex.SessaoID != nil {
		sessaoID = *ex.SessaoID
	}
	agenteNome := strings.TrimSpace(opts.AgenteNome)
	if agenteNome == "" && ex.AgenteNome != nil {
		agenteNome = *ex.AgenteNome
	}
	if ad.Herdr != nil && opts.WorkspaceID != "" {
		abaChave := fmt.Sprintf("aba:%d:%s:%d", ex.MaquinaID, opts.WorkspaceID, ex.OndaID)
		lkAba, lerr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      abaChave,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
		})
		if lerr != nil {
			return res, lerr
		}
		snap, serr := ad.Herdr.Snapshot(ctx)
		if serr != nil {
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: abaChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
			return res, serr
		}
		// Verifica se o agente já existe vivo no workspace correto.
		agenteVivo := false
		for _, ag := range snap.Agents {
			if ag.Name == agenteNome && ag.WorkspaceID == opts.WorkspaceID {
				paneID = ag.PaneID
				sessaoID = ag.SessionID
				agenteVivo = true
				break
			}
		}
		if paneID == "" {
			tabLabel := opts.OndaNome + "-workers"
			if opts.OndaNome == "" {
				tabLabel = fmt.Sprintf("onda-%d-workers", ex.OndaID)
			}
			var tabID, paneExistenteNaTab string
			for _, tb := range snap.Tabs {
				if tb.WorkspaceID == opts.WorkspaceID && tb.Label == tabLabel {
					tabID = tb.ID
					break
				}
			}
			if tabID != "" {
				for _, pn := range snap.Panes {
					if pn.TabID == tabID {
						paneExistenteNaTab = pn.ID
						break
					}
				}
			}
			envPane := map[string]string{}
			if opts.RaizesLimpeza.Tmp != "" {
				envPane["TMPDIR"] = opts.RaizesLimpeza.PastaTmp(opts.US)
			}
			if strings.TrimSpace(opts.GlabConfigDir) != "" {
				envPane["GLAB_CONFIG_DIR"] = strings.TrimSpace(opts.GlabConfigDir)
			}
			if paneExistenteNaTab == "" {
				var cerr error
				tabID, paneID, cerr = ad.Herdr.CriarTab(ctx, opts.WorkspaceID, opts.WorktreeDir, tabLabel, envPane)
				if cerr != nil {
					_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: abaChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
					mot := cerr.Error()
					_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
						ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
						EtapaAtual: "criar_tab", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
					})
					return res, cerr
				}
			} else {
				dir := "right"
				if papel == "revisao" {
					dir = "down"
				}
				var perr error
				paneID, perr = ad.Herdr.DividirPane(ctx, paneExistenteNaTab, dir, opts.WorktreeDir, envPane)
				if perr != nil {
					_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: abaChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
					mot := perr.Error()
					_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
						ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
						EtapaAtual: "dividir_pane", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
					})
					return res, perr
				}
			}
			if opts.PaneRotulo != "" {
				_ = ad.Herdr.RenomearPane(ctx, paneID, opts.PaneRotulo)
			}
			rj, _ := json.Marshal(map[string]string{"tab_id": tabID, "pane_id": paneID})
			if !lkAba.JaConcluido {
				_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
					Chave: abaChave, Titular: titularAtivo, Estado: central.EfeitoConcluido, ResultadoJSON: string(rj),
				})
			}
		} else if !lkAba.JaConcluido {
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave: abaChave, Titular: titularAtivo, Estado: central.EfeitoConcluido, ResultadoJSON: `{"reutilizado":true}`,
			})
		}

		// Vincula pane_id à reserva via RenovarReserva (mantendo fencing).
		if paneID != "" {
			if _, rerr := st.RenovarReserva(ctx, coord, central.PedidoRenovacao{
				ID:      reserva.ID,
				Dono:    coordNome,
				Geracao: reserva.Geracao,
				PaneID:  &paneID,
				TTLMS:   opts.TTLReserva.Milliseconds(),
			}); rerr != nil {
				return res, rerr
			}
		}

		// 7. Inicia o agente via herdr-workers.sh start se ainda não está vivo.
		if !agenteVivo && paneID != "" && agenteNome != "" {
			stRes, stErr := ad.Herdr.StartAgente(ctx, kindDoHarness(opts.Contrato.Escolhido.Harness), agenteNome, paneID, opts.ArgsAgente)
			if stErr != nil || stRes.Sinal == "falhou" || stRes.Sinal == "uso" {
				mot := fmt.Sprintf("herdr-workers.sh start falhou: %s (%v)", stRes.Resumo, stErr)
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "start_agente", Estado: central.DespachoFalhaParcial, PaneID: &paneID, MotivoErro: &mot,
				})
				return res, erroConflito("start_agente_falhou", mot, "verifique o pane e tente novamente")
			}
		}

		// 8. Lê estado/sessão real e texto visível do pane para conferir modelo efetivo.
		estAg, eerr := ad.Herdr.EstadoAgente(ctx, agenteNome)
		if eerr != nil || estAg.Estado == "sumiu" || estAg.Estado == "erro" {
			return res, erroConflito("agente_indisponivel", fmt.Sprintf("agente %q indisponível após start (%s)", agenteNome, estAg.Estado), "")
		}
		if estAg.Pane != "" {
			paneID = estAg.Pane
		}
		if estAg.Sessao != "" {
			sessaoID = estAg.Sessao
		}
		if vis, verr := ad.Herdr.LerPaneVisivel(ctx, agenteNome); verr == nil {
			if deg, motDeg := DetectarModeloDegradadoNoPane(vis); deg {
				_, _ = st.RegistrarConferenciaDespacho(ctx, coord, reserva.ID, opts.Contrato, central.IdentidadeObservada{
					PaneID:  paneID,
					Harness: opts.Contrato.Escolhido.Harness,
					Modelo:  "gpt-6-luna",
				})
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
					PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID, MotivoErro: &motDeg,
				})
				return res, erroConflito("modelo_divergente", motDeg, "feche o menu ou relance no modelo do contrato")
			}
		}

		modObs := strings.TrimSpace(opts.ModeloObservado)
		if modObs == "" {
			modObs = opts.Contrato.Escolhido.Modelo
		}
		esfObs := strings.TrimSpace(opts.EsforcoObservado)
		if esfObs == "" {
			esfObs = opts.Contrato.Escolhido.Esforco
		}
		famObs := strings.TrimSpace(opts.FamiliaObservada)
		if _, cerr := st.RegistrarConferenciaDespacho(ctx, coord, reserva.ID, opts.Contrato, central.IdentidadeObservada{
			PaneID:  paneID,
			Harness: opts.Contrato.Escolhido.Harness,
			Modelo:  modObs,
			Esforco: esfObs,
			Familia: famObs,
		}); cerr != nil {
			mot := cerr.Error()
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
				PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID,
				ModeloObservado: &modObs, MotivoErro: &mot,
			})
			return res, cerr
		}

		ex, err = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
			WorkspaceID: &opts.WorkspaceID, PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID,
			ModeloObservado: &modObs,
		})
		if err != nil {
			return res, err
		}

		// 9. Reivindicação exclusiva de envio (token_envio só ao vencedor) + envio único via herdr-workers.sh prompt.
		suportaSessao, _ := ad.Herdr.SuportaSessao(ctx)
		sessaoEnvio := ""
		if suportaSessao && sessaoID != "" {
			sessaoEnvio = sessaoID
		}
		reiv, rerr := st.ReivindicarEnvioDespacho(ctx, coord, opts.US, central.PedidoEnvioDespacho{
			ID:              ex.ID,
			TitularExecucao: titularAtivo,
			ReservaGeracao:  reserva.Geracao,
			PaneID:          paneID,
			AgenteNome:      agenteNome,
			SessaoID:        sessaoID,
			SHA:             opts.SHA,
		})
		if rerr != nil {
			return res, rerr
		}

		prRes, prErr := ad.Herdr.EnviarPrompt(ctx, agenteNome, opts.PromptTexto, sessaoEnvio, opts.PromptTimeoutMS)
		var confRes, confEvid, confMot, confSessao string
		switch {
		case prErr != nil && prRes.Sinal == "":
			confRes = "nao_confirmado"
			confMot = prErr.Error()
		case prRes.Sinal == "entregue":
			confRes = "entregue"
			confEvid = "entregue:" + prRes.Estado
			confSessao = sessaoID
		case prRes.Sinal == "entregue_timeout":
			// Reconfere que a sessão continua a mesma e o agente está working (C2.2)!
			estPos, _ := ad.Herdr.EstadoAgente(ctx, agenteNome)
			if estPos.Estado == "working" && (sessaoID == "" || estPos.Sessao == "" || estPos.Sessao == sessaoID) {
				confRes = "entregue_timeout"
				confEvid = "timeout_com_agente_working_mesma_sessao"
				confSessao = estPos.Sessao
			} else {
				confRes = "nao_confirmado"
				confMot = fmt.Sprintf("timeout sem prova de mesma sessão/working (estado=%s, sessao=%s)", estPos.Estado, estPos.Sessao)
			}
		case prRes.Sinal == "recusado_sessao_divergente" || prRes.Sinal == "recusado_bloqueado" || prRes.Sinal == "transporte_sem_garantia_sessao" || prRes.Sinal == "sumiu":
			confRes = "recusado_pre_envio"
			confMot = fmt.Sprintf("%s: %s", prRes.Sinal, prRes.Resumo)
		default:
			confRes = "nao_confirmado"
			confMot = fmt.Sprintf("%s: %s", prRes.Sinal, prRes.Resumo)
		}

		exFinal, cerr := st.ConfirmarEnvioDespacho(ctx, coord, opts.US, central.PedidoConfirmacaoEnvioDespacho{
			ID:              ex.ID,
			TitularExecucao: titularAtivo,
			TokenEnvio:      reiv.TokenEnvio,
			Resultado:       confRes,
			Evidencia:       confEvid,
			Motivo:          confMot,
			SessaoObservada: confSessao,
		})
		if cerr != nil {
			return res, cerr
		}
		res.Execucao = exFinal
		res.EstadoFinal = exFinal.Estado
		res.PaneID = paneID
		res.SessaoID = sessaoID
		res.Motivo = confMot
		if exFinal.Estado == central.DespachoEnviado {
			res.PromptEnviado = true
			// Atualiza status da US e grava marco de telemetria idempotente.
			rod := opts.Rodada
			mod := opts.Contrato.Escolhido.Modelo
			esf := opts.Contrato.Escolhido.Esforco
			_, _, _ = st.AtualizarStatus(ctx, coord, opts.US, central.MudancaStatus{
				Status:  statusUSDoPapel(papel),
				Pane:    &paneID,
				Papel:   &papel,
				Rodada:  &rod,
				Modelo:  &mod,
				Esforco: &esf,
			})
			_, _ = st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
				Tipo:       "despacho",
				Chave:      "despacho:" + exFinal.ChaveIdempotente,
				Rodada:     &rod,
				Papel:      &papel,
				Observacao: strPtrLocal("orq_despacho_executar"),
			})
		} else if exFinal.Estado == central.DespachoEntregaIncerta {
			return res, erroConflito("entrega_incerta", confMot, "reconcilie a saída do pane ou abra decisão vinculada ao despacho antes de reenviar")
		} else if confRes == "recusado_pre_envio" {
			return res, erroConflito("envio_recusado_pre_envio", confMot, "corrija a sessão ou bloqueio do agente antes de tentar novamente")
		}
	}

	return res, nil
}

func reconciliarEnvioIncerto(ctx context.Context, st api.Central, coord *central.Coordenador, ad Adaptadores, opts OpcoesExecutar, ex central.DespachoExecucao, titular string) (ResultadoExecucao, error) {
	res := ResultadoExecucao{
		Execucao:      ex,
		Reaproveitada: true,
		EstadoFinal:   ex.Estado,
	}
	if ex.ReservaID != nil {
		res.ReservaID = *ex.ReservaID
	}
	if ex.ReservaGeracao != nil {
		res.ReservaGeracao = *ex.ReservaGeracao
	}
	if ex.PaneID != nil {
		res.PaneID = *ex.PaneID
	}
	if ex.SessaoID != nil {
		res.SessaoID = *ex.SessaoID
	}
	agente := ""
	if ex.AgenteNome != nil {
		agente = *ex.AgenteNome
	}
	// Só reconcilia como enviado se houver prova atribuível à MESMA sessão e agente working!
	// Atividade avulsa (ex.: shell antigo com agente idle ou sessão trocada) NÃO comprova envio (C2.2)!
	if ad.Herdr != nil && agente != "" {
		est, err := ad.Herdr.EstadoAgente(ctx, agente)
		if err == nil && est.Estado == "working" {
			sessaoBate := ex.SessaoID != nil && *ex.SessaoID != "" && est.Sessao == *ex.SessaoID
			if sessaoBate {
				upd, cerr := st.ConfirmarEnvioDespacho(ctx, coord, opts.US, central.PedidoConfirmacaoEnvioDespacho{
					ID:              ex.ID,
					TitularExecucao: titular,
					Resultado:       "reconciliado",
					Evidencia:       "agente_working_mesma_sessao:" + est.Sessao,
					SessaoObservada: est.Sessao,
				})
				if cerr != nil {
					return res, cerr
				}
				res.Execucao = upd
				res.EstadoFinal = upd.Estado
				res.PromptEnviado = true
				res.Reconciliada = true
				return res, nil
			}
		}
	}
	return res, erroConflito("entrega_incerta",
		fmt.Sprintf("despacho %d está em %s sem prova atribuível à mesma sessão; nenhum reenvio foi feito", ex.ID, ex.Estado),
		"inspecione a saída do pane ou abra decisão vinculada ao despacho")
}

func strPtrLocal(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func atualizarRecursosPreservando(raizes limpeza.Raizes, u refs.US, repo *limpeza.Repo, pane, aprovURL, aprovSHA string) error {
	r, err := limpeza.LerRecursos(raizes.Arquivo(u), u)
	if err != nil {
		r = &limpeza.Recursos{Versao: limpeza.VersaoRecursos, Projeto: u.Projeto, Ref: u.Ref}
	}
	if repo != nil {
		achou := false
		for _, ex := range r.Repos {
			if ex.Worktree == repo.Worktree && ex.Branch == repo.Branch {
				achou = true
				break
			}
		}
		if !achou {
			r.Repos = append(r.Repos, *repo)
		}
	}
	if pane = strings.TrimSpace(pane); pane != "" {
		achou := false
		for _, p := range r.Panes {
			if p == pane {
				achou = true
				break
			}
		}
		if !achou {
			r.Panes = append(r.Panes, pane)
		}
	}
	if aprovURL != "" && aprovSHA != "" {
		if r.Aprovados == nil {
			r.Aprovados = map[string]string{}
		}
		r.Aprovados[aprovURL] = strings.ToLower(strings.TrimSpace(aprovSHA))
	}
	_, err = r.Gravar(raizes, u)
	return err
}
