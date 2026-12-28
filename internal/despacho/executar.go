package despacho

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/limpeza"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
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
	ModeloObservado   string // observação independente do modelo real no pane (nunca inferido do contrato)
	EsforcoObservado  string
	FamiliaObservada  string
	CatalogoAgy       *CatalogoAgy // catálogo oficial local sem rede para rótulos da barra do agy (C7 R11)
	VersaoAgy         string       // versão efetivamente identificada do agy para validar CatalogoAgy
	ExigePrevia       bool
	PreviaAprovada    bool
	// ItensAplicados é a seleção explícita (código e versão) dos itens de lote que este envio aplica (S4).
	ItensAplicados []central.ItemAplicadoLote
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

func motivoRecusaRevisao(err error) string {
	for _, codigo := range []string{central.CodigoVariantes, central.CodigoPRJaAprovadaMesmoSHA} {
		if eConflito(err, codigo) {
			return codigo
		}
	}
	return ""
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
// conferência independente de modelo/sessão e envio único do prompt ao worker.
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
	// B8: workspace e Herdr são obrigatórios para executar despacho com entrega real.
	if ad.Herdr == nil || strings.TrimSpace(opts.WorkspaceID) == "" {
		return ResultadoExecucao{}, erroConflito("ambiente_herdr_ausente",
			"workspace_id e adaptador Herdr são obrigatórios para executar despacho",
			"informe --workspace e verifique o ambiente Herdr")
	}
	// S1: se --pacote foi informado sem conteúdo inline, exige que o arquivo exista no disco!
	pacoteHash := ""
	if opts.PacoteConteudo != "" {
		pacoteHash = hashTexto(opts.PacoteConteudo)
	} else if strings.TrimSpace(opts.PacoteCaminho) != "" {
		b, rerr := os.ReadFile(opts.PacoteCaminho)
		if rerr != nil {
			return ResultadoExecucao{}, erroConflito("pacote_ausente",
				fmt.Sprintf("arquivo de pacote %q ausente ou ilegível: %v", opts.PacoteCaminho, rerr),
				"gere o pacote da rodada antes de executar o despacho")
		}
		pacoteHash = hashTexto(string(b))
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

	// 1b. US #180 R9/R10: confirma explicitamente ANTES de qualquer reserva, spawn ou envio que o
	// servidor da Central suporta confirmação atômica com projeção transacional de US/telemetria.
	// Só classifica como incompatibilidade (`servidor_desatualizado`) quando houver versão/método
	// sem suporte ou capacidade negada; erros transitórios (banco, autenticação, contexto cancelado,
	// transporte) são devolvidos com código e orientação originais preservados, sem efeitos!
	capDesp, capErr := st.CapacidadesDespacho(ctx)
	if capErr != nil {
		if errors.Is(capErr, context.Canceled) || errors.Is(capErr, context.DeadlineExceeded) {
			return ResultadoExecucao{}, capErr
		}
		cod := output.AsError(capErr).Code
		if cod == "servidor_desatualizado" || cod == "metodo_desconhecido" || cod == "nao_encontrado" {
			return ResultadoExecucao{}, erroConflito("servidor_desatualizado",
				fmt.Sprintf("servidor da Central não oferece confirmação atômica de despacho (CapacidadesDespacho: %v)", capErr),
				"atualize o orq servidor antes de atualizar os clientes/daemons (orq upgrade)")
		}
		return ResultadoExecucao{}, capErr
	}
	if !capDesp.ConfirmacaoAtomicaUS {
		return ResultadoExecucao{}, erroConflito("servidor_desatualizado",
			"servidor da Central não anuncia suporte à confirmação atômica de despacho (confirmacao_atomica_us=false)",
			"atualize o orq servidor antes de executar o despacho")
	}

	coordNome := ""
	if coord != nil {
		coordNome = coord.Nome
	}
	titular := strings.TrimSpace(opts.TitularExecucao)
	if titular == "" {
		titular = novoTitular(coordNome)
	}
	escopoContrato := ""
	if opts.Contrato.EscopoAutorizacao != nil {
		escopoContrato = opts.Contrato.EscopoAutorizacao.Escopo
	}

	var matriz central.MatrizVariantes
	if papel == "revisao" {
		alvo := central.AlvoVariantes{Rodada: opts.Rodada, PRURL: opts.PRURL, SHA: opts.SHA, VersaoEntrega: opts.VersaoEntrega}
		if opts.Ciclo != nil {
			alvo.Ciclo = *opts.Ciclo
		}
		var e error
		matriz, e = st.ConsultarValidacaoVariantes(ctx, coord, opts.US, alvo)
		if e != nil {
			return ResultadoExecucao{}, e
		}
		if b := matriz.Bloqueio(); b != nil {
			return ResultadoExecucao{}, erroConflito(b.Codigo, b.Causa, b.Recovery)
		}
		opts.PRURL = matriz.PRURL
		if len(matriz.Variantes) > 0 && ad.Forja == nil {
			return ResultadoExecucao{}, erroConflito("forja_indisponivel", "confira o SHA remoto antes da revisão", "")
		}
	}
	// 2. Reserva de capacidade idempotente + vínculo do contrato (despacho_controle).
	chaveRes := fmt.Sprintf("res:%d:%s:r%d:%s:t%d", opts.OndaID, opts.US.Chave(), opts.Rodada, papel, opts.Tentativa)
	if papel == "revisao" && opts.PRURL != "" {
		chaveRes += fmt.Sprintf(":c%d", matriz.Ciclo) + central.SufixoPR(papel, opts.PRURL)
	}
	// Uma recusa anterior encerrou a reserva definitivamente. Derive uma
	// chave estável para a próxima reserva sem alterar a anterior.
	if papel == "revisao" {
		hist, e := st.ListarReservas(ctx, central.FiltroReservas{OndaID: opts.OndaID, US: &opts.US, Classe: central.ClasseRevisor})
		if e != nil {
			return ResultadoExecucao{}, e
		}
		for _, r := range hist {
			if r.ChaveIdempotente == chaveRes && r.Estado == central.ReservaLiberada && r.PaneID == nil && r.MotivoFim != nil && (*r.MotivoFim == central.CodigoVariantes || *r.MotivoFim == central.CodigoPRJaAprovadaMesmoSHA) {
				chaveRes = fmt.Sprintf("res:repetir:%d:%s", r.ID, hashTexto(chaveRes))
			}
		}
	}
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
	recusar := func(e error) error {
		if mot := motivoRecusaRevisao(e); mot != "" && !reserva.Idempotente && reserva.PaneID == nil {
			var confirmado *central.PaneVerificado
			if _, us, err := st.LocalizarUS(ctx, coord, opts.US); err == nil && us.PaneID != nil && ad.Herdr != nil {
				// A criação da reserva tem precisão de segundos. A Store exige
				// observação real no segundo seguinte ou posterior.
				if criada, err := time.Parse(time.RFC3339, reserva.CriadaEm); err == nil {
					espera := time.Until(criada.Add(time.Second))
					if espera > 0 && espera <= time.Second {
						select {
						case <-ctx.Done():
							return e
						case <-time.After(espera):
						}
					}
				}
				if snap, err := ad.Herdr.Snapshot(ctx); err == nil {
					ausente := true
					for _, p := range snap.Panes {
						if p.ID == *us.PaneID {
							ausente = false
							break
						}
					}
					for _, ag := range snap.Agents {
						if ag.PaneID != *us.PaneID {
							continue
						}
						ausente = false
						est, e1 := ad.Herdr.EstadoAgente(ctx, ag.Name)
						filhos, e2 := ad.Herdr.FilhosAgente(ctx, ag.Name)
						if ok, _ := validarOciosidadeProdutor(est, filhos, ag.Name, ag.PaneID, ag.SessionID); ok && e1 == nil && e2 == nil {
							confirmado = &central.PaneVerificado{PaneID: ag.PaneID, Status: est.Estado, VerificadoEm: ad.agora().Format(time.RFC3339Nano)}
						}
						break
					}
					if ausente {
						confirmado = &central.PaneVerificado{PaneID: *us.PaneID, Status: "ausente", VerificadoEm: ad.agora().Format(time.RFC3339Nano)}
					}
				}
			}
			_, le := st.LiberarReserva(ctx, coord, central.PedidoLiberacao{ID: reserva.ID, Geracao: reserva.Geracao, Dono: reserva.Dono, Motivo: mot, PaneVerificado: confirmado})
			if le != nil {
				return fmt.Errorf("%w (reserva %d requer reconciliação: %v)", e, reserva.ID, le)
			}
		}
		return e
	}
	ctrl, err := st.RegistrarDespacho(ctx, coord, reserva.ID, opts.Contrato, central.AlvoDespacho{
		PRURL: opts.PRURL, VersaoEntrega: opts.VersaoEntrega,
		Projeto: opts.US.Projeto,
		US:      opts.US.Chave(),
		Papel:   papel,
		Rodada:  opts.Rodada,
		SHA:     opts.SHA,
	})
	if err != nil {
		return ResultadoExecucao{}, recusar(err)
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
		return ResultadoExecucao{}, recusar(err)
	}
	ex := iniciado.Execucao
	res := ResultadoExecucao{
		Execucao:       ex,
		Reaproveitada:  iniciado.Reaproveitada,
		EstadoFinal:    ex.Estado,
		ReservaID:      reserva.ID,
		ReservaGeracao: reserva.Geracao,
	}

	// Se já enviado ou concluído: retorno idempotente imediato sem mutar US nem tocar no Herdr
	// (US #180 P3 / R8: projeção de status e telemetria são commitadas atomicamente na mesma
	// transação de ConfirmarEnvioDespacho que promoveu para enviado).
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

	// Se caiu em em_envio ou está em entrega_incerta: no herdr-core (US #180 P2), com titular
	// autorizado e âncora durável, consulta o recibo da mesma operação e instância no receptor
	// SEM reenviar; promove para enviado (projetando US e telemetria atomicamente na mesma
	// transação de ConfirmarEnvioDespacho) somente com recibo válido, senão mantém entrega_incerta!
	if ex.Estado == central.DespachoEmEnvio || ex.Estado == central.DespachoEntregaIncerta {
		if hcAdInc, okHC := ad.Herdr.(*ExecHerdrCore); okHC && ex.TitularExecucao == titular && hcAdInc.Core != nil && strings.TrimSpace(hcAdInc.Core.DirEstado) != "" {
			if idHC, okID := lerIdentidadeHCConcluida(ctx, st, coord, titular, ex.ID); okID && idHC.TentativaID != "" {
				if reg, rerr := runtime.LerRegistroTentativa(hcAdInc.Core.DirEstado, idHC.TentativaID); rerr == nil && reg.InstanciaReceptorID == idHC.InstanciaReceptorID {
					chaveEnv := fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", ex.ID, ex.US, ex.Papel, ex.Rodada, ex.Tentativa)
					sock := runtime.CaminhoSocketReceptor(hcAdInc.Core.DirEstado, reg.InstanciaReceptorID)
					if recibos, cerr := runtime.ConsultarRecibosReceptorTentativa(ctx, sock, reg.InstanciaReceptorID, 0, reg.TentativaID, []string{chaveEnv}); cerr == nil {
						if rec, ok := recibos[chaveEnv]; ok && rec.Estado == runtime.EntregaEntregue && strings.TrimSpace(rec.ReciboID) != "" && strings.TrimSpace(rec.InstanciaID) == reg.InstanciaReceptorID {
							evid := "recibo:" + strings.TrimSpace(rec.ReciboID)
							atual, uerr := st.ConfirmarEnvioDespacho(ctx, coord, opts.US, central.PedidoConfirmacaoEnvioDespacho{
								ID:                 ex.ID,
								TitularExecucao:    titular,
								Resultado:          "reconciliado",
								Evidencia:          evid,
								SessaoObservada:    reg.TentativaID,
								ConfirmacaoAtomica: true,
							})
							if uerr == nil {
								res.Execucao = atual
								res.EstadoFinal = central.DespachoEnviado
								res.PromptEnviado = true
								res.Reconciliada = true
								res.Motivo = evid
								if atual.PaneID != nil {
									res.PaneID = *atual.PaneID
								} else {
									res.PaneID = reg.PaneID
								}
								res.SessaoID = reg.TentativaID
								return res, nil
							}
						}
					}
				}
			}
		}
		return res, erroConflito("entrega_incerta",
			fmt.Sprintf("despacho %d está em %s sem confirmação de entrega; nenhum reenvio foi feito", ex.ID, ex.Estado),
			"inspecione a saída do pane ou abra decisão vinculada ao despacho")
	}

	// B1: NUNCA adota o titular de outro processo concorrente!
	// Somente o titular original (ou o mesmo titular informado em retomada de falha_parcial) pode avançar.
	if ex.TitularExecucao != titular {
		return res, erroConflito("titular_divergente",
			fmt.Sprintf("despacho %d está sob titularidade de %q (chamada de %q recusada para evitar duplicação)", ex.ID, ex.TitularExecucao, titular),
			"aguarde o titular ativo concluir ou recupere com o titular autorizado")
	}
	titularAtivo := titular

	// B3 (R7): serializa toda a execução de uma mesma tentativa inclusive entre duas instâncias
	// do mesmo titular. Impede que uma segunda instância paralela observe e envie para uma sessão
	// substituta antes de a primeira persistir o vínculo inicial ou registrar a recusa.
	execLock := fmt.Sprintf("despacho:%d:execucao", ex.ID)
	_, errExecLock := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      execLock,
		Titular:    titularAtivo,
		DespachoID: &ex.ID,
	})
	if errExecLock != nil && eConflito(errExecLock, "efeito_incerto_pendente_reconciliacao") {
		// Só reconcilia o lock da tentativa após expiração porque os estados em_envio e
		// entrega_incerta já foram bloqueados acima; se a queda ocorreu durante a vinculação
		// inicial de sessão sem commit, o lock vinculo_sessao abaixo continua bloqueando.
		_, errExecLock = st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:       execLock,
			Titular:     titularAtivo,
			DespachoID:  &ex.ID,
			Reconciliar: true,
		})
	}
	if errExecLock != nil {
		return res, errExecLock
	}
	defer func() {
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      execLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
			Liberar:    true,
		})
	}()

	// 4. Etapa de worktree (preservando trabalho local existente e validando HEAD contra SHA alvo).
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
			// S1: se há SHA alvo esperado, o HEAD local do worktree precisa corresponder.
			if opts.SHA != "" && wtInfo.HeadSHA != "" && !strings.EqualFold(wtInfo.HeadSHA, opts.SHA) {
				mot := fmt.Sprintf("HEAD local do worktree (%s) diverge do SHA alvo (%s)", wtInfo.HeadSHA, opts.SHA)
				_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{Chave: efChave, Titular: titularAtivo, Estado: central.EfeitoIncerto})
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "worktree", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, erroConflito("sha_local_divergente", mot, "alinhe o worktree ao SHA alvo sem destruir trabalho local")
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
		} else if opts.SHA != "" && opts.WorktreeDir != "" {
			// S1: no replay, reconferir o HEAD atual do worktree antes de enviar, sem sobrescrever trabalho local!
			headAtual, _, herr := ad.Git.HeadAtual(ctx, opts.WorktreeDir)
			if herr != nil {
				mot := fmt.Sprintf("não foi possível reconferir HEAD local do worktree no replay: %v", herr)
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "worktree", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, erroConflito("sha_local_divergente", mot, "verifique o worktree antes de retomar o despacho")
			}
			if !strings.EqualFold(strings.TrimSpace(headAtual), opts.SHA) {
				mot := fmt.Sprintf("HEAD local do worktree (%s) diverge do SHA alvo (%s) na retomada", headAtual, opts.SHA)
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "worktree", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, erroConflito("sha_local_divergente", mot, "alinhe o worktree ao SHA alvo sem destruir trabalho local")
			}
		}
	}

	// 5. Etapa de pacote e recursos.json (S1: mutex efêmero por US, liberado ao final para não suprimir o 2º papel!).
	if opts.RaizesLimpeza.Trabalho != "" && opts.RaizesLimpeza.Tmp != "" {
		recLock := fmt.Sprintf("recursos-lock:%s", opts.US.Chave())
		_, lerr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      recLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
			US:         &usCopy,
		})
		if lerr != nil {
			return res, lerr
		}
		liberarRec := func() {
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave: recLock, Titular: titularAtivo, DespachoID: &ex.ID, US: &usCopy, Liberar: true,
			})
		}
		_ = os.MkdirAll(opts.RaizesLimpeza.PastaTrabalho(opts.US), 0o755)
		_ = os.MkdirAll(opts.RaizesLimpeza.PastaTmp(opts.US), 0o755)
		if opts.PacoteCaminho != "" && opts.PacoteConteudo != "" {
			if existing, statErr := os.ReadFile(opts.PacoteCaminho); statErr == nil {
				if hashTexto(string(existing)) != pacoteHash {
					liberarRec()
					return res, erroConflito("pacote_divergente",
						fmt.Sprintf("pacote existente em %q diverge do conteúdo esperado", opts.PacoteCaminho),
						"verifique o pacote da rodada antes de sobrescrever")
				}
			} else if errors.Is(statErr, os.ErrNotExist) {
				if werr := gravarArquivoAtomico(opts.PacoteCaminho, []byte(opts.PacoteConteudo)); werr != nil {
					liberarRec()
					return res, werr
				}
			} else {
				liberarRec()
				return res, statErr
			}
		}
		var repoNovo *limpeza.Repo
		if opts.RepoDir != "" && opts.WorktreeDir != "" && opts.Branch != "" {
			repoNovo = &limpeza.Repo{Repo: opts.RepoDir, Worktree: opts.WorktreeDir, Branch: opts.Branch}
		}
		if gerr := atualizarRecursosPreservando(opts.RaizesLimpeza, opts.US, repoNovo, opts.AgenteNome, "", ""); gerr != nil {
			liberarRec()
			return res, gerr
		}
		liberarRec()
	}

	// 6. Preparação de tab e pane sem foco no workspace real (S1/B8: mutex efêmero serializando a aba + reconciliação)
	// e separação estrita entre painel esperado e sessão observada com vínculo controlado na Store (B3 R8).
	workspaceEsperado := strings.TrimSpace(opts.WorkspaceID)
	agenteNome := strings.TrimSpace(opts.AgenteNome)
	if agenteNome == "" && ex.AgenteNome != nil {
		agenteNome = *ex.AgenteNome
	}
	// B3 (R8): valida integridade dos vínculos persistidos na execução e na reserva antes de observar o Herdr.
	for _, campo := range []struct {
		nome string
		val  *string
	}{
		{"workspace_id", ex.WorkspaceID},
		{"tab_id", ex.TabID},
		{"pane_id", ex.PaneID},
		{"agente_nome", ex.AgenteNome},
		{"sessao_id", ex.SessaoID},
	} {
		if campo.val != nil && (strings.TrimSpace(*campo.val) == "" || *campo.val != strings.TrimSpace(*campo.val)) {
			return res, erroConflito("destino_inconsistente",
				fmt.Sprintf("despacho %d possui %s inválido persistido (%q); adoção automática bloqueada", ex.ID, campo.nome, *campo.val),
				"reconcilie o estado inconsistente ou abra nova tentativa")
		}
	}
	if reserva.PaneID != nil && *reserva.PaneID != "" && ex.PaneID != nil && *ex.PaneID != "" && *reserva.PaneID != *ex.PaneID {
		return res, erroConflito("destino_inconsistente",
			fmt.Sprintf("reserva %d está vinculada ao pane %q, mas despacho %d está vinculado ao pane %q", reserva.ID, *reserva.PaneID, ex.ID, *ex.PaneID),
			"reconcilie a contradição de pane ou abra nova tentativa")
	}
	if ex.WorkspaceID != nil && *ex.WorkspaceID != "" && workspaceEsperado != *ex.WorkspaceID {
		return res, erroConflito("workspace_divergente",
			fmt.Sprintf("despacho %d está vinculado ao workspace %q, recebido %q", ex.ID, *ex.WorkspaceID, workspaceEsperado),
			"use o workspace vinculado à tentativa ou abra nova tentativa")
	}
	if ex.AgenteNome != nil && *ex.AgenteNome != "" && agenteNome != *ex.AgenteNome {
		return res, erroConflito("agente_divergente",
			fmt.Sprintf("despacho %d está vinculado ao agente %q, recebido %q", ex.ID, *ex.AgenteNome, agenteNome),
			"use o agente vinculado à tentativa ou abra nova tentativa")
	}

	paneEsperado := ""
	if ex.PaneID != nil {
		paneEsperado = *ex.PaneID
	} else if reserva.PaneID != nil && *reserva.PaneID != "" {
		paneEsperado = *reserva.PaneID
	}
	sessaoVinculada := ""
	if ex.SessaoID != nil {
		sessaoVinculada = *ex.SessaoID
	}

	// B3 (R7/R8): quando a tentativa ainda não possui vínculo de sessão persistido na Store, abre
	// o lock write-ahead (vinculo_sessao) ANTES de observar o Herdr. Efeito vinculo_sessao já
	// concluído sem ex.SessaoID indica estado inconsistente e bloqueia adoção automática de outra
	// sessão. Falha antes do commit mantém vinculo_sessao incerto/em andamento; perda da resposta
	// após commit já encontra ex.SessaoID preenchido na releitura da Store.
	vinculoLock := fmt.Sprintf("despacho:%d:vinculo_sessao", ex.ID)
	segurandoVinculoLock := false
	if sessaoVinculada == "" {
		lkVinc, vErr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      vinculoLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
		})
		if vErr != nil {
			return res, erroConflito("vinculo_sessao_incerto",
				fmt.Sprintf("vinculação inicial de sessão do despacho %d não foi confirmada na Store (%v); envio bloqueado", ex.ID, vErr),
				"reconcilie a sessão real do agente ou abra nova tentativa explícita")
		}
		if lkVinc.JaConcluido {
			return res, erroConflito("vinculo_sessao_inconsistente",
				fmt.Sprintf("efeito %q está concluído sem sessão vinculada no despacho %d; adoção automática bloqueada", vinculoLock, ex.ID),
				"reconcilie o estado inconsistente ou abra nova tentativa explícita")
		}
		segurandoVinculoLock = true
	}
	liberarVinculoSemObservacao := func() {
		if !segurandoVinculoLock {
			return
		}
		segurandoVinculoLock = false
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      vinculoLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
			Liberar:    true,
		})
	}
	// B3 (R8): a recusa por identidade divergente grava apenas diagnóstico (falha_parcial + motivo)
	// sem alterar campos de destino na Store.
	recusarIdentidade := func(codigo, mot, rec string) (ResultadoExecucao, error) {
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito(codigo, mot, rec)
	}
	persistirVinculoPane := func(tabVinc, paneVinc string) error {
		if paneVinc == "" {
			return nil
		}
		wsCopy := workspaceEsperado
		pCopy := paneVinc
		ped := central.PedidoVinculoDestinoDespacho{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "vinculo_pane", WorkspaceID: &wsCopy, PaneID: &pCopy,
		}
		if tabVinc != "" {
			tCopy := tabVinc
			ped.TabID = &tCopy
		}
		if agenteNome != "" {
			agCopy := agenteNome
			ped.AgenteNome = &agCopy
		}
		exVinc, uerr := st.VincularDestinoDespacho(ctx, coord, opts.US, ped)
		if uerr != nil {
			return uerr
		}
		ex = exVinc
		if ex.PaneID != nil && *ex.PaneID != "" {
			paneEsperado = *ex.PaneID
		}
		return nil
	}
	persistirVinculoSessao := func(tabVinc, paneVinc, sessVinc string) error {
		if !segurandoVinculoLock {
			return nil
		}
		wsCopy := workspaceEsperado
		pCopy := paneVinc
		sCopy := sessVinc
		ped := central.PedidoVinculoDestinoDespacho{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "vinculo_sessao", WorkspaceID: &wsCopy, PaneID: &pCopy, SessaoID: &sCopy,
		}
		if tabVinc != "" {
			tCopy := tabVinc
			ped.TabID = &tCopy
		}
		if agenteNome != "" {
			agCopy := agenteNome
			ped.AgenteNome = &agCopy
		}
		exVinc, uerr := st.VincularDestinoDespacho(ctx, coord, opts.US, ped)
		if uerr != nil {
			// Falha de persistência sem prova do commit: mantém vinculo_sessao incerto (nunca libera).
			// Se o commit ocorreu e só a resposta se perdeu, a releitura da Store na retomada já
			// encontrará ex.SessaoID preenchido e recuperará o destino original com segurança.
			segurandoVinculoLock = false
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave:      vinculoLock,
				Titular:    titularAtivo,
				DespachoID: &ex.ID,
				Estado:     central.EfeitoIncerto,
			})
			return erroConflito("vinculo_sessao_nao_persistido",
				fmt.Sprintf("falha ao persistir vínculo inicial da sessão %q do agente %q antes do envio: %v", sCopy, agenteNome, uerr),
				"confira o vínculo na Store antes de retomar ou abra nova tentativa")
		}
		ex = exVinc
		if ex.PaneID != nil && *ex.PaneID != "" {
			paneEsperado = *ex.PaneID
		}
		if ex.SessaoID != nil && *ex.SessaoID != "" {
			sessaoVinculada = *ex.SessaoID
		}
		segurandoVinculoLock = false
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      vinculoLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
			Estado:     central.EfeitoConcluido,
		})
		return nil
	}

	abaLock := fmt.Sprintf("aba-lock:%d:%s:%d", ex.MaquinaID, workspaceEsperado, ex.OndaID)
	_, lerr := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      abaLock,
		Titular:    titularAtivo,
		DespachoID: &ex.ID,
		OndaID:     ex.OndaID,
	})
	if lerr != nil && eConflito(lerr, "efeito_incerto_pendente_reconciliacao") {
		// B8: reconcilia observando o snapshot real do Herdr antes de reassumir a criação da aba!
		if _, serr := ad.Herdr.Snapshot(ctx); serr != nil {
			liberarVinculoSemObservacao()
			return res, serr
		}
		_, lerr = st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:       abaLock,
			Titular:     titularAtivo,
			DespachoID:  &ex.ID,
			OndaID:      ex.OndaID,
			Reconciliar: true,
		})
	}
	if lerr != nil {
		liberarVinculoSemObservacao()
		return res, lerr
	}
	liberarAba := func(incerto bool) {
		if incerto {
			_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
				Chave: abaLock, Titular: titularAtivo, DespachoID: &ex.ID, OndaID: ex.OndaID, Estado: central.EfeitoIncerto,
			})
			return
		}
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave: abaLock, Titular: titularAtivo, DespachoID: &ex.ID, OndaID: ex.OndaID, Liberar: true,
		})
	}

	// US #180 P2: no herdr-core, fixa identidade aleatória única por lançamento lógico em um
	// efeito imutável na Central (despacho:<id>:identidade_hc) ANTES do Snapshot e de qualquer
	// efeito externo, e deriva a missão exclusivamente dos dados persistidos (sem sobrescrita
	// por LabelsBase).
	kindEsperado := kindDoHarness(opts.Contrato.Escolhido.Harness)
	hcAd, ehHerdrCore := ad.Herdr.(*ExecHerdrCore)
	if ehHerdrCore {
		instPre := ""
		if hcAd.Vinculo != nil {
			candInst := strings.TrimSpace(hcAd.Vinculo.InstanciaReceptorID)
			// C6 R10: nunca semear um despacho novo com vínculo residual de outra tentativa.
			// Só aceita instPre pré-existente quando o despacho já possui vínculo ou quando
			// não há rastro de tentativa/pane alheio no adaptador.
			contaminado := false
			if hcAd.ultimoTerminal != nil {
				tTent := strings.TrimSpace(hcAd.ultimoTerminal.Labels["orq.tentativa_id"])
				if ex.SessaoID == nil || strings.TrimSpace(*ex.SessaoID) == "" || (tTent != "" && tTent != strings.TrimSpace(*ex.SessaoID)) {
					contaminado = true
				}
			}
			if paneEsperado != "" && strings.TrimSpace(hcAd.Vinculo.PaneID) != "" && strings.TrimSpace(hcAd.Vinculo.PaneID) != strings.TrimSpace(paneEsperado) {
				contaminado = true
			}
			if !contaminado && (ex.PaneID != nil || ex.SessaoID != nil || (hcAd.ultimoTerminal == nil && strings.TrimSpace(hcAd.Vinculo.PaneID) == "")) {
				instPre = candInst
			} else if contaminado {
				hcAd.Vinculo = nil
				hcAd.ultimoTerminal = nil
				hcAd.idInicializacaoReceptor = ""
			}
		}
		idHC, errID := garantirIdentidadeHCImutavel(ctx, st, coord, titularAtivo, ex, opts.Rodada, opts.Tentativa, workspaceEsperado, instPre)
		if errID != nil {
			liberarAba(false)
			liberarVinculoSemObservacao()
			return res, errID
		}
		ondaStr := fmt.Sprintf("%d", ex.OndaID)
		rodadaStr := fmt.Sprintf("%d", ex.Rodada)
		hcAd.LabelsBase = map[string]string{
			"orq.tentativa_id": idHC.TentativaID,
			"orq.onda":         ondaStr,
			"orq.us":           ex.US,
			"orq.papel":        ex.Papel,
			"orq.rodada":       rodadaStr,
		}
		hcAd.ChaveEnvio = fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", ex.ID, ex.US, ex.Papel, ex.Rodada, ex.Tentativa)
		hcAd.Missao = &IdentidadeMissaoHC{
			TentativaID:         idHC.TentativaID,
			InstanciaReceptorID: idHC.InstanciaReceptorID,
			CoreID:              strings.TrimSpace(workspaceEsperado),
			OndaID:              ondaStr,
			US:                  ex.US,
			Papel:               ex.Papel,
			Rodada:              rodadaStr,
			Agente:              strings.TrimSpace(agenteNome),
			Harness:             strings.TrimSpace(kindEsperado),
			WorktreeDir:         strings.TrimSpace(opts.WorktreeDir),
			PaneID:              strings.TrimSpace(paneEsperado),
		}
	}

	snap, serr := ad.Herdr.Snapshot(ctx)
	if serr != nil {
		liberarAba(true)
		liberarVinculoSemObservacao()
		return res, serr
	}

	// B3 / US #180 R3: na reutilização de agente existente, o herdr-core centraliza a detecção
	// de conflitos parciais (orq.agente, nome de exibição, tentativa, pane prévio) e a validação
	// integral da missão em AvaliarRetomadaMissao ANTES de persistir pane/sessão ou lançar.
	paneCWD := map[string]string{}
	for _, p := range snap.Panes {
		paneCWD[p.ID] = p.CWD
	}
	agenteVivo := false
	tabEsperada := ""
	sessaoSnapshot := ""

	if ehHerdrCore {
		cand, errRet := hcAd.AvaliarRetomadaMissao(ctx)
		if errRet != nil {
			liberarAba(false)
			liberarVinculoSemObservacao()
			var errId *ErroIdentidadeMissao
			if errors.As(errRet, &errId) {
				switch errId.Codigo {
				case "harness_divergente", "cwd_divergente", "agente_ocupado":
					return res, erroConflito(errId.Codigo, errId.Causa, "")
				default:
					return recusarIdentidade(errId.Codigo, errId.Causa,
						"verifique a identidade completa da missão (agente, tentativa, onda, US, papel, harness e receptor) antes de retomar")
				}
			}
			return res, errRet
		}
		if cand != nil {
			paneEsperado = cand.Address
			sessaoSnapshot = strings.TrimSpace(cand.Labels["orq.tentativa_id"])
			hcAd.Missao.PaneID = cand.Address
			agenteVivo = true
		} else {
			// US #180 R5 (retomada_historico): sem candidato vivo, verifica duravelmente na Central
			// se já houve início anterior (pane/sessão persistidos OU permissão de lançamento já
			// consumida). Em caso positivo, retém sem relançar mesmo que o registro local tenha sido perdido.
			if paneEsperado != "" || sessaoVinculada != "" || lancamentoHCJaIniciado(ctx, st, coord, titularAtivo, ex.ID) {
				liberarAba(false)
				liberarVinculoSemObservacao()
				return recusarIdentidade("destino_invalido",
					fmt.Sprintf("lançamento do despacho %d já foi iniciado anteriormente na Central, mas nenhum worker vivo correspondente foi encontrado (retido sem relançar)", ex.ID),
					"inspecione o terminal/registro local da tentativa ou abra nova tentativa")
			}
		}
	} else {
		for _, ag := range snap.Agents {
			if ag.Name == agenteNome && ag.WorkspaceID == workspaceEsperado {
				if ag.Kind != "" && kindDoHarness(ag.Kind) != kindEsperado {
					liberarAba(false)
					liberarVinculoSemObservacao()
					return res, erroConflito("harness_divergente",
						fmt.Sprintf("agente %q já existe com harness %q, esperado %q", agenteNome, ag.Kind, kindEsperado), "")
				}
				if opts.WorktreeDir != "" && paneCWD[ag.PaneID] != "" && filepath.Clean(paneCWD[ag.PaneID]) != filepath.Clean(opts.WorktreeDir) {
					liberarAba(false)
					liberarVinculoSemObservacao()
					return res, erroConflito("cwd_divergente",
						fmt.Sprintf("pane %q do agente %q está em %q, esperado %q", ag.PaneID, agenteNome, paneCWD[ag.PaneID], opts.WorktreeDir), "")
				}
				if ag.Status == "working" || ag.Status == "blocked" {
					liberarAba(false)
					liberarVinculoSemObservacao()
					return res, erroConflito("agente_ocupado",
						fmt.Sprintf("agente %q já está %s no pane %s", agenteNome, ag.Status, ag.PaneID), "")
				}
				if strings.TrimSpace(ag.PaneID) == "" || ag.PaneID != strings.TrimSpace(ag.PaneID) {
					liberarAba(false)
					liberarVinculoSemObservacao()
					return recusarIdentidade("pane_divergente",
						fmt.Sprintf("snapshot trouxe pane inválido %q para o agente %q", ag.PaneID, agenteNome),
						"confira o pane real do agente antes de enviar")
				}
				if paneEsperado != "" && ag.PaneID != paneEsperado {
					liberarAba(false)
					liberarVinculoSemObservacao()
					return recusarIdentidade("pane_divergente",
						fmt.Sprintf("pane do agente %q mudou de %q (vínculo da tentativa) para %q na retomada", agenteNome, paneEsperado, ag.PaneID),
						"reconcilie o pane real ou abra nova tentativa antes de enviar")
				}
				paneEsperado = ag.PaneID
				sessaoSnapshot = ag.SessionID
				agenteVivo = true
				break
			}
		}
	}

	if paneEsperado == "" {
		tabLabel := opts.OndaNome + "-workers"
		if opts.OndaNome == "" {
			tabLabel = fmt.Sprintf("onda-%d-workers", ex.OndaID)
		}
		var tabID, paneExistenteNaTab string
		for _, tb := range snap.Tabs {
			if tb.WorkspaceID == workspaceEsperado && tb.Label == tabLabel {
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
		envPane := map[string]string{
			"AI_MEMORY_SESSION_ORIGIN": "automation",
			"AI_MEMORY_AUTO_HANDOFF":   "off",
		}
		if opts.RaizesLimpeza.Tmp != "" {
			envPane["TMPDIR"] = opts.RaizesLimpeza.PastaTmp(opts.US)
		}
		if strings.TrimSpace(opts.GlabConfigDir) != "" {
			envPane["GLAB_CONFIG_DIR"] = strings.TrimSpace(opts.GlabConfigDir)
		}
		if paneExistenteNaTab == "" {
			var cerr error
			tabID, paneEsperado, cerr = ad.Herdr.CriarTab(ctx, workspaceEsperado, opts.WorktreeDir, tabLabel, envPane)
			if cerr != nil {
				liberarAba(true)
				liberarVinculoSemObservacao()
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
			paneEsperado, perr = ad.Herdr.DividirPane(ctx, paneExistenteNaTab, dir, opts.WorktreeDir, envPane)
			if perr != nil {
				liberarAba(true)
				liberarVinculoSemObservacao()
				mot := perr.Error()
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "dividir_pane", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, perr
			}
		}
		if opts.PaneRotulo != "" {
			_ = ad.Herdr.RenomearPane(ctx, paneEsperado, opts.PaneRotulo)
		}
		tabEsperada = tabID
	}
	liberarAba(false)

	// B3 (R8): valida sessão do snapshot contra o vínculo já persistido antes de qualquer outra ação.
	if agenteVivo && sessaoSnapshot != "" {
		if strings.TrimSpace(sessaoSnapshot) == "" || sessaoSnapshot != strings.TrimSpace(sessaoSnapshot) {
			liberarVinculoSemObservacao()
			return recusarIdentidade("destino_invalido",
				fmt.Sprintf("snapshot trouxe sessão inválida %q para o agente %q", sessaoSnapshot, agenteNome),
				"confira a sessão real do agente antes de enviar")
		}
		if sessaoVinculada != "" && sessaoSnapshot != sessaoVinculada {
			return recusarIdentidade("sessao_alterada",
				fmt.Sprintf("sessão do agente %q mudou de %q para %q na retomada", agenteNome, sessaoVinculada, sessaoSnapshot),
				"reconcilie a troca de sessão ou abra nova tentativa antes de enviar")
		}
	}

	// B3 (R8/R9): fixa o vínculo controlado na Store ANTES de RenovarReserva e de StartAgente/EstadoAgente.
	// Se o snapshot válido já identificou A no painel esperado, preserva (painel esperado + A) antes
	// de qualquer chamada subsequente para que falhas em RenovarReserva (antes da escrita ou após o
	// commit) nunca liberem o lock nem permitam adoção de sessão substituta na retomada.
	// Caso ainda não haja sessão no snapshot, fixa somente o painel esperado (sem sessão) e mantém a
	// restrição até observar a primeira sessão válida nesse mesmo painel esperado.
	// B3 (R4): no herdr-core o Endereço devolvido por CriarTab é apenas marcador sintético
	// ("headless:<core>"). Nunca persiste nem renova o marcador sintético: o endereço real
	// (ex.: "t1") só existe depois de StartAgente e será adotado uma única vez lá.
	paneSintetico := strings.HasPrefix(paneEsperado, "headless")
	adiarVinculoPane := !agenteVivo && (paneSintetico || ehHerdrCore)
	if adiarVinculoPane {
		// aguarda StartAgente para persistir o pane real
	} else if agenteVivo && sessaoSnapshot != "" && segurandoVinculoLock {
		if perr := persistirVinculoSessao(tabEsperada, paneEsperado, sessaoSnapshot); perr != nil {
			return res, perr
		}
	} else if paneEsperado != "" {
		if perr := persistirVinculoPane(tabEsperada, paneEsperado); perr != nil {
			liberarVinculoSemObservacao()
			return res, perr
		}
	}

	// Fixa o painel esperado na reserva via RenovarReserva (mantendo fencing).
	// Quando a sessão do snapshot já foi vinculada acima, segurandoVinculoLock já é false e
	// liberarVinculoSemObservacao() não altera o lock concluído nem apaga o vínculo gravado.
	if paneEsperado != "" && !adiarVinculoPane {
		if _, rerr := st.RenovarReserva(ctx, coord, central.PedidoRenovacao{
			ID:      reserva.ID,
			Dono:    coordNome,
			Geracao: reserva.Geracao,
			PaneID:  &paneEsperado,
			TTLMS:   opts.TTLReserva.Milliseconds(),
		}); rerr != nil {
			liberarVinculoSemObservacao()
			return res, rerr
		}
	}

	// 7. Inicia o agente via herdr-workers.sh start (ou terminal.run headless no herdr-core) se ainda não está vivo.
	if hcAd, okHC := ad.Herdr.(*ExecHerdrCore); okHC {
		if hcAd.LabelsBase == nil {
			hcAd.LabelsBase = map[string]string{}
		}
		if hcAd.LabelsBase["orq.tentativa_id"] == "" {
			hcAd.LabelsBase["orq.tentativa_id"] = fmt.Sprintf("desp-%d-r%d-t%d", ex.ID, opts.Rodada, opts.Tentativa)
		}
		if hcAd.LabelsBase["orq.onda"] == "" && opts.OndaID > 0 {
			hcAd.LabelsBase["orq.onda"] = fmt.Sprintf("%d", opts.OndaID)
		}
		if hcAd.LabelsBase["orq.us"] == "" && opts.US.Chave() != "" {
			hcAd.LabelsBase["orq.us"] = opts.US.Chave()
		}
		if hcAd.LabelsBase["orq.papel"] == "" && opts.Papel != "" {
			hcAd.LabelsBase["orq.papel"] = opts.Papel
		}
		if hcAd.LabelsBase["orq.rodada"] == "" && opts.Rodada > 0 {
			hcAd.LabelsBase["orq.rodada"] = fmt.Sprintf("%d", opts.Rodada)
		}
		if hcAd.ChaveEnvio == "" {
			hcAd.ChaveEnvio = fmt.Sprintf("despacho:%d:%s:%s:r%d:t%d", ex.ID, opts.US.Chave(), opts.Papel, opts.Rodada, opts.Tentativa)
		}
	}
	if !agenteVivo && paneEsperado != "" && agenteNome != "" {
		if ehHerdrCore {
			// US #180 R5: consome duravelmente na Central a única permissão inicial de lançamento
			// ANTES de chamar StartAgente (terminal.run). Se já foi consumida (concorrência ou
			// retomada após perda do registro local), recusa sem relançar!
			if errPerm := consumirPermissaoLancamentoHC(ctx, st, coord, titularAtivo, ex.ID, hcAd.Missao); errPerm != nil {
				liberarVinculoSemObservacao()
				return recusarIdentidade("destino_invalido", errPerm.Error(),
					"o lançamento inicial desta tentativa já foi consumido; reconcilie o worker existente ou abra nova tentativa")
			}
		}
		stRes, stErr := ad.Herdr.StartAgente(ctx, kindEsperado, agenteNome, paneEsperado, opts.ArgsAgente)
		if stErr != nil || stRes.Sinal == "falhou" || stRes.Sinal == "uso" {
			liberarVinculoSemObservacao()
			mot := fmt.Sprintf("herdr-workers.sh start falhou: %s (%v)", stRes.Resumo, stErr)
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "start_agente", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
			})
			return res, erroConflito("start_agente_falhou", mot, "verifique o pane e tente novamente")
		}
		// B3 (R4): no herdr-core, adota e persiste o endereço real (ex.: t1) retornado por StartAgente
		// em vez de manter o marcador sintético "headless:...". Persiste/renova UMA única vez já com o
		// endereço real (zero pane_divergente) e mantém o vínculo do receptor real da tentativa.
		if ehHerdrCore || paneSintetico {
			realPane := ""
			if len(stRes.Resultados) > 0 {
				realPane = strings.TrimSpace(stRes.Resultados[0].Pane)
			}
			if realPane == "" || strings.HasPrefix(realPane, "headless") {
				if hcAd, ok := ad.Herdr.(*ExecHerdrCore); ok && hcAd.Vinculo != nil {
					if p := strings.TrimSpace(hcAd.Vinculo.PaneID); p != "" && !strings.HasPrefix(p, "headless") {
						realPane = p
					}
				}
			}
			if realPane == "" || strings.HasPrefix(realPane, "headless") {
				liberarVinculoSemObservacao()
				mot := fmt.Sprintf("StartAgente não retornou endereço real de pane para herdr-core (obtido %q)", realPane)
				_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
					ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
					EtapaAtual: "start_agente", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
				})
				return res, erroConflito("start_agente_sem_pane", mot, "verifique o terminal real no Herdr Desktop")
			}
			paneEsperado = realPane
			if hcAd != nil && hcAd.Missao != nil {
				hcAd.Missao.PaneID = realPane
			}
			if perr := persistirVinculoPane(tabEsperada, paneEsperado); perr != nil {
				liberarVinculoSemObservacao()
				return res, perr
			}
			if _, rerr := st.RenovarReserva(ctx, coord, central.PedidoRenovacao{
				ID:      reserva.ID,
				Dono:    coordNome,
				Geracao: reserva.Geracao,
				PaneID:  &paneEsperado,
				TTLMS:   opts.TTLReserva.Milliseconds(),
			}); rerr != nil {
				liberarVinculoSemObservacao()
				return res, rerr
			}
		}
	}

	// 8. Lê estado/sessão real, filhos em background e texto visível do pane para conferir identidade e modelo (B3/B6).
	estAg, eerr := ad.Herdr.EstadoAgente(ctx, agenteNome)
	if eerr != nil || estAg.Estado == "sumiu" || estAg.Estado == "erro" {
		liberarVinculoSemObservacao()
		return res, erroConflito("agente_indisponivel", fmt.Sprintf("agente %q indisponível após start (%s)", agenteNome, estAg.Estado), "")
	}
	if estAg.Agente != "" && estAg.Agente != agenteNome {
		liberarVinculoSemObservacao()
		return recusarIdentidade("agente_divergente",
			fmt.Sprintf("estado retornou agente %q, esperado %q", estAg.Agente, agenteNome),
			"confira a identidade do agente antes de enviar")
	}
	if estAg.Estado == "working" || estAg.Estado == "blocked" {
		liberarVinculoSemObservacao()
		return res, erroConflito("agente_ocupado", fmt.Sprintf("agente %q está %s antes do envio", agenteNome, estAg.Estado), "")
	}
	// B3 (R8): valida o painel observado contra o painel esperado ANTES de persistir qualquer sessão.
	// Uma leitura de outro painel só produz diagnóstico (falha_parcial); nunca substitui o painel
	// esperado nem fornece sua sessão, e permite nova leitura do painel esperado quando rejeitada
	// antes da persistência.
	if paneEsperado != "" && estAg.Pane != "" && estAg.Pane != paneEsperado {
		liberarVinculoSemObservacao()
		return recusarIdentidade("pane_divergente",
			fmt.Sprintf("pane do agente %q mudou de %q para %q antes do envio", agenteNome, paneEsperado, estAg.Pane),
			"reconcilie o pane real antes de enviar")
	}
	if paneEsperado != "" && estAg.Pane == "" && segurandoVinculoLock {
		liberarVinculoSemObservacao()
		return recusarIdentidade("pane_nao_confirmado",
			fmt.Sprintf("leitura de estado do agente %q omitiu o pane esperado %q antes de vincular sessão", agenteNome, paneEsperado),
			"confira o pane real do agente antes de enviar")
	}
	// B3 (R5/R8): valida a sessão observada contra o vínculo durável e contra o snapshot antes de prosseguir.
	if sessaoVinculada != "" {
		if strings.TrimSpace(estAg.Sessao) == "" {
			return recusarIdentidade("sessao_nao_confirmada",
				fmt.Sprintf("sessão do agente %q não foi observada na retomada (vínculo %q)", agenteNome, sessaoVinculada),
				"confira a sessão do agente antes de enviar")
		}
		if estAg.Sessao != sessaoVinculada {
			return recusarIdentidade("sessao_alterada",
				fmt.Sprintf("sessão do agente %q mudou de %q para %q na retomada", agenteNome, sessaoVinculada, estAg.Sessao),
				"reconcilie a troca de sessão ou abra nova tentativa antes de enviar")
		}
	}
	if sessaoSnapshot != "" && estAg.Sessao != "" && estAg.Sessao != sessaoSnapshot {
		return recusarIdentidade("sessao_alterada",
			fmt.Sprintf("sessão do agente %q no pane %q mudou de %q para %q antes do envio", agenteNome, paneEsperado, sessaoSnapshot, estAg.Sessao),
			"reconcilie a troca de sessão antes de enviar")
	}
	// B3 (R8): se ainda não havia sessão vinculada, admite a primeira sessão não vazia SOMENTE no
	// painel esperado já validado e com representação exata, persistindo-a via VincularDestinoDespacho.
	if segurandoVinculoLock {
		if strings.TrimSpace(estAg.Sessao) == "" {
			liberarVinculoSemObservacao()
		} else if estAg.Sessao != strings.TrimSpace(estAg.Sessao) {
			liberarVinculoSemObservacao()
			return recusarIdentidade("destino_invalido",
				fmt.Sprintf("estado retornou sessão com espaços inválidos %q para o agente %q", estAg.Sessao, agenteNome),
				"confira a sessão real do agente antes de enviar")
		} else {
			if perr := persistirVinculoSessao(tabEsperada, paneEsperado, estAg.Sessao); perr != nil {
				return res, perr
			}
		}
	}
	paneID := paneEsperado
	sessaoID := sessaoVinculada
	if sessaoID == "" && estAg.Sessao != "" {
		sessaoID = estAg.Sessao
	}
	// B6: filhos devem pertencer ao MESMO agente e MESMO pane antes do envio!
	if filhos, ferr := ad.Herdr.FilhosAgente(ctx, agenteNome); ferr != nil || filhos.Sinal == "erro" || (filhos.Sinal != "" && filhos.Sinal != "sem_filhos" && filhos.Sinal != "com_filhos") {
		return res, erroConflito("filhos_indeterminados", fmt.Sprintf("não foi possível verificar processos filhos de %q (sinal=%q): %v", agenteNome, filhos.Sinal, ferr), "")
	} else if len(filhos.Filhos) > 0 || filhos.Sinal == "com_filhos" {
		return res, erroConflito("agente_com_filhos_ativos", fmt.Sprintf("agente %q tem %d processo(s) filho(s) ativo(s) antes do envio", agenteNome, len(filhos.Filhos)), "")
	} else if (filhos.Agente != "" && filhos.Agente != agenteNome) || (filhos.Pane != "" && paneID != "" && filhos.Pane != paneID) {
		return res, erroConflito("filhos_pane_divergente", fmt.Sprintf("leitura de filhos veio de agente=%q pane=%q, esperado agente=%q pane=%q", filhos.Agente, filhos.Pane, agenteNome, paneID), "")
	}

	vis, verr := ad.Herdr.LerPaneVisivel(ctx, agenteNome)
	if verr == nil {
		if deg, motDeg := DetectarModeloDegradadoNoPane(vis); deg {
			_, _ = st.RegistrarConferenciaDespacho(ctx, coord, reserva.ID, opts.Contrato, central.IdentidadeObservada{
				PaneID:  paneID,
				Harness: opts.Contrato.Escolhido.Harness,
				Modelo:  "gpt-6-luna",
			})
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
				MotivoErro: &motDeg,
			})
			return res, erroConflito("modelo_divergente", motDeg, "feche o menu ou relance no modelo do contrato")
		}
	}

	// B3 / C7 R11: NUNCA copia modelo nem esforço do contrato, NUNCA aceita por prefixo e
	// SEMPRE extrai a região ativa do pane para recusar formato inválido, ambiguidade ou contradição!
	modFlag := strings.TrimSpace(opts.ModeloObservado)
	esfFlag := strings.TrimSpace(opts.EsforcoObservado)
	obsPane := ObservacaoModeloPane{Estado: ObsModeloAusente}
	if verr == nil {
		obsPane = ExtrairObservacaoDoPane(vis, OpcoesObservacaoPane{
			Harness:     opts.Contrato.Escolhido.Harness,
			CatalogoAgy: opts.CatalogoAgy,
			VersaoAgy:   opts.VersaoAgy,
		})
	}
	// Uma flag nunca apaga observação inválida ou ambígua na região ativa do pane.
	if obsPane.Estado == ObsModeloAmbigua {
		mot := obsPane.Motivo
		if mot == "" {
			mot = "observação de modelo ambígua na região ativa do pane"
		}
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito("modelo_ambiguo", mot, "feche o pane ambíguo ou confirme o estado ativo antes de enviar")
	}
	if obsPane.Estado == ObsModeloInvalida {
		mot := obsPane.Motivo
		if mot == "" {
			mot = "formato de modelo inválido ou truncado na região ativa do pane"
		}
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito("modelo_invalido", mot, "aguarde o rodapé íntegro ou relance o agente antes de enviar")
	}

	modPane := strings.TrimSpace(obsPane.Modelo)
	esfPane := strings.TrimSpace(obsPane.Esforco)
	if modFlag != "" && modPane != "" && !strings.EqualFold(modFlag, modPane) {
		mot := fmt.Sprintf("modelo declarado %q contradiz o modelo observado no pane %q", modFlag, modPane)
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			ModeloObservado: &modPane, MotivoErro: &mot,
		})
		return res, erroConflito("modelo_contraditorio", mot, "feche o pane ou alinhe o modelo real ao contrato antes de enviar")
	}
	if modFlag != "" && modPane == "" && obsPane.FamiliaParcial != "" {
		if famDecl, okFam := central.FamiliaDe(modFlag); okFam && !strings.EqualFold(famDecl.Chave, obsPane.FamiliaParcial) {
			mot := fmt.Sprintf("modelo declarado %q (família %q) contradiz a barra visível do pane (família %q)", modFlag, famDecl.Chave, obsPane.FamiliaParcial)
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
				MotivoErro: &mot,
			})
			return res, erroConflito("modelo_contraditorio", mot, "feche o pane ou alinhe o modelo real ao contrato antes de enviar")
		}
	}
	if esfFlag != "" && esfPane != "" && !strings.EqualFold(esfFlag, esfPane) {
		mot := fmt.Sprintf("esforço declarado %q contradiz o esforço observado no pane %q", esfFlag, esfPane)
		var modRef *string
		if modPane != "" {
			modRef = &modPane
		}
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			ModeloObservado: modRef, MotivoErro: &mot,
		})
		return res, erroConflito("modelo_contraditorio", mot, "feche o pane ou alinhe o esforço real ao contrato antes de enviar")
	}

	modObs := modFlag
	if modObs == "" {
		modObs = modPane
	}
	if modObs == "" {
		mot := "modelo efetivo não comprovado por observação independente no pane"
		if obsPane.Motivo != "" {
			mot = mot + ": " + obsPane.Motivo
		}
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito("modelo_nao_observado", mot, "informe --modelo-observado ou confira a saída visível do pane")
	}
	// C7 R11: nunca copia opts.Contrato.Escolhido.Esforco; usa apenas esforço observado (flag ou pane).
	esfObs := esfFlag
	if esfObs == "" {
		esfObs = esfPane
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
			ModeloObservado: &modObs, MotivoErro: &mot,
		})
		return res, cerr
	}

	// B3: exige suporte atômico de sessão e sessao_id vigente ANTES de reivindicar envio!
	suportaSessao, serrSup := ad.Herdr.SuportaSessao(ctx)
	if serrSup != nil || !suportaSessao {
		mot := "transporte Herdr não anuncia suporte atômico a --session-id; envio bloqueado"
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "suporte_sessao", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito("transporte_sem_garantia_sessao", mot, "atualize o Herdr ou aplique intervenção vinculada ao despacho")
	}
	if strings.TrimSpace(sessaoID) == "" {
		mot := "sessão vigente do agente não identificada; envio bloqueado"
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "sessao_vigente", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		})
		return res, erroConflito("sessao_ausente", mot, "confira a sessão do agente antes de enviar")
	}

	// S1 (R5): reconfere o checkout imediatamente antes de reivindicar o envio. A conferência da etapa de
	// worktree acontece antes das leituras do pane; uma troca de HEAD intercalada nessas leituras precisa
	// impedir o envio sem tocar no trabalho local.
	if opts.SHA != "" && strings.TrimSpace(opts.WorktreeDir) != "" && ad.Git != nil {
		headEnvio, _, herr := ad.Git.HeadAtual(ctx, opts.WorktreeDir)
		if herr != nil || !strings.EqualFold(strings.TrimSpace(headEnvio), opts.SHA) {
			mot := fmt.Sprintf("HEAD local do worktree (%s) diverge do SHA alvo (%s) no envio", strings.TrimSpace(headEnvio), opts.SHA)
			if herr != nil {
				mot = fmt.Sprintf("não foi possível reconferir HEAD local do worktree no envio: %v", herr)
			}
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_checkout", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
			})
			return res, erroConflito("sha_local_divergente", mot, "alinhe o worktree ao SHA alvo sem destruir trabalho local")
		}
	}

	// S1: revalida a integridade imutável do arquivo de pacote imediatamente antes de reivindicar envio!
	if strings.TrimSpace(opts.PacoteCaminho) != "" && pacoteHash != "" {
		bAtual, rerr := os.ReadFile(opts.PacoteCaminho)
		if rerr != nil {
			mot := fmt.Sprintf("arquivo de pacote %q tornou-se ilegível antes do envio: %v", opts.PacoteCaminho, rerr)
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_pacote", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
			})
			return res, erroConflito("pacote_alterado", mot, "revalide o pacote antes de enviar")
		}
		sumAtual := sha256.Sum256(bAtual)
		hashAtual := hex.EncodeToString(sumAtual[:])
		hashEsperado := pacoteHash
		if ex.PacoteHash != nil && *ex.PacoteHash != "" {
			hashEsperado = *ex.PacoteHash
		}
		if hashAtual != hashEsperado {
			mot := fmt.Sprintf("conteúdo do pacote %q mudou antes do envio (esperado %s, atual %s)", opts.PacoteCaminho, hashEsperado, hashAtual)
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "conferencia_pacote", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
			})
			return res, erroConflito("pacote_alterado", mot, "mantenha o pacote imutável ou crie nova tentativa")
		}
	}

	ex, err = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
		ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
		EtapaAtual: central.DespachoProntoParaEnvio, Estado: central.DespachoProntoParaEnvio,
		ModeloObservado: &modObs,
	})
	if err != nil {
		return res, err
	}

	// 9. Reivindicação exclusiva de envio (token_envio só ao vencedor) + envio único via herdr-workers.sh prompt --sessao.
	if papel == "revisao" && opts.PRURL != "" && ad.Forja != nil {
		pr, e := ad.Forja.ConsultarPR(ctx, opts.PRURL)
		if e != nil || pr.Estado != "open" || pr.PRURL != "" && canonicalizarPRLocal(pr.PRURL) != opts.PRURL || !strings.EqualFold(pr.HeadSHA, opts.SHA) {
			mot := "sha_remoto_divergente: não foi possível confirmar o SHA remoto da revisão"
			if _, err := st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao, EtapaAtual: "conferencia_forja", Estado: central.DespachoFalhaParcial, MotivoErro: &mot}); err != nil {
				return res, err
			}
			return res, erroConflito("sha_remoto_divergente", mot, "atualize a entrega")
		}
	}
	reiv, rerr := st.ReivindicarEnvioDespacho(ctx, coord, opts.US, central.PedidoEnvioDespacho{
		ID:              ex.ID,
		TitularExecucao: titularAtivo,
		ReservaGeracao:  reserva.Geracao,
		PaneID:          paneID,
		AgenteNome:      agenteNome,
		SessaoID:        sessaoID,
		SHA:             opts.SHA,
		ItensAplicados:  opts.ItensAplicados,
	})
	if rerr != nil {
		return res, rerr
	}

	prRes, prErr := ad.Herdr.EnviarPrompt(ctx, agenteNome, opts.PromptTexto, sessaoID, opts.PromptTimeoutMS)
	var confRes, confEvid, confMot, confSessao string
	switch {
	case prErr != nil && prRes.Sinal == "":
		confRes = "nao_confirmado"
		confMot = prErr.Error()
	case prRes.Sinal == "entregue":
		confSessao = prRes.Sessao
		_, ehHerdrCore := ad.Herdr.(*ExecHerdrCore)
		if confSessao == "" && !ehHerdrCore {
			confSessao = sessaoID
		}
		if confSessao == "" || confSessao != sessaoID || (prRes.Agente != "" && prRes.Agente != agenteNome) {
			confRes = "nao_confirmado"
			confEvid = fmt.Sprintf("entregue_evidencia_divergente:agente=%q,sessao=%q", prRes.Agente, prRes.Sessao)
			confMot = fmt.Sprintf("confirmação do transporte divergiu do destino vinculado (agente=%q esperado=%q, sessao=%q esperada=%q); entrega marcada como incerta", prRes.Agente, agenteNome, confSessao, sessaoID)
		} else {
			confRes = "entregue"
			confEvid = "entregue:" + prRes.Estado
		}
	case prRes.Sinal == "entregue_timeout":
		// B3 (R8): timeout só confirma se a segunda leitura provar working, mesmo agente/pane e MESMA sessão não vazia!
		estPos, eposErr := ad.Herdr.EstadoAgente(ctx, agenteNome)
		if eposErr == nil && estPos.Estado == "working" &&
			(estPos.Agente == "" || estPos.Agente == agenteNome) &&
			(estPos.Pane == "" || estPos.Pane == paneID) &&
			estPos.Sessao != "" && estPos.Sessao == sessaoID {
			confRes = "entregue_timeout"
			confEvid = "timeout_com_agente_working_mesma_sessao:" + estPos.Sessao
			confSessao = estPos.Sessao
		} else {
			confRes = "nao_confirmado"
			confSessao = estPos.Sessao
			confEvid = fmt.Sprintf("timeout_divergente:estado=%s,pane=%q,sessao=%q", estPos.Estado, estPos.Pane, estPos.Sessao)
			confMot = fmt.Sprintf("timeout sem prova de mesma sessão/pane/working (estado=%s, pane=%q, esperado=%q, sessao=%q, esperada=%q)", estPos.Estado, estPos.Pane, paneID, estPos.Sessao, sessaoID)
		}
	case prRes.Sinal == "recusado_sessao_divergente" || prRes.Sinal == "recusado_bloqueado" || prRes.Sinal == "transporte_sem_garantia_sessao" || prRes.Sinal == "sumiu":
		confRes = "recusado_pre_envio"
		confSessao = prRes.Sessao
		confMot = fmt.Sprintf("%s: %s", prRes.Sinal, prRes.Resumo)
	default:
		confRes = "nao_confirmado"
		confSessao = prRes.Sessao
		confMot = fmt.Sprintf("%s: %s", prRes.Sinal, prRes.Resumo)
	}

	exFinal, cerr := st.ConfirmarEnvioDespacho(ctx, coord, opts.US, central.PedidoConfirmacaoEnvioDespacho{
		ID:                 ex.ID,
		TitularExecucao:    titularAtivo,
		TokenEnvio:         reiv.TokenEnvio,
		Resultado:          confRes,
		Evidencia:          confEvid,
		Motivo:             confMot,
		SessaoObservada:    confSessao,
		ConfirmacaoAtomica: true,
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
		// Projeção da US e telemetria já foram commitadas atomicamente dentro de ConfirmarEnvioDespacho.
		res.PromptEnviado = true
	} else if exFinal.Estado == central.DespachoEntregaIncerta {
		return res, erroConflito("entrega_incerta", confMot, "reconcilie a saída do pane ou abra decisão vinculada ao despacho antes de reenviar")
	} else if confRes == "recusado_pre_envio" {
		return res, erroConflito("envio_recusado_pre_envio", confMot, "corrija a sessão ou bloqueio do agente antes de tentar novamente")
	}

	return res, nil
}

