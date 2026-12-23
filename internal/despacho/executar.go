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
	ModeloObservado   string // observação independente do modelo real no pane (nunca inferido do contrato)
	EsforcoObservado  string
	FamiliaObservada  string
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

	// Se caiu em em_envio ou está em entrega_incerta: preserva incerteza, NUNCA reenvia cegamente (B3)!
	if ex.Estado == central.DespachoEmEnvio || ex.Estado == central.DespachoEntregaIncerta {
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
	// e vinculação write-ahead da sessão inicial (B3 R7).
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

	// B3 (R7): quando a tentativa ainda não possui vínculo de sessão persistido na Store, abre um
	// lock write-ahead (vinculo_sessao) ANTES de observar o Herdr. Se a persistência do vínculo
	// inicial falhar antes do commit na Store (ou o processo cair no meio), vinculo_sessao fica
	// incerto/em andamento e nenhuma retomada sem vínculo gravado pode adotar outra sessão. Se o
	// commit chegou à Store mas a resposta se perdeu, a retomada já encontra ex.SessaoID preenchido,
	// recusa qualquer substituta e recupera legitimamente a sessão original.
	vinculoLock := fmt.Sprintf("despacho:%d:vinculo_sessao", ex.ID)
	segurandoVinculoLock := false
	if ex.SessaoID == nil || *ex.SessaoID == "" {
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
		if !lkVinc.JaConcluido {
			segurandoVinculoLock = true
		}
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
	persistirVinculoInicial := func(paneVinc, sessVinc string) error {
		if !segurandoVinculoLock || strings.TrimSpace(sessVinc) == "" {
			return nil
		}
		pCopy := strings.TrimSpace(paneVinc)
		sCopy := strings.TrimSpace(sessVinc)
		agCopy := agenteNome
		wsCopy := opts.WorkspaceID
		atu := central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "vinculo_sessao", Estado: central.DespachoPreparando,
			WorkspaceID: &wsCopy, AgenteNome: &agCopy, SessaoID: &sCopy,
		}
		if pCopy != "" {
			atu.PaneID = &pCopy
		}
		exVinc, uerr := st.AtualizarDespachoExecucao(ctx, coord, opts.US, atu)
		if uerr != nil {
			// Marca incerto na Store (se também falhar por rede offline, o lock segue em_andamento
			// até expirar e converte-se em incerto). Nunca libera sem confirmação do vínculo!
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
		segurandoVinculoLock = false
		_, _ = st.ConcluirEfeitoDespacho(ctx, coord, central.PedidoEfeitoDespacho{
			Chave:      vinculoLock,
			Titular:    titularAtivo,
			DespachoID: &ex.ID,
			Estado:     central.EfeitoConcluido,
		})
		return nil
	}

	abaLock := fmt.Sprintf("aba-lock:%d:%s:%d", ex.MaquinaID, opts.WorkspaceID, ex.OndaID)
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

	snap, serr := ad.Herdr.Snapshot(ctx)
	if serr != nil {
		liberarAba(true)
		liberarVinculoSemObservacao()
		return res, serr
	}

	// B3: na reutilização de agente existente, exige nome + workspace + kind + CWD + não working/blocked!
	kindEsperado := kindDoHarness(opts.Contrato.Escolhido.Harness)
	paneCWD := map[string]string{}
	for _, p := range snap.Panes {
		paneCWD[p.ID] = p.CWD
	}
	agenteVivo := false
	for _, ag := range snap.Agents {
		if ag.Name == agenteNome && ag.WorkspaceID == opts.WorkspaceID {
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
			paneID, perr = ad.Herdr.DividirPane(ctx, paneExistenteNaTab, dir, opts.WorktreeDir, envPane)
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
			_ = ad.Herdr.RenomearPane(ctx, paneID, opts.PaneRotulo)
		}
		_ = tabID
	}
	liberarAba(false)

	// B3 (R7): se o agente já existia com sessão no snapshot e a execução ainda não tinha vínculo
	// gravado, persiste esse vínculo inicial AGORA (antes de consultar EstadoAgente ou prosseguir).
	if agenteVivo && sessaoID != "" && segurandoVinculoLock {
		if perr := persistirVinculoInicial(paneID, sessaoID); perr != nil {
			return res, perr
		}
	}

	// B3: se a execução já tinha pane vinculado e o snapshot trouxe outro pane, recusa antes de
	// renovar a reserva com o pane divergente.
	if ex.PaneID != nil && *ex.PaneID != "" && paneID != "" && paneID != *ex.PaneID {
		mot := fmt.Sprintf("pane do agente %q mudou de %q (vínculo da tentativa) para %q na retomada", agenteNome, *ex.PaneID, paneID)
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial, MotivoErro: &mot,
		})
		return res, erroConflito("pane_divergente", mot, "reconcilie o pane real ou abra nova tentativa antes de enviar")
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
			liberarVinculoSemObservacao()
			return res, rerr
		}
	}

	// 7. Inicia o agente via herdr-workers.sh start se ainda não está vivo.
	if !agenteVivo && paneID != "" && agenteNome != "" {
		stRes, stErr := ad.Herdr.StartAgente(ctx, kindEsperado, agenteNome, paneID, opts.ArgsAgente)
		if stErr != nil || stRes.Sinal == "falhou" || stRes.Sinal == "uso" {
			liberarVinculoSemObservacao()
			mot := fmt.Sprintf("herdr-workers.sh start falhou: %s (%v)", stRes.Resumo, stErr)
			_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
				ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
				EtapaAtual: "start_agente", Estado: central.DespachoFalhaParcial, PaneID: &paneID, MotivoErro: &mot,
			})
			return res, erroConflito("start_agente_falhou", mot, "verifique o pane e tente novamente")
		}
	}

	// 8. Lê estado/sessão real, filhos em background e texto visível do pane para conferir identidade e modelo (B3/B6).
	paneSnapshot := paneID
	sessaoSnapshot := sessaoID
	estAg, eerr := ad.Herdr.EstadoAgente(ctx, agenteNome)
	if eerr != nil || estAg.Estado == "sumiu" || estAg.Estado == "erro" {
		liberarVinculoSemObservacao()
		return res, erroConflito("agente_indisponivel", fmt.Sprintf("agente %q indisponível após start (%s)", agenteNome, estAg.Estado), "")
	}
	if estAg.Agente != "" && estAg.Agente != agenteNome {
		liberarVinculoSemObservacao()
		return res, erroConflito("agente_divergente", fmt.Sprintf("estado retornou agente %q, esperado %q", estAg.Agente, agenteNome), "")
	}
	if estAg.Estado == "working" || estAg.Estado == "blocked" {
		liberarVinculoSemObservacao()
		return res, erroConflito("agente_ocupado", fmt.Sprintf("agente %q está %s antes do envio", agenteNome, estAg.Estado), "")
	}
	// B3 (R7): para agente recém-iniciado (ou snapshot sem session_id), grava o vínculo inicial
	// observado na primeira leitura de estado antes de avançar para modelo/envio.
	if segurandoVinculoLock {
		if strings.TrimSpace(estAg.Sessao) != "" {
			paneVinc := paneSnapshot
			if estAg.Pane != "" {
				paneVinc = estAg.Pane
			}
			if perr := persistirVinculoInicial(paneVinc, estAg.Sessao); perr != nil {
				return res, perr
			}
		} else {
			liberarVinculoSemObservacao()
		}
	}
	// B3 (R5/R7): a recusa por identidade divergente NUNCA grava o pane ou a sessão divergentes
	// como vínculo da tentativa. O vínculo inicial já foi persistido antes de EstadoAgente em
	// vinculo_sessao; aqui só se registra o motivo da recusa, preservando ex.PaneID/ex.SessaoID.
	recusarIdentidade := func(codigo, mot, rec string) (ResultadoExecucao, error) {
		atu := central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_identidade", Estado: central.DespachoFalhaParcial,
			MotivoErro: &mot,
		}
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, atu)
		return res, erroConflito(codigo, mot, rec)
	}
	if ex.PaneID != nil && *ex.PaneID != "" && estAg.Pane != "" && estAg.Pane != *ex.PaneID {
		return recusarIdentidade("pane_divergente",
			fmt.Sprintf("pane do agente %q mudou de %q (vínculo da tentativa) para %q na retomada", agenteNome, *ex.PaneID, estAg.Pane),
			"reconcilie o pane real ou abra nova tentativa antes de enviar")
	}
	if paneSnapshot != "" && estAg.Pane != "" && estAg.Pane != paneSnapshot {
		return recusarIdentidade("pane_divergente",
			fmt.Sprintf("pane do agente %q mudou de %q para %q antes do envio", agenteNome, paneSnapshot, estAg.Pane),
			"reconcilie o pane real antes de enviar")
	}
	if ex.SessaoID != nil && *ex.SessaoID != "" && sessaoSnapshot != "" && sessaoSnapshot != *ex.SessaoID {
		return recusarIdentidade("sessao_alterada",
			fmt.Sprintf("sessão do agente %q mudou de %q para %q na retomada", agenteNome, *ex.SessaoID, sessaoSnapshot),
			"reconcilie a troca de sessão ou abra nova tentativa antes de enviar")
	}
	if ex.SessaoID != nil && *ex.SessaoID != "" && estAg.Sessao != "" && estAg.Sessao != *ex.SessaoID {
		return recusarIdentidade("sessao_alterada",
			fmt.Sprintf("sessão do agente %q mudou de %q para %q na retomada", agenteNome, *ex.SessaoID, estAg.Sessao),
			"reconcilie a troca de sessão ou abra nova tentativa antes de enviar")
	}
	if sessaoSnapshot != "" && estAg.Sessao != "" && estAg.Sessao != sessaoSnapshot {
		return recusarIdentidade("sessao_alterada",
			fmt.Sprintf("sessão do agente %q no pane %q mudou de %q para %q antes do envio", agenteNome, paneSnapshot, sessaoSnapshot, estAg.Sessao),
			"reconcilie a troca de sessão antes de enviar")
	}
	// B3 (R5): com vínculo de sessão gravado, a observação de estado precisa repeti-lo (ausência não comprova).
	if ex.SessaoID != nil && *ex.SessaoID != "" && strings.TrimSpace(estAg.Sessao) == "" {
		return recusarIdentidade("sessao_nao_confirmada",
			fmt.Sprintf("sessão do agente %q não foi observada na retomada (vínculo %q)", agenteNome, *ex.SessaoID),
			"confira a sessão do agente antes de enviar")
	}
	if estAg.Pane != "" {
		paneID = estAg.Pane
	}
	if estAg.Sessao != "" {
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
				PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID, MotivoErro: &motDeg,
			})
			return res, erroConflito("modelo_divergente", motDeg, "feche o menu ou relance no modelo do contrato")
		}
	}

	// B3: NUNCA copia o modelo esperado e SEMPRE extrai o modelo do pane quando legível para recusar fontes contraditórias!
	modFlag := strings.TrimSpace(opts.ModeloObservado)
	modPane := ""
	if verr == nil {
		modPane = strings.TrimSpace(ExtrairModeloDoPane(vis))
	}
	if modFlag != "" && modPane != "" && !strings.EqualFold(modFlag, modPane) {
		mot := fmt.Sprintf("modelo declarado %q contradiz o modelo observado no pane %q", modFlag, modPane)
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID,
			ModeloObservado: &modPane, MotivoErro: &mot,
		})
		return res, erroConflito("modelo_contraditorio", mot, "feche o pane ou alinhe o modelo real ao contrato antes de enviar")
	}
	modObs := modFlag
	if modObs == "" {
		modObs = modPane
	}
	if modObs == "" {
		mot := "modelo efetivo não comprovado por observação independente no pane"
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "conferencia_modelo", Estado: central.DespachoFalhaParcial,
			PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID, MotivoErro: &mot,
		})
		return res, erroConflito("modelo_nao_observado", mot, "informe --modelo-observado ou confira a saída visível do pane")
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

	// B3: exige suporte atômico de sessão e sessao_id vigente ANTES de reivindicar envio!
	suportaSessao, serrSup := ad.Herdr.SuportaSessao(ctx)
	if serrSup != nil || !suportaSessao {
		mot := "transporte Herdr não anuncia suporte atômico a --session-id; envio bloqueado"
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "suporte_sessao", Estado: central.DespachoFalhaParcial,
			PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID, MotivoErro: &mot,
		})
		return res, erroConflito("transporte_sem_garantia_sessao", mot, "atualize o Herdr ou aplique intervenção vinculada ao despacho")
	}
	if strings.TrimSpace(sessaoID) == "" {
		mot := "sessão vigente do agente não identificada; envio bloqueado"
		_, _ = st.AtualizarDespachoExecucao(ctx, coord, opts.US, central.AtualizacaoDespachoExecucao{
			ID: ex.ID, TitularExecucao: titularAtivo, ReservaGeracao: reserva.Geracao,
			EtapaAtual: "sessao_vigente", Estado: central.DespachoFalhaParcial,
			PaneID: &paneID, AgenteNome: &agenteNome, MotivoErro: &mot,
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
		WorkspaceID: &opts.WorkspaceID, PaneID: &paneID, AgenteNome: &agenteNome, SessaoID: &sessaoID,
		ModeloObservado: &modObs,
	})
	if err != nil {
		return res, err
	}

	// 9. Reivindicação exclusiva de envio (token_envio só ao vencedor) + envio único via herdr-workers.sh prompt --sessao.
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
		confRes = "entregue"
		confEvid = "entregue:" + prRes.Estado
		confSessao = sessaoID
	case prRes.Sinal == "entregue_timeout":
		// B3: timeout só confirma se a segunda leitura provar working E a MESMA sessão não vazia!
		estPos, eposErr := ad.Herdr.EstadoAgente(ctx, agenteNome)
		if eposErr == nil && estPos.Estado == "working" && estPos.Sessao != "" && estPos.Sessao == sessaoID {
			confRes = "entregue_timeout"
			confEvid = "timeout_com_agente_working_mesma_sessao:" + estPos.Sessao
			confSessao = estPos.Sessao
		} else {
			confRes = "nao_confirmado"
			confMot = fmt.Sprintf("timeout sem prova de mesma sessão/working (estado=%s, sessao=%q, esperada=%q)", estPos.Estado, estPos.Sessao, sessaoID)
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
		rod := opts.Rodada
		mod := opts.Contrato.Escolhido.Modelo
		esf := opts.Contrato.Escolhido.Esforco
		if _, _, serr := st.AtualizarStatus(ctx, coord, opts.US, central.MudancaStatus{
			Status:  statusUSDoPapel(papel),
			Pane:    &paneID,
			Papel:   &papel,
			Rodada:  &rod,
			Modelo:  &mod,
			Esforco: strPtrLocal(esf),
		}); serr != nil {
			return res, serr
		}
		if _, terr := st.RegistrarTelemetria(ctx, coord, opts.US, central.NovoEventoTelemetria{
			Tipo:       "despacho",
			Chave:      "despacho:" + exFinal.ChaveIdempotente,
			Rodada:     &rod,
			Papel:      &papel,
			Observacao: strPtrLocal("orq_despacho_executar"),
		}); terr != nil {
			return res, terr
		}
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