func strPtrLocal(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// atualizarRecursosPreservando preserva campos existentes de recursos.json e SÓ inicializa
// um arquivo novo quando o erro for limpeza.ErrSemRecursos (S1).
func atualizarRecursosPreservando(raizes limpeza.Raizes, u refs.US, repo *limpeza.Repo, pane, aprovURL, aprovSHA string) error {
	r, err := limpeza.LerRecursos(raizes.Arquivo(u), u)
	if err != nil {
		if !errors.Is(err, limpeza.ErrSemRecursos) {
			return fmt.Errorf("recursos.json existente inválido (preservado sem sobrescrever): %w", err)
		}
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

// identidadeHCImutavel é o payload gravado uma única vez no efeito `despacho:<id>:identidade_hc`
// na Central antes de qualquer efeito externo no herdr-core (US #180 P2).
type identidadeHCImutavel struct {
	TentativaID         string `json:"tentativa_id"`
	InstanciaReceptorID string `json:"instancia_receptor_id"`
	CoreID              string `json:"core_id"`
}

func lerIdentidadeHCConcluida(ctx context.Context, st api.Central, coord *central.Coordenador, titular string, despachoID int64) (identidadeHCImutavel, bool) {
	chave := fmt.Sprintf("despacho:%d:identidade_hc", despachoID)
	lk, err := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      chave,
		Titular:    titular,
		DespachoID: &despachoID,
	})
	if err != nil {
		return identidadeHCImutavel{}, false
	}
	if !lk.JaConcluido {
		// Não havia identidade concluída ainda: libera o lock que acabamos de abrir.
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, DespachoID: &despachoID, Liberar: true,
		})
		return identidadeHCImutavel{}, false
	}
	if lk.ResultadoJSON == nil || strings.TrimSpace(*lk.ResultadoJSON) == "" {
		return identidadeHCImutavel{}, false
	}
	var out identidadeHCImutavel
	if json.Unmarshal([]byte(*lk.ResultadoJSON), &out) != nil || out.TentativaID == "" || out.InstanciaReceptorID == "" {
		return identidadeHCImutavel{}, false
	}
	return out, true
}

func garantirIdentidadeHCImutavel(ctx context.Context, st api.Central, coord *central.Coordenador, titular string, ex central.DespachoExecucao, rodada, tentativa int, coreID, instPre string) (identidadeHCImutavel, error) {
	chave := fmt.Sprintf("despacho:%d:identidade_hc", ex.ID)
	lk, err := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      chave,
		Titular:    titular,
		DespachoID: &ex.ID,
	})
	if err != nil && eConflito(err, "efeito_incerto_pendente_reconciliacao") {
		lk, err = st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:       chave,
			Titular:     titular,
			DespachoID:  &ex.ID,
			Reconciliar: true,
		})
	}
	if err != nil {
		return identidadeHCImutavel{}, err
	}
	if lk.JaConcluido && lk.ResultadoJSON != nil && strings.TrimSpace(*lk.ResultadoJSON) != "" {
		var out identidadeHCImutavel
		if uerr := json.Unmarshal([]byte(*lk.ResultadoJSON), &out); uerr != nil || out.TentativaID == "" || out.InstanciaReceptorID == "" {
			return identidadeHCImutavel{}, erroConflito("destino_invalido", "identidade imutável do despacho corrompida na Central", "")
		}
		if strings.TrimSpace(coreID) != "" && out.CoreID != "" && out.CoreID != strings.TrimSpace(coreID) {
			return identidadeHCImutavel{}, erroConflito("destino_invalido",
				fmt.Sprintf("core_id da identidade imutável (%s) diverge do core atual (%s)", out.CoreID, coreID), "")
		}
		return out, nil
	}
	tentID := runtime.GerarTentativaUnicaID(ex.ID, rodada, tentativa)
	if ex.SessaoID != nil && strings.TrimSpace(*ex.SessaoID) != "" {
		tentID = strings.TrimSpace(*ex.SessaoID)
	}
	instID := strings.TrimSpace(instPre)
	if instID == "" {
		instID = runtime.GerarInstanciaID()
	}
	out := identidadeHCImutavel{
		TentativaID:         tentID,
		InstanciaReceptorID: instID,
		CoreID:              strings.TrimSpace(coreID),
	}
	b, merr := json.Marshal(out)
	if merr != nil {
		return identidadeHCImutavel{}, merr
	}
	if _, cerr := st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:         chave,
		Titular:       titular,
		DespachoID:    &ex.ID,
		Estado:        central.EfeitoConcluido,
		ResultadoJSON: string(b),
	}); cerr != nil {
		return identidadeHCImutavel{}, cerr
	}
	return out, nil
}

// lancamentoHCJaIniciado verifica duravelmente na Central se a única permissão de lançamento
// (`despacho:<id>:lancamento_hc`) já foi consumida ou está em andamento/incerta (US #180 R5).
func lancamentoHCJaIniciado(ctx context.Context, st api.Central, coord *central.Coordenador, titular string, despachoID int64) bool {
	chave := fmt.Sprintf("despacho:%d:lancamento_hc", despachoID)
	lk, err := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      chave,
		Titular:    titular,
		DespachoID: &despachoID,
	})
	if err != nil {
		// Se já está em andamento ou incerto sob outro/mesmo titular, já houve início possível.
		return true
	}
	if lk.JaConcluido {
		return true
	}
	// Ainda não havia sido iniciado: libera o lock transitório apenas de sondagem (ainda não concluído).
	_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave: chave, Titular: titular, DespachoID: &despachoID, Liberar: true,
	})
	return false
}

// consumirPermissaoLancamentoHC consome de forma atômica e imutável na Central a única
// permissão de lançamento inicial da tentativa ANTES de chamar StartAgente (terminal.run).
func consumirPermissaoLancamentoHC(ctx context.Context, st api.Central, coord *central.Coordenador, titular string, despachoID int64, m *IdentidadeMissaoHC) error {
	chave := fmt.Sprintf("despacho:%d:lancamento_hc", despachoID)
	lk, err := st.ReivindicarEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:      chave,
		Titular:    titular,
		DespachoID: &despachoID,
	})
	if err != nil {
		return fmt.Errorf("permissão de lançamento do despacho %d indisponível (início concorrente ou incerto): %w", despachoID, err)
	}
	if lk.JaConcluido {
		return fmt.Errorf("permissão inicial de lançamento do despacho %d já foi consumida anteriormente (retido sem relançar)", despachoID)
	}
	payload := identidadeHCImutavel{}
	if m != nil {
		payload = identidadeHCImutavel{
			TentativaID:         m.TentativaID,
			InstanciaReceptorID: m.InstanciaReceptorID,
			CoreID:              m.CoreID,
		}
	}
	b, merr := json.Marshal(payload)
	if merr != nil {
		return merr
	}
	if _, cerr := st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
		Chave:         chave,
		Titular:       titular,
		DespachoID:    &despachoID,
		Estado:        central.EfeitoConcluido,
		ResultadoJSON: string(b),
	}); cerr != nil {
		return cerr
	}
	return nil
}
