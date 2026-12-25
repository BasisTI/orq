package enriquecer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// TentativaAtivaCI consolida todas as tentativas de um job pelo nome, ordenadas por ID.
type TentativaAtivaCI struct {
	Job             JobCI
	Tentativa       int
	TotalTentativas int
}

// chaveJobCI identifica um job/check-run de forma estruturada (nome literal + produtor/suite),
// sem codificar nem decodificar metadados dentro da string de exibição do nome (B1/S1).
type chaveJobCI struct {
	Nome     string
	Produtor string
}

func chaveDeJob(j JobCI) chaveJobCI {
	return chaveJobCI{Nome: strings.TrimSpace(j.Name), Produtor: ProdutorJob(j)}
}

// ResumirTentativasAtivas agrupa jobs de forma estruturada por (nome literal, produtor/suite),
// ordenando por ID e devolvendo a tentativa mais recente de cada par (padrão GitLab).
func ResumirTentativasAtivas(jobs []JobCI) []TentativaAtivaCI {
	return ResumirTentativasAtivasForja(central.ForjaGitLab, jobs)
}

// checkSubstituiAnteriorGitHub aplica a regra conservadora para o GitHub: como a API de check-runs
// não possui campo `retried`, um check-run `novo` só substitui `anterior` na mesma listagem quando
// há prova positiva de substituição sequencial:
//  1. mesmo nome literal, mesmo produtor/suite e mesmo external_id;
//  2. `novo.ID > anterior.ID`;
//  3. `anterior` já está em estado terminal (nunca em curso);
//  4. ambos possuem timestamps RFC 3339 válidos e `novo.StartedAt >= anterior.FinishedAt` (sem sobreposição).
//
// Nunca deduz retry apenas por ID crescente; execuções simultâneas, sobrepostas, em curso ou sem
// prova temporal de substituição permanecem independentes no conjunto ativo (B1 R11).
func checkSubstituiAnteriorGitHub(anterior, novo JobCI) bool {
	if novo.ID <= anterior.ID {
		return false
	}
	if strings.TrimSpace(anterior.Name) != strings.TrimSpace(novo.Name) ||
		!central.ProdutoresSubstituiveisCI(ProdutorJob(anterior), ProdutorJob(novo)) ||
		strings.TrimSpace(anterior.ExternalID) != strings.TrimSpace(novo.ExternalID) {
		return false
	}
	if JobStatusAtivoCI(anterior.Status) {
		return false
	}
	if anterior.FinishedAt == nil || *anterior.FinishedAt == "" || novo.StartedAt == nil || *novo.StartedAt == "" {
		return false
	}
	tFimAnt, _, okAnt := central.ParseInstanteCI(*anterior.FinishedAt)
	tIniNovo, _, okNovo := central.ParseInstanteCI(*novo.StartedAt)
	if !okAnt || !okNovo {
		return false
	}
	return !tIniNovo.Before(tFimAnt)
}

// ResumirTentativasAtivasForja consolida as tentativas ativas respeitando a semântica de cada forja:
//   - GitLab: agrupa por (nome literal, produtor), ordenando por ID.
//   - GitHub: preserva todos os check-runs independentes, agrupando em cadeia sequencial apenas quando
//     há prova positiva de substituição (checkSubstituiAnteriorGitHub).
func ResumirTentativasAtivasForja(forja string, jobs []JobCI) []TentativaAtivaCI {
	if forja != central.ForjaGitHub {
		porChave := map[chaveJobCI][]JobCI{}
		for _, j := range jobs {
			chave := chaveDeJob(j)
			porChave[chave] = append(porChave[chave], j)
		}
		chaves := make([]chaveJobCI, 0, len(porChave))
		for c := range porChave {
			chaves = append(chaves, c)
		}
		sort.Slice(chaves, func(i, j int) bool {
			if chaves[i].Nome != chaves[j].Nome {
				return chaves[i].Nome < chaves[j].Nome
			}
			return chaves[i].Produtor < chaves[j].Produtor
		})
		out := make([]TentativaAtivaCI, 0, len(chaves))
		for _, c := range chaves {
			lista := porChave[c]
			sort.Slice(lista, func(i, j int) bool { return lista[i].ID < lista[j].ID })
			ultimo := lista[len(lista)-1]
			out = append(out, TentativaAtivaCI{
				Job:             ultimo,
				Tentativa:       len(lista),
				TotalTentativas: len(lista),
			})
		}
		return out
	}

	// GitHub: ordena por ID para construir cadeias sequenciais apenas onde há prova de substituição.
	ordenados := make([]JobCI, len(jobs))
	copy(ordenados, jobs)
	sort.Slice(ordenados, func(i, j int) bool { return ordenados[i].ID < ordenados[j].ID })

	var cadeias [][]JobCI
	for _, j := range ordenados {
		encaixou := -1
		for idx := range cadeias {
			ult := cadeias[idx][len(cadeias[idx])-1]
			if checkSubstituiAnteriorGitHub(ult, j) {
				encaixou = idx
				break
			}
		}
		if encaixou >= 0 {
			cadeias[encaixou] = append(cadeias[encaixou], j)
		} else {
			cadeias = append(cadeias, []JobCI{j})
		}
	}

	out := make([]TentativaAtivaCI, 0, len(cadeias))
	for _, cad := range cadeias {
		ultimo := cad[len(cad)-1]
		out = append(out, TentativaAtivaCI{
			Job:             ultimo,
			Tentativa:       len(cad),
			TotalTentativas: len(cad),
		})
	}
	// Ordenação determinística invariante a permutações na resposta JSON.
	sort.Slice(out, func(i, j int) bool {
		cI, cJ := chaveDeJob(out[i].Job), chaveDeJob(out[j].Job)
		if cI.Nome != cJ.Nome {
			return cI.Nome < cJ.Nome
		}
		if cI.Produtor != cJ.Produtor {
			return cI.Produtor < cJ.Produtor
		}
		if out[i].Job.ExternalID != out[j].Job.ExternalID {
			return out[i].Job.ExternalID < out[j].Job.ExternalID
		}
		return out[i].Job.ID < out[j].Job.ID
	})
	return out
}

// ObservadorCI consolida a observação de CI no daemon: mantém um único fluxo de consultas por
// (forja, instancia, projeto, MR, SHA, pipeline) compartilhado entre múltiplos assinantes,
// reconcilia após reinício via banco sem repetir alertas, mede fila/primeira falha/término e
// mantém diagnóstico antecipado separado do aceite.
type ObservadorCI struct {
	St     api.Central
	F      Ferramentas
	Leitor LeitorCI
	// Entregar envia um aviso antecipado a um assinante. Quando nil, usa entrega padrão via Herdr
	// (quando o assinante possui PaneID).
	Entregar func(ctx context.Context, av central.AvisoCI) error
	// ConsultarRecibo, quando não nil, consulta o receptor dedicado para recuperar recibo final
	// confirmado de uma reserva que expirou para 'incerta' sem repetir o envio (S12).
	ConsultarRecibo func(ctx context.Context, av central.AvisoCI) (reciboID string, ok bool, err error)
	Now             func() time.Time
	Log             func(format string, args ...any)
}

type chaveAlvoCI struct {
	forja, instancia, projeto string
	mrIID                     int
}

type estadoConfirmadoAlvo struct {
	confirmado             bool
	forja                  string
	sha                    string
	pipelineID             int64
	falhasConfirmadasPorID map[int64]bool     // TODOS os job_ids confirmados em falha obrigatória definitiva neste ciclo (B2)
	resolvidosPorID        map[int64]bool     // job_ids vistos explicitamente como não-falhos, opcionais ou transitórios
	ativas                 []TentativaAtivaCI // conjunto ativo mais recente confirmado neste ciclo (para substituição individual)
}

func (o *ObservadorCI) agora() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *ObservadorCI) agoraISO() string {
	return o.agora().UTC().Format(time.RFC3339)
}

func (o *ObservadorCI) leitor() LeitorCI {
	if o.Leitor != nil {
		return o.Leitor
	}
	return LeitorCIFerramentas{F: o.F}
}

func (o *ObservadorCI) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// Ciclo executa uma rodada do observador consolidado:
//  1. Deduplica assinaturas ativas desta máquina por (forja, instancia, projeto, mr_iid).
//  2. Faz um único fluxo de consultas por alvo, atualizando a observação e gravando sinais novos.
//  3. Entrega avisos pendentes somente quando o alvo foi confirmado neste ciclo com o mesmo
//     (SHA, pipeline, job_id) ainda ativo e falhado; invalida entregas superadas e suspende em erro de acesso.
func (o *ObservadorCI) Ciclo(ctx context.Context) error {
	assinaturas, err := o.St.ListarAssinaturasCI(ctx, central.FiltroAssinaturasCI{SoAtivas: true, SoDaqui: true})
	if err != nil {
		return err
	}
	grupos := map[chaveAlvoCI][]central.AssinaturaCI{}
	var ordem []chaveAlvoCI
	for _, a := range assinaturas {
		k := chaveAlvoCI{a.Forja, strings.ToLower(strings.TrimSpace(a.Instancia)), a.Projeto, a.MRIID}
		if _, ok := grupos[k]; !ok {
			ordem = append(ordem, k)
		}
		grupos[k] = append(grupos[k], a)
	}
	confirmados := map[chaveAlvoCI]estadoConfirmadoAlvo{}
	var primeiroErro error
	for _, k := range ordem {
		if ctx.Err() != nil {
			break
		}
		lista := grupos[k]
		alvo, err := AlvoCIDeURL(lista[0].MRURL)
		if err != nil {
			alvo = AlvoCI{Forja: k.forja, Host: k.instancia, Projeto: k.projeto, MRIID: k.mrIID, MRURL: lista[0].MRURL}
		}
		est, err := o.observarAlvo(ctx, alvo, lista)
		confirmados[k] = est
		if err != nil {
			o.logf("ci %s %s/%s#%d: %v", alvo.Forja, alvo.Host, alvo.Projeto, alvo.MRIID, err)
			if primeiroErro == nil {
				primeiroErro = err
			}
		}
	}
	if err := o.entregarAvisosPendentes(ctx, confirmados); err != nil {
		o.logf("ci entregas: %v", err)
		if primeiroErro == nil {
			primeiroErro = err
		}
	}
	return primeiroErro
}

func erroHTTPDe(err error) (codigo, msg string, status *int) {
	if err == nil {
		return "", "", nil
	}
	var eh *ErroHTTPCI
	if errors.As(err, &eh) {
		var st *int
		if eh.StatusHTTP > 0 {
			v := eh.StatusHTTP
			st = &v
		}
		return eh.Codigo, eh.Error(), st
	}
	f := comoFalha(err)
	return f.Codigo, f.Mensagem, nil
}

func menorInicioJobs(jobs []JobCI) *string {
	var menor time.Time
	var str string
	for _, j := range jobs {
		if j.StartedAt == nil || *j.StartedAt == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, *j.StartedAt)
		if err != nil {
			continue
		}
		if str == "" || t.Before(menor) {
			menor = t
			str = *j.StartedAt
		}
	}
	if str == "" {
		return nil
	}
	return &str
}

func maiorFimJobs(jobs []JobCI) *string {
	var maior time.Time
	var str string
	for _, j := range jobs {
		if j.FinishedAt == nil || *j.FinishedAt == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, *j.FinishedAt)
		if err != nil {
			continue
		}
		if str == "" || t.After(maior) {
			maior = t
			str = *j.FinishedAt
		}
	}
	if str == "" {
		return nil
	}
	return &str
}

func jobInteressaAssinantes(job string, assinaturas []central.AssinaturaCI) bool {
	if len(assinaturas) == 0 {
		return true
	}
	for _, a := range assinaturas {
		if strings.TrimSpace(a.JobsObrigatorios) == "" {
			return true
		}
		for _, item := range strings.Split(a.JobsObrigatorios, ",") {
			if strings.TrimSpace(item) == job {
				return true
			}
		}
	}
	return false
}

// falhaObrigatoriaDefinitiva verifica se um job ativo possui dados suficientes para ser classificado
// como falha obrigatória não transitória (S1).
func falhaObrigatoriaDefinitiva(forja string, j JobCI) bool {
	if j.Status != "failed" || j.AllowFailure || j.Retried {
		return false
	}
	if forja == central.ForjaGitLab && strings.TrimSpace(j.FailureReason) == "" {
		// Sem failure_reason no GitLab não é possível descartar falha transitória: não alerta.
		return false
	}
	return !FalhaTransitoriaCI(j.FailureReason)
}

func (o *ObservadorCI) observarAlvo(ctx context.Context, alvo AlvoCI, assinaturas []central.AssinaturaCI) (estadoConfirmadoAlvo, error) {
	l := o.leitor()
	mr, err := l.LerMR(ctx, alvo)
	if err != nil {
		// Erro de leitura/acesso da MR: confirmado=false suspende entregas pendentes (S2).
		return estadoConfirmadoAlvo{confirmado: false}, err
	}
	if mr.HeadPipeline == nil || mr.HeadPipeline.SHA != mr.SHA {
		// Head novo ainda sem pipeline correspondente: confirma o novo SHA (invalida avisos do SHA antigo).
		return estadoConfirmadoAlvo{confirmado: true, forja: alvo.Forja, sha: mr.SHA, pipelineID: 0, falhasConfirmadasPorID: map[int64]bool{}, resolvidosPorID: map[int64]bool{}}, nil
	}
	p := mr.HeadPipeline
	obsBase := central.ObservacaoCI{
		Forja:              alvo.Forja,
		Instancia:          alvo.Host,
		Projeto:            mr.Projeto,
		ProjectID:          mr.ProjectID,
		MRIID:              alvo.MRIID,
		MRURL:              mr.MRURL,
		SHA:                mr.SHA,
		PipelineID:         p.ID,
		PipelineSource:     p.Source,
		PipelineStatus:     p.Status,
		PipelineURL:        p.WebURL,
		EstadoAceite:       central.EstadoAceitePendente,
		PipelineCriadaEm:   p.CreatedAt,
		PipelineIniciadaEm: p.StartedAt,
	}

	if alvo.Forja == central.ForjaGitLab {
		if p.Source == "" {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = fmt.Sprintf("origem da pipeline #%d ausente", p.ID)
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
		if p.Source != "merge_request_event" {
			// Pipeline externa (external / external_pull_request_event) ou push nunca aceita nem emite sinal.
			obsBase.EstadoAceite = central.EstadoAceitePendente
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return estadoConfirmadoAlvo{confirmado: true, forja: alvo.Forja, sha: mr.SHA, pipelineID: p.ID, falhasConfirmadasPorID: map[int64]bool{}, resolvidosPorID: map[int64]bool{}}, err
		}
	}

	jobs, err := l.LerJobs(ctx, alvo, p.ID, mr.SHA)
	if err != nil {
		cod, msg, stHTTP := erroHTTPDe(err)
		obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
		obsBase.UltimoErroCodigo = cod
		obsBase.UltimoErroMensagem = msg
		obsBase.UltimoErroHTTP = stHTTP
		_, regErr := o.St.RegistrarObservacaoCI(ctx, obsBase)
		if regErr != nil {
			return estadoConfirmadoAlvo{confirmado: false}, regErr
		}
		return estadoConfirmadoAlvo{confirmado: false}, err
	}

	// No GitHub, persiste o histórico completo de todos os check-runs (verdes, em curso e falhos)
	// por job_id imutável e enriquece a lista ATUAL com os campos canônicos já conhecidos e não
	// conflitantes do histórico antes de agrupar tentativas ativas, derivar status ou emitir avisos (B1 R20).
	var conflitoIdentPorID map[int64]bool
	if alvo.Forja == central.ForjaGitHub && len(jobs) > 0 {
		var err error
		jobs, conflitoIdentPorID, err = o.registrarEEnriquecerChecksGitHub(ctx, alvo, obsBase, jobs)
		if err != nil {
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
	}

	if obsBase.PipelineIniciadaEm == nil {
		obsBase.PipelineIniciadaEm = menorInicioJobs(jobs)
	}

	ativas := ResumirTentativasAtivasForja(alvo.Forja, jobs)

	// No GitHub, o status consolidado da "pipeline" do commit deriva dos check-runs ativos.
	if alvo.Forja == central.ForjaGitHub {
		obsBase.PipelineStatus = derivarStatusGitHub(ativas)
		p.Status = obsBase.PipelineStatus
	}

	est := estadoConfirmadoAlvo{
		confirmado:             true,
		forja:                  alvo.Forja,
		sha:                    mr.SHA,
		pipelineID:             p.ID,
		falhasConfirmadasPorID: map[int64]bool{},
		resolvidosPorID:        map[int64]bool{},
		ativas:                 ativas,
	}
	// Jobs que já não estão em falha definitiva na listagem atual (ex.: virou success,
	// allow_failure=true ou falha transitória explícita) têm evidência positiva de resolução por ID.
	marcarResolvidosDe := func(lista []TentativaAtivaCI) {
		for _, a := range lista {
			j := a.Job
			if j.Status != "failed" || j.AllowFailure || FalhaTransitoriaCI(j.FailureReason) {
				est.resolvidosPorID[j.ID] = true
			}
		}
	}
	marcarResolvidosDe(ativas)

	switch p.Status {
	case "success":
		err := o.avaliarAceite(ctx, alvo, mr, obsBase, obrigatoriosDeclarados(assinaturas), jobs, ativas)
		return est, err
	case "failed", "canceled", "skipped", "manual":
		resFalhas, err := o.avaliarFalhasObrigatorias(ctx, alvo, mr, obsBase, assinaturas, ativas, conflitoIdentPorID)
		if err != nil {
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
		for id := range resFalhas.falhasConfirmadasPorID {
			est.falhasConfirmadasPorID[id] = true
		}
		for id := range resFalhas.resolvidosPorID {
			est.resolvidosPorID[id] = true
		}
		if resFalhas.ativasConf != nil {
			est.ativas = resFalhas.ativasConf
		}
		// B1 R20: se todas as falhas detectadas na lista atual pertencem a checks em conflito de
		// identidade, suspende em inconclusivo sem gravar reprovada nem emitir alerta indevido.
		if resFalhas.conflitoIdentidade && len(resFalhas.falhasConfirmadasPorID) == 0 {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = "inconsistência: check-run em conflito de identidade no escopo"
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return est, err
		}
		// S3 / B1 R20: se a leitura inicial ou a confirmação revelar retry/job obrigatório ativo ou
		// se a confirmação no GitHub já comprovou a substituição da falha por retry verde, descarta
		// o desfecho terminal antigo e mantém observação pendente até nova leitura consistente.
		if resFalhas.descartado || resFalhas.temJobAtivo || resFalhas.falhaResolvidaNaConf || temJobObrigatorioAtivo(ativas) {
			obsBase.EstadoAceite = central.EstadoAceitePendente
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return est, err
		}
		// Revalida MR antes de registrar desfecho terminal.
		ok, err := o.revalidarMR(ctx, alvo, mr, "terminal")
		if err != nil {
			cod, msg, stHTTP := erroHTTPDe(err)
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = cod
			obsBase.UltimoErroMensagem = msg
			obsBase.UltimoErroHTTP = stHTTP
			_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
		if !ok {
			return estadoConfirmadoAlvo{confirmado: false}, nil
		}
		agora := o.agoraISO()
		obsBase.EstadoAceite = central.EstadoAceiteReprovada
		obsBase.PipelineFinalizadaEm = p.FinishedAt
		if obsBase.PipelineFinalizadaEm == nil {
			obsBase.PipelineFinalizadaEm = maiorFimJobs(jobs)
		}
		obsBase.TerminoEm = &agora
		if cq, ok := acharJobAtivo(ativas, "check-quality"); ok {
			obsBase.CheckQualityStatus = cq.Job.Status
		}
		_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return est, err
	default:
		// Pipeline em execução (running, pending, ...): NÃO preenche PipelineFinalizadaEm (S5).
		if _, err := o.St.RegistrarObservacaoCI(ctx, obsBase); err != nil {
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
		resFalhas, err := o.avaliarFalhasObrigatorias(ctx, alvo, mr, obsBase, assinaturas, ativas, conflitoIdentPorID)
		if err != nil {
			return estadoConfirmadoAlvo{confirmado: false}, err
		}
		for id := range resFalhas.falhasConfirmadasPorID {
			est.falhasConfirmadasPorID[id] = true
		}
		for id := range resFalhas.resolvidosPorID {
			est.resolvidosPorID[id] = true
		}
		if resFalhas.ativasConf != nil {
			est.ativas = resFalhas.ativasConf
		}
		if resFalhas.descartado {
			return estadoConfirmadoAlvo{confirmado: false}, nil
		}
		return est, nil
	}
}

func derivarStatusGitHub(ativas []TentativaAtivaCI) string {
	if len(ativas) == 0 {
		return "pending"
	}
	temFalha := false
	temAtivo := false
	for _, a := range ativas {
		switch {
		case a.Job.Status == "failed" || a.Job.Status == "canceled":
			temFalha = true
		case JobStatusAtivoCI(a.Job.Status):
			temAtivo = true
		}
	}
	if temAtivo {
		return "running"
	}
	if temFalha {
		return "failed"
	}
	return "success"
}

func acharJobAtivo(ativas []TentativaAtivaCI, nome string) (TentativaAtivaCI, bool) {
	for _, a := range ativas {
		if a.Job.Name == nome && !a.Job.Retried {
			return a, true
		}
	}
	return TentativaAtivaCI{}, false
}

func temJobObrigatorioAtivo(ativas []TentativaAtivaCI) bool {
	for _, a := range ativas {
		if a.Job.AllowFailure || a.Job.Retried {
			continue
		}
		if JobStatusAtivoCI(a.Job.Status) {
			return true
		}
	}
	return false
}

type resultadoAvaliacaoFalhas struct {
	falhasConfirmadasPorID map[int64]bool
	resolvidosPorID        map[int64]bool
	ativasConf             []TentativaAtivaCI
	temJobAtivo            bool
	falhaResolvidaNaConf   bool
	conflitoIdentidade     bool
	descartado             bool
}

// avaliarFalhasObrigatorias identifica falhas obrigatórias não transitórias, revalida a MR e faz a
// segunda consulta de jobs para confirmar cada tentativa ativa por job_id e reclassificar a falha
// antes de gravar sinais (S1/B2). Acumula TODOS os IDs confirmados sem sobrescrever homônimos.
func (o *ObservadorCI) avaliarFalhasObrigatorias(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
	assinaturas []central.AssinaturaCI,
	ativas []TentativaAtivaCI,
	conflitoIdentInicial map[int64]bool,
) (resultadoAvaliacaoFalhas, error) {
	res := resultadoAvaliacaoFalhas{
		falhasConfirmadasPorID: map[int64]bool{},
		resolvidosPorID:        map[int64]bool{},
	}
	var candidatas []TentativaAtivaCI
	for _, a := range ativas {
		if !falhaObrigatoriaDefinitiva(alvo.Forja, a.Job) {
			continue
		}
		if conflitoIdentInicial[a.Job.ID] {
			res.conflitoIdentidade = true
			continue
		}
		if !jobInteressaAssinantes(a.Job.Name, assinaturas) {
			continue
		}
		candidatas = append(candidatas, a)
	}
	if len(candidatas) == 0 {
		return res, nil
	}

	// 1. Revalida MR antes de emitir sinais: push ou mudança de status descarta o snapshot antigo.
	ok, err := o.revalidarMR(ctx, alvo, mr, "sinal")
	if err != nil {
		cod, msg, stHTTP := erroHTTPDe(err)
		obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
		obsBase.UltimoErroCodigo = cod
		obsBase.UltimoErroMensagem = msg
		obsBase.UltimoErroHTTP = stHTTP
		_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return res, err
	}
	if !ok {
		res.descartado = true
		return res, nil
	}

	// 2. Segunda consulta de jobs: confirma que cada candidato segue sendo a tentativa ativa
	//    (sem retry superando o job_id) e RECLASSIFICA obrigatoriedade e natureza da falha (S1).
	//    Se esta consulta falhar, CONSERVA o erro HTTP real dela.
	jobsConf, err := o.leitor().LerJobs(ctx, alvo, mr.HeadPipeline.ID, mr.SHA)
	if err != nil {
		cod, msg, stHTTP := erroHTTPDe(err)
		obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
		obsBase.UltimoErroCodigo = cod
		obsBase.UltimoErroMensagem = msg
		obsBase.UltimoErroHTTP = stHTTP
		_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return res, err
	}
	var conflitoIdentConf map[int64]bool
	if alvo.Forja == central.ForjaGitHub && len(jobsConf) > 0 {
		var err error
		jobsConf, conflitoIdentConf, err = o.registrarEEnriquecerChecksGitHub(ctx, alvo, obsBase, jobsConf)
		if err != nil {
			return res, err
		}
	}
	ativasConf := ResumirTentativasAtivasForja(alvo.Forja, jobsConf)
	res.ativasConf = ativasConf
	res.temJobAtivo = temJobObrigatorioAtivo(ativasConf)
	if alvo.Forja == central.ForjaGitHub && len(ativasConf) > 0 && derivarStatusGitHub(ativasConf) == "success" {
		res.falhaResolvidaNaConf = true
	}
	porID := map[int64]TentativaAtivaCI{}
	for _, a := range ativasConf {
		porID[a.Job.ID] = a
		if a.Job.Status != "failed" || a.Job.AllowFailure || FalhaTransitoriaCI(a.Job.FailureReason) {
			res.resolvidosPorID[a.Job.ID] = true
		}
	}

	for _, c := range candidatas {
		chave := chaveDeJob(c.Job)
		atual, existeID := porID[c.Job.ID]
		if !existeID {
			// Confirmação não trouxe o mesmo job_id: se foi substituído por retry válido em ativasConf,
			// entregarAvisosPendentes cancelará via sinalSubstituidoPorJob; se foi resposta vazia/parcial, suspende (S2).
			continue
		}
		if conflitoIdentConf[atual.Job.ID] {
			res.conflitoIdentidade = true
			continue
		}
		if atual.Job.Status != "failed" || atual.Job.AllowFailure || atual.Job.Retried || FalhaTransitoriaCI(atual.Job.FailureReason) {
			res.resolvidosPorID[atual.Job.ID] = true
			continue
		}
		if !falhaObrigatoriaDefinitiva(alvo.Forja, atual.Job) {
			// Ex.: status=failed no GitLab sem failure_reason -> classificação incerta: suspende, NÃO cancela (S2).
			continue
		}
		res.falhasConfirmadasPorID[atual.Job.ID] = true
		var reason *string
		if atual.Job.FailureReason != "" {
			r := atual.Job.FailureReason
			reason = &r
		}
		_, _, err := o.St.RegistrarSinalCI(ctx, central.SinalCI{
			Tipo:                  central.TipoSinalFalhaObrigatoria,
			DiagnosticoAntecipado: true,
			Aceite:                false,
			Forja:                 alvo.Forja,
			Instancia:             alvo.Host,
			Projeto:               mr.Projeto,
			ProjectID:             mr.ProjectID,
			MRIID:                 alvo.MRIID,
			MRURL:                 mr.MRURL,
			PipelineID:            mr.HeadPipeline.ID,
			PipelineStatus:        mr.HeadPipeline.Status,
			PipelineSource:        mr.HeadPipeline.Source,
			Job:                   atual.Job.Name,
			Produtor:              chave.Produtor,
			ExternalID:            atual.Job.ExternalID,
			JobID:                 atual.Job.ID,
			Tentativa:             atual.Tentativa,
			SHA:                   mr.SHA,
			Status:                atual.Job.Status,
			FailureReason:         reason,
			AllowFailure:          false,
			WebURL:                atual.Job.WebURL,
			IniciadoEm:            atual.Job.StartedAt,
			FinalizadoEm:          atual.Job.FinishedAt,
			DetectadoEm:           o.agoraISO(),
		})
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

func (o *ObservadorCI) avaliarAceite(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
	obrigatorios []string,
	jobs []JobCI,
	ativas []TentativaAtivaCI,
) error {
	falhasPersistidas, err := o.falhasObrigatoriasPersistidas(ctx, alvo, mr, obsBase)
	if err != nil {
		return err
	}

	for passo := 0; passo < 3; passo++ {
		if alvo.Forja == central.ForjaGitHub {
			pend, motivo, err := o.verificarCadeiasHistoricoGitHub(ctx, alvo, mr, obsBase, ativas, falhasPersistidas)
			if err != nil {
				return err
			}
			if pend {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if motivo != "" {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = motivo
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
		} else {
			if pend, motivo := verificarFalhasPersistidasResolvidas(alvo.Forja, ativas, falhasPersistidas); pend {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			} else if motivo != "" {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = motivo
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
		}
		if motivo := verificarObrigatoriosDeclarados(ativas, obrigatorios); motivo != "" {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = motivo
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}

		for _, a := range ativas {
			j := a.Job
			if j.AllowFailure || j.Retried {
				continue
			}
			if JobStatusAtivoCI(j.Status) {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if !JobStatusTerminalValidoAceite(j.Status) {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = fmt.Sprintf("inconsistência: pipeline #%d success com job obrigatório %s em status %q", mr.HeadPipeline.ID, j.Name, j.Status)
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
		}

		if alvo.Forja == central.ForjaGitHub {
			if len(ativas) == 0 {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			ok, err := o.revalidarMR(ctx, alvo, mr, "aceite")
			if err != nil {
				cod, msg, stHTTP := erroHTTPDe(err)
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = cod
				obsBase.UltimoErroMensagem = msg
				obsBase.UltimoErroHTTP = stHTTP
				_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if !ok {
				return nil
			}
			// B1 (R8): simetria com GitLab — exige segunda leitura paginada consistente dos check-runs
			// após revalidar o head da PR, reconfirmando falhas persistidas e tentativas ativas.
			jobsConf, err := o.leitor().LerJobs(ctx, alvo, mr.HeadPipeline.ID, mr.SHA)
			if err != nil {
				cod, msg, stHTTP := erroHTTPDe(err)
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = cod
				obsBase.UltimoErroMensagem = msg
				obsBase.UltimoErroHTTP = stHTTP
				_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if len(jobsConf) > 0 {
				var err error
				jobsConf, _, err = o.registrarEEnriquecerChecksGitHub(ctx, alvo, obsBase, jobsConf)
				if err != nil {
					return err
				}
			}
			ativasConf := ResumirTentativasAtivasForja(alvo.Forja, jobsConf)
			pendConf, motivoConf, err := o.verificarCadeiasHistoricoGitHub(ctx, alvo, mr, obsBase, ativasConf, falhasPersistidas)
			if err != nil {
				return err
			}
			if pendConf {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if motivoConf != "" {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = motivoConf
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if len(ativasConf) == 0 || temJobObrigatorioAtivo(ativasConf) {
				obsBase.EstadoAceite = central.EstadoAceitePendente
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if motivo := verificarObrigatoriosDeclarados(ativasConf, obrigatorios); motivo != "" {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = motivo
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if !todosObrigatoriosTerminaisValidos(ativasConf) {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = "inconsistência: check-run obrigatório falhou ou mudou de status na confirmação do GitHub"
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if iguais, motivo := conjuntosAtivosIguais(ativas, ativasConf); !iguais {
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = ErrRespostaInvalida
				obsBase.UltimoErroMensagem = motivo
				_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			agora := o.agoraISO()
			obsBase.EstadoAceite = central.EstadoAceiteAceita
			obsBase.PipelineFinalizadaEm = mr.HeadPipeline.FinishedAt
			if obsBase.PipelineFinalizadaEm == nil {
				obsBase.PipelineFinalizadaEm = maiorFimJobs(jobsConf)
			}
			obsBase.TerminoEm = &agora
			_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}

		// GitLab: exige check-quality mais recente em success + trace com evidência de análise efetiva.
		cq, existe := acharJobAtivo(ativas, "check-quality")
		if !existe || cq.Job.Status != "success" {
			ok, err := o.revalidarMR(ctx, alvo, mr, "terminal")
			if err != nil {
				cod, msg, stHTTP := erroHTTPDe(err)
				obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
				obsBase.UltimoErroCodigo = cod
				obsBase.UltimoErroMensagem = msg
				obsBase.UltimoErroHTTP = stHTTP
				_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
				return err
			}
			if !ok {
				return nil
			}
			agora := o.agoraISO()
			obsBase.EstadoAceite = central.EstadoAceiteReprovada
			obsBase.PipelineFinalizadaEm = mr.HeadPipeline.FinishedAt
			if obsBase.PipelineFinalizadaEm == nil {
				obsBase.PipelineFinalizadaEm = maiorFimJobs(jobs)
			}
			obsBase.TerminoEm = &agora
			if existe {
				obsBase.CheckQualityStatus = cq.Job.Status
			} else {
				obsBase.CheckQualityStatus = "ausente"
			}
			_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}

		obsBase.CheckQualityStatus = cq.Job.Status
		trace, err := o.leitor().LerTrace(ctx, alvo, cq.Job.ID)
		if err != nil {
			cod, msg, stHTTP := erroHTTPDe(err)
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = cod
			obsBase.UltimoErroMensagem = msg
			obsBase.UltimoErroHTTP = stHTTP
			_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}

		estadoTrace, evidencia, traceErr := AnalisarTraceCheckQuality(trace)
		if traceErr != nil {
			cod, msg, stHTTP := erroHTTPDe(traceErr)
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = cod
			obsBase.UltimoErroMensagem = msg
			obsBase.UltimoErroHTTP = stHTTP
			_, regErr := o.St.RegistrarObservacaoCI(ctx, obsBase)
			if regErr != nil {
				return regErr
			}
			return traceErr
		}

		// Revalidação final da MR antes de conceder aceite (ou sem_analise).
		ok, err := o.revalidarMR(ctx, alvo, mr, "aceite")
		if err != nil {
			cod, msg, stHTTP := erroHTTPDe(err)
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = cod
			obsBase.UltimoErroMensagem = msg
			obsBase.UltimoErroHTTP = stHTTP
			_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}
		if !ok {
			return nil
		}

		// B3: reconfirma os jobs da pipeline após ler o trace para garantir que check-quality (e os
		// demais jobs obrigatórios) não sofreram retry entre a listagem inicial e a decisão.
		jobsConf, err := o.leitor().LerJobs(ctx, alvo, mr.HeadPipeline.ID, mr.SHA)
		if err != nil {
			cod, msg, stHTTP := erroHTTPDe(err)
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = cod
			obsBase.UltimoErroMensagem = msg
			obsBase.UltimoErroHTTP = stHTTP
			_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}
		ativasConf := ResumirTentativasAtivasForja(alvo.Forja, jobsConf)
		if pend, motivo := verificarFalhasPersistidasResolvidas(alvo.Forja, ativasConf, falhasPersistidas); pend {
			obsBase.EstadoAceite = central.EstadoAceitePendente
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		} else if motivo != "" {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = motivo
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}
		if motivo := verificarObrigatoriosDeclarados(ativasConf, obrigatorios); motivo != "" {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = motivo
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}
		cqConf, existeConf := acharJobAtivo(ativasConf, "check-quality")
		if !existeConf || cqConf.Job.ID != cq.Job.ID || cqConf.Job.Status != "success" || !todosObrigatoriosTerminaisValidos(ativasConf) {
			// Tentativa ativa mudou (ex.: retry 501 -> 502) ou outro job mudou: reinicia avaliação!
			jobs = jobsConf
			ativas = ativasConf
			continue
		}

		agora := o.agoraISO()
		obsBase.EstadoAceite = estadoTrace
		obsBase.CheckQualityEvidencia = evidencia
		obsBase.PipelineFinalizadaEm = mr.HeadPipeline.FinishedAt
		if obsBase.PipelineFinalizadaEm == nil {
			obsBase.PipelineFinalizadaEm = maiorFimJobs(jobsConf)
		}
		obsBase.TerminoEm = &agora
		_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return err
	}
	// Se continuou mudando em 3 passadas seguidas, mantém pendente para o próximo ciclo.
	obsBase.EstadoAceite = central.EstadoAceitePendente
	_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
	return err
}

func todosObrigatoriosTerminaisValidos(ativas []TentativaAtivaCI) bool {
	for _, a := range ativas {
		if a.Job.AllowFailure || a.Job.Retried {
			continue
		}
		if !JobStatusTerminalValidoAceite(a.Job.Status) {
			return false
		}
	}
	return true
}

// falhasObrigatoriasPersistidas carrega TODOS os sinais de falhas obrigatórias já confirmadas no
// banco para o mesmo contexto (dono, máquina, forja, instância, projeto, MR, SHA, pipeline) de forma
// estritamente somente leitura, sem reduzir por nome/produtor (B1/S1 R12).
func (o *ObservadorCI) falhasObrigatoriasPersistidas(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
) ([]central.SinalCI, error) {
	var pid int64
	if mr.HeadPipeline != nil {
		pid = mr.HeadPipeline.ID
	}
	sinais, err := o.St.ListarSinaisCI(ctx, central.FiltroSinaisCI{
		Forja:      alvo.Forja,
		Instancia:  obsBase.Instancia,
		Projeto:    alvo.Projeto,
		MRIID:      alvo.MRIID,
		SHA:        mr.SHA,
		PipelineID: pid,
		SoDaqui:    true,
	})
	if err != nil {
		return nil, err
	}
	var out []central.SinalCI
	for _, s := range sinais {
		if s.AllowFailure || s.Job == "" || s.JobID <= 0 {
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

// sinalSubstituidoPorJob verifica se um job/check-run `candidato` na listagem atual comprova a
// substituição individual de um sinal persistido `sig`, usando a mesma relação de substituição do
// ciclo vivo (B1/S1 R12):
//   - GitLab: `candidato.ID > sig.JobID` com mesmo nome literal e produtor.
//   - GitHub: `candidato.ID > sig.JobID`, mesmo nome literal, mesmo produtor/suite e mesmo
//     `external_id`; se qualquer dos dois possuir timestamp (`sig.FinalizadoEm` ou `candidato.StartedAt`),
//     exige ambos em RFC 3339 válido com `candidato.StartedAt >= sig.FinalizadoEm` (sem sobreposição).
//     Checks independentes com `external_id` distinto ou sobrepostos nunca substituem `sig`.
func sinalSubstituidoPorJob(forja string, sig central.SinalCI, candidato JobCI) bool {
	if sig.ConflitoIdentidade {
		return false
	}
	if candidato.ID <= sig.JobID {
		return false
	}
	if strings.TrimSpace(candidato.Name) != strings.TrimSpace(sig.Job) {
		return false
	}
	if forja != central.ForjaGitHub {
		return central.NormalizarProdutorCI(ProdutorJob(candidato)) == central.NormalizarProdutorCI(sig.Produtor)
	}
	if !central.ProdutoresSubstituiveisCI(sig.Produtor, ProdutorJob(candidato)) {
		return false
	}
	if strings.TrimSpace(candidato.ExternalID) != strings.TrimSpace(sig.ExternalID) {
		return false
	}
	temFimSig := sig.FinalizadoEm != nil && strings.TrimSpace(*sig.FinalizadoEm) != ""
	temIniCand := candidato.StartedAt != nil && strings.TrimSpace(*candidato.StartedAt) != ""
	if temFimSig || temIniCand {
		if !temFimSig || !temIniCand {
			return false
		}
		tFimSig, _, okSig := central.ParseInstanteCI(*sig.FinalizadoEm)
		tIniCand, _, okCand := central.ParseInstanteCI(*candidato.StartedAt)
		if !okSig || !okCand {
			return false
		}
		return !tIniCand.Before(tFimSig)
	}
	return true
}

func sinalSubstituidoEmAtivas(forja string, sig central.SinalCI, ativas []TentativaAtivaCI) bool {
	for _, a := range ativas {
		if sinalSubstituidoPorJob(forja, sig, a.Job) {
			return true
		}
	}
	return false
}

// verificarFalhasPersistidasResolvidas exige prova individual de substituição e conclusão com êxito
// para CADA falha obrigatória persistida, sem bloquear por checks independentes verdes de ID menor
// e sem aceitar omissão ou check alheio de ID maior (B1/S1 R12).
func verificarFalhasPersistidasResolvidas(forja string, ativas []TentativaAtivaCI, falhas []central.SinalCI) (pendente bool, motivo string) {
	if len(falhas) == 0 {
		return false, ""
	}
	presentesPorID := map[int64]TentativaAtivaCI{}
	for _, a := range ativas {
		presentesPorID[a.Job.ID] = a
	}
	for _, sig := range falhas {
		if atual, aindaPresente := presentesPorID[sig.JobID]; aindaPresente {
			if JobStatusAtivoCI(atual.Job.Status) {
				pendente = true
				continue
			}
			return false, fmt.Sprintf("inconsistência: falha obrigatória confirmada do job %q (id %d) ainda presente sem substituição", sig.Job, sig.JobID)
		}
		resolvida := false
		emCurso := false
		for _, a := range ativas {
			if !sinalSubstituidoPorJob(forja, sig, a.Job) {
				continue
			}
			if JobStatusAtivoCI(a.Job.Status) {
				emCurso = true
				continue
			}
			if a.Job.Status == "success" && !a.Job.Retried {
				resolvida = true
				break
			}
			return false, fmt.Sprintf("inconsistência: substituto do job %q (id %d -> %d) não concluiu com êxito (%q)", sig.Job, sig.JobID, a.Job.ID, a.Job.Status)
		}
		if emCurso && !resolvida {
			pendente = true
			continue
		}
		if !resolvida {
			return false, fmt.Sprintf("inconsistência: falha obrigatória confirmada do job %q (produtor %q, external_id %q, id %d) sem substituição comprovada na listagem", sig.Job, sig.Produtor, sig.ExternalID, sig.JobID)
		}
	}
	return pendente, ""
}

func jobsParaChecksCI(obs central.ObservacaoCI, jobs []JobCI) []central.CheckCI {
	out := make([]central.CheckCI, 0, len(jobs))
	for _, j := range jobs {
		var reason *string
		if j.FailureReason != "" {
			r := j.FailureReason
			reason = &r
		}
		out = append(out, central.CheckCI{
			Forja:         obs.Forja,
			Instancia:     obs.Instancia,
			Projeto:       obs.Projeto,
			MRIID:         obs.MRIID,
			SHA:           obs.SHA,
			PipelineID:    obs.PipelineID,
			Job:           strings.TrimSpace(j.Name),
			Produtor:      ProdutorJob(j),
			ExternalID:    strings.TrimSpace(j.ExternalID),
			JobID:         j.ID,
			Status:        strings.TrimSpace(j.Status),
			FailureReason: reason,
			AllowFailure:  j.AllowFailure,
			WebURL:        j.WebURL,
			IniciadoEm:    j.StartedAt,
			FinalizadoEm:  j.FinishedAt,
		})
	}
	return out
}

// registrarEEnriquecerChecksGitHub persiste o lote atual em ci_check e enriquece APENAS os checks
// presentes na lista atual `jobs` (por job_id no mesmo escopo dono/máquina/PR/SHA/pipeline) com os
// campos canônicos já conhecidos e não conflitantes do histórico (B1 R20):
//   - nunca acrescenta checks ausentes da leitura atual;
//   - nunca usa metadados de outro job_id nem de registro com ConflitoIdentidade;
//   - devolve também os job_ids presentes que estão em ConflitoIdentidade para impedir alertas indevidos.
func (o *ObservadorCI) registrarEEnriquecerChecksGitHub(
	ctx context.Context,
	alvo AlvoCI,
	obsBase central.ObservacaoCI,
	jobs []JobCI,
) ([]JobCI, map[int64]bool, error) {
	if alvo.Forja != central.ForjaGitHub || len(jobs) == 0 {
		return jobs, nil, nil
	}
	if err := o.St.RegistrarChecksCI(ctx, obsBase, jobsParaChecksCI(obsBase, jobs)); err != nil {
		return nil, nil, err
	}
	hist, err := o.St.ListarChecksCI(ctx, central.FiltroSinaisCI{
		Forja:      alvo.Forja,
		Instancia:  obsBase.Instancia,
		Projeto:    alvo.Projeto,
		MRIID:      alvo.MRIID,
		SHA:        obsBase.SHA,
		PipelineID: obsBase.PipelineID,
		SoDaqui:    true,
	})
	if err != nil {
		return nil, nil, err
	}
	porID := make(map[int64]central.CheckCI, len(hist))
	for _, h := range hist {
		porID[h.JobID] = h
	}
	conflitoIdent := map[int64]bool{}
	enriquecidos := make([]JobCI, len(jobs))
	for i, j := range jobs {
		out := j
		if h, ok := porID[j.ID]; ok {
			if h.ConflitoIdentidade {
				conflitoIdent[j.ID] = true
			} else {
				appID, suiteID := central.ExtrairAppESuiteProdutorCI(h.Produtor)
				if out.AppID == 0 && appID > 0 {
					out.AppID = appID
				}
				if out.SuiteID == 0 && suiteID > 0 {
					out.SuiteID = suiteID
				}
				if strings.TrimSpace(out.ExternalID) == "" && strings.TrimSpace(h.ExternalID) != "" {
					out.ExternalID = h.ExternalID
				}
				if (out.StartedAt == nil || strings.TrimSpace(*out.StartedAt) == "") && h.IniciadoEm != nil && strings.TrimSpace(*h.IniciadoEm) != "" {
					v := *h.IniciadoEm
					out.StartedAt = &v
				}
				if (out.FinishedAt == nil || strings.TrimSpace(*out.FinishedAt) == "") && h.FinalizadoEm != nil && strings.TrimSpace(*h.FinalizadoEm) != "" {
					v := *h.FinalizadoEm
					out.FinishedAt = &v
				}
			}
		}
		enriquecidos[i] = out
	}
	return enriquecidos, conflitoIdent, nil
}

type checkHistItem struct {
	ID                 int64
	Nome               string
	Produtor           string
	ExternalID         string
	Status             string
	AllowFailure       bool
	IniciadoEm         string
	FinalizadoEm       string
	VistoLote          int64
	UltimoLote         int64
	Conflito           bool
	ConflitoIdentidade bool
}

// checkHistSubstitui aplica a regra unificada de substituição de cadeias no histórico GitHub (R13–R16):
//   - Se qualquer dos dois possui conflito de identidade (ConflitoIdentidade), NUNCA substitui nem
//     serve de prova de substituição (B1 R16).
//   - Exige novo.ID > ult.ID, mesmo nome literal, mesmo produtor/suite, mesmo external_id e ult já concluído.
//   - Havendo timestamp em qualquer dos dois (ult.FinalizadoEm ou novo.IniciadoEm), exige ambos válidos em
//     RFC 3339Nano e novo.IniciadoEm >= ult.FinalizadoEm (sem sobreposição).
//   - Sem timestamps em ambos, NUNCA substitui se coexistiram em qualquer lote (novo.VistoLote <= ult.UltimoLote)
//     ou se ult ainda está presente na leitura atual (B1 R12/R14).
func checkHistSubstitui(ult, novo checkHistItem, presentesAgora map[int64]bool) bool {
	if ult.ConflitoIdentidade || novo.ConflitoIdentidade {
		return false
	}
	if novo.ID <= ult.ID {
		return false
	}
	if ult.Nome != novo.Nome ||
		!central.ProdutoresSubstituiveisCI(ult.Produtor, novo.Produtor) ||
		ult.ExternalID != novo.ExternalID {
		return false
	}
	if JobStatusAtivoCI(ult.Status) {
		return false
	}
	if ult.FinalizadoEm != "" || novo.IniciadoEm != "" {
		if ult.FinalizadoEm == "" || novo.IniciadoEm == "" {
			return false
		}
		tFimUlt, _, okU := central.ParseInstanteCI(ult.FinalizadoEm)
		tIniNovo, _, okN := central.ParseInstanteCI(novo.IniciadoEm)
		if !okU || !okN {
			return false
		}
		return !tIniNovo.Before(tFimUlt)
	}
	// Sem timestamps: só substitui se novo surgiu estritamente após o último lote em que ult foi visto
	// (evitando promover checks que coexistiram antes ou durante a falha) e ult não está na leitura atual.
	if presentesAgora[ult.ID] {
		return false
	}
	ultFimLote := ult.UltimoLote
	if ultFimLote < ult.VistoLote {
		ultFimLote = ult.VistoLote
	}
	return novo.VistoLote > ultFimLote
}

// reconstruirCadeiasHistoricoGitHub reconstrói todas as cadeias individuais sobre o histórico
// completo persistido em ci_check (+ sinais defensivos em ci_sinal) no escopo exato
// (dono, máquina, forja, instância, projeto, MR, SHA, pipeline), sendo a única fonte da verdade
// tanto para decisão de aceite quanto para cancelamento de avisos no GitHub (B1 R21).
func (o *ObservadorCI) reconstruirCadeiasHistoricoGitHub(
	ctx context.Context,
	forja, instancia, projeto string,
	mrIID int,
	sha string,
	pipelineID int64,
	ativas []TentativaAtivaCI,
	falhasPersistidas []central.SinalCI,
) ([][]checkHistItem, map[int64]bool, error) {
	checksHist, err := o.St.ListarChecksCI(ctx, central.FiltroSinaisCI{
		Forja:      forja,
		Instancia:  instancia,
		Projeto:    projeto,
		MRIID:      mrIID,
		SHA:        sha,
		PipelineID: pipelineID,
		SoDaqui:    true,
	})
	if err != nil {
		return nil, nil, err
	}

	presentesAgora := map[int64]bool{}
	for _, a := range ativas {
		presentesAgora[a.Job.ID] = true
	}

	porID := map[int64]checkHistItem{}
	for _, c := range checksHist {
		ultLote := c.UltimoLote
		if ultLote < c.VistoLote {
			ultLote = c.VistoLote
		}
		item := checkHistItem{
			ID:                 c.JobID,
			Nome:               strings.TrimSpace(c.Job),
			Produtor:           strings.TrimSpace(c.Produtor),
			ExternalID:         strings.TrimSpace(c.ExternalID),
			Status:             strings.TrimSpace(c.Status),
			AllowFailure:       c.AllowFailure,
			VistoLote:          c.VistoLote,
			UltimoLote:         ultLote,
			Conflito:           c.Conflito || c.ConflitoIdentidade,
			ConflitoIdentidade: c.ConflitoIdentidade,
		}
		if c.IniciadoEm != nil {
			item.IniciadoEm = strings.TrimSpace(*c.IniciadoEm)
		}
		if c.FinalizadoEm != nil {
			item.FinalizadoEm = strings.TrimSpace(*c.FinalizadoEm)
		}
		porID[item.ID] = item
	}
	// Fonte defensiva independente (B2 R14): mescla sinais persistidos de falha obrigatória mesmo
	// quando job_id já existe em ci_check, preservando falha confirmada e sinalizando contradições
	// de status ou metadados sem impedir enriquecimento compatível de campos vazios.
	for _, s := range falhasPersistidas {
		sStatus := strings.TrimSpace(s.Status)
		sProd := strings.TrimSpace(s.Produtor)
		sExt := strings.TrimSpace(s.ExternalID)
		sIni := ""
		if s.IniciadoEm != nil {
			sIni = strings.TrimSpace(*s.IniciadoEm)
		}
		sFim := ""
		if s.FinalizadoEm != nil {
			sFim = strings.TrimSpace(*s.FinalizadoEm)
		}
		if item, ok := porID[s.JobID]; ok {
			if sStatus != "" && item.Status != sStatus {
				item.Conflito = true
				item.Status = sStatus
			}
			confIdent := item.ConflitoIdentidade || s.ConflitoIdentidade
			if !item.ConflitoIdentidade {
				nome, prod, ext, ci := central.MesclarIdentidadeCI(item.Nome, item.Produtor, item.ExternalID, s.Job, sProd, sExt)
				if ci {
					confIdent = true
				}
				item.Nome = nome
				item.Produtor = prod
				item.ExternalID = ext
			}
			ini, confIni := central.MesclarInstanteCI(item.IniciadoEm, sIni, central.ModoInstanteInicio)
			fim, confFim := central.MesclarInstanteCI(item.FinalizadoEm, sFim, central.ModoInstanteFim)
			item.IniciadoEm = ini
			item.FinalizadoEm = fim
			item.ConflitoIdentidade = confIdent
			if confIdent || confIni || confFim {
				item.Conflito = true
			}
			porID[s.JobID] = item
			continue
		}
		iniNorm, confIni := central.MesclarInstanteCI("", sIni, central.ModoInstanteInicio)
		fimNorm, confFim := central.MesclarInstanteCI("", sFim, central.ModoInstanteFim)
		porID[s.JobID] = checkHistItem{
			ID:                 s.JobID,
			Nome:               strings.TrimSpace(s.Job),
			Produtor:           central.NormalizarProdutorCI(sProd),
			ExternalID:         sExt,
			Status:             sStatus,
			AllowFailure:       s.AllowFailure,
			IniciadoEm:         iniNorm,
			FinalizadoEm:       fimNorm,
			VistoLote:          0,
			UltimoLote:         0,
			Conflito:           s.ConflitoIdentidade || confIni || confFim,
			ConflitoIdentidade: s.ConflitoIdentidade,
		}
	}

	if len(porID) == 0 {
		return nil, presentesAgora, nil
	}

	ordenados := make([]checkHistItem, 0, len(porID))
	for _, item := range porID {
		ordenados = append(ordenados, item)
	}
	sort.Slice(ordenados, func(i, j int) bool { return ordenados[i].ID < ordenados[j].ID })

	var cadeias [][]checkHistItem
	for _, item := range ordenados {
		encaixou := -1
		// Prefere fechar uma cadeia em falha/não-verde antes de anexar a uma cadeia já verde.
		for idx := range cadeias {
			ult := cadeias[idx][len(cadeias[idx])-1]
			if checkHistSubstitui(ult, item, presentesAgora) {
				if ult.Status != "success" {
					encaixou = idx
					break
				}
				if encaixou < 0 {
					encaixou = idx
				}
			}
		}
		if encaixou >= 0 {
			cadeias[encaixou] = append(cadeias[encaixou], item)
		} else {
			cadeias = append(cadeias, []checkHistItem{item})
		}
	}
	return cadeias, presentesAgora, nil
}

// substituidosNoHistoricoGitHub devolve os job_ids do escopo cuja substituição individual por um
// sucessor presente na listagem atual está comprovada nas cadeias reconstruídas do histórico (B1 R21).
func (o *ObservadorCI) substituidosNoHistoricoGitHub(
	ctx context.Context,
	sig central.SinalCI,
	ativas []TentativaAtivaCI,
) (map[int64]bool, error) {
	sinais, err := o.St.ListarSinaisCI(ctx, central.FiltroSinaisCI{
		Forja:      sig.Forja,
		Instancia:  sig.Instancia,
		Projeto:    sig.Projeto,
		MRIID:      sig.MRIID,
		SHA:        sig.SHA,
		PipelineID: sig.PipelineID,
		SoDaqui:    true,
	})
	if err != nil {
		return nil, err
	}
	cadeias, presentesAgora, err := o.reconstruirCadeiasHistoricoGitHub(
		ctx, sig.Forja, sig.Instancia, sig.Projeto, sig.MRIID, sig.SHA, sig.PipelineID, ativas, sinais,
	)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, cad := range cadeias {
		if len(cad) < 2 {
			continue
		}
		ult := cad[len(cad)-1]
		if !presentesAgora[ult.ID] {
			continue
		}
		for _, el := range cad[:len(cad)-1] {
			out[el.ID] = true
		}
	}
	return out, nil
}

// verificarCadeiasHistoricoGitHub valida todas as cadeias individuais reconstruídas sobre ci_check + ci_sinal.
func (o *ObservadorCI) verificarCadeiasHistoricoGitHub(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
	ativas []TentativaAtivaCI,
	falhasPersistidas []central.SinalCI,
) (pendente bool, motivo string, err error) {
	var pid int64
	if mr.HeadPipeline != nil {
		pid = mr.HeadPipeline.ID
	}
	cadeias, presentesAgora, err := o.reconstruirCadeiasHistoricoGitHub(
		ctx, alvo.Forja, obsBase.Instancia, alvo.Projeto, alvo.MRIID, mr.SHA, pid, ativas, falhasPersistidas,
	)
	if err != nil {
		return false, "", err
	}
	if len(cadeias) == 0 {
		return false, "", nil
	}

	for _, cad := range cadeias {
		ult := cad[len(cad)-1]
		if ult.AllowFailure {
			continue
		}
		if ult.ConflitoIdentidade {
			return false, fmt.Sprintf("inconsistência: histórico do check %q (produtor %q, external_id %q, id %d) possui conflito de identidade no escopo", ult.Nome, ult.Produtor, ult.ExternalID, ult.ID), nil
		}
		if ult.Conflito {
			return false, fmt.Sprintf("inconsistência: histórico do check %q (produtor %q, external_id %q, id %d) possui estado terminal ou metadados contraditórios", ult.Nome, ult.Produtor, ult.ExternalID, ult.ID), nil
		}
		if JobStatusAtivoCI(ult.Status) {
			pendente = true
			continue
		}
		if !JobStatusTerminalValidoAceite(ult.Status) {
			return false, fmt.Sprintf("inconsistência: cadeia do check %q (produtor %q, external_id %q, id %d) permanece em %q sem substituição comprovada", ult.Nome, ult.Produtor, ult.ExternalID, ult.ID, ult.Status), nil
		}
		// Se a cadeia teve falha anterior, exige que o check de recuperação esteja presente e em success na leitura atual.
		teveFalha := false
		for _, el := range cad[:len(cad)-1] {
			if !JobStatusTerminalValidoAceite(el.Status) {
				teveFalha = true
				break
			}
		}
		if teveFalha && (ult.Status != "success" || !presentesAgora[ult.ID]) {
			return false, fmt.Sprintf("inconsistência: recuperação da cadeia do check %q (id %d) ausente ou não concluída com êxito na listagem atual", ult.Nome, ult.ID), nil
		}
	}
	return pendente, "", nil
}

// obrigatoriosDeclarados devolve a união ordenada de todos os jobs obrigatórios declarados nas
// assinaturas ativas do alvo.
func obrigatoriosDeclarados(assinaturas []central.AssinaturaCI) []string {
	vistos := map[string]bool{}
	var out []string
	for _, a := range assinaturas {
		for _, parte := range strings.Split(a.JobsObrigatorios, ",") {
			j := strings.TrimSpace(parte)
			if j != "" && !vistos[j] {
				vistos[j] = true
				out = append(out, j)
			}
		}
	}
	sort.Strings(out)
	return out
}

// verificarObrigatoriosDeclarados exige que todos os jobs obrigatórios declarados nas assinaturas
// estejam presentes pelo nome literal exato no conjunto ativo da listagem (B1/S1).
func verificarObrigatoriosDeclarados(ativas []TentativaAtivaCI, obrigatorios []string) string {
	if len(obrigatorios) == 0 {
		return ""
	}
	presentes := map[string]bool{}
	for _, a := range ativas {
		presentes[strings.TrimSpace(a.Job.Name)] = true
	}
	for _, nome := range obrigatorios {
		if !presentes[nome] {
			return fmt.Sprintf("inconsistência: job obrigatório declarado %q ausente na listagem", nome)
		}
	}
	return ""
}

// conjuntosAtivosIguais verifica igualdade exata dos conjuntos efetivos entre a 1ª e a 2ª leitura
// (nome literal, produtor/suite, external_id, ID da tentativa ativa, número da tentativa, status/conclusão e flags),
// sendo invariante à ordem em que os itens chegaram no JSON (B1).
func conjuntosAtivosIguais(a, b []TentativaAtivaCI) (bool, string) {
	if len(a) != len(b) {
		return false, fmt.Sprintf("inconsistência: conjunto efetivo divergiu entre leituras (%d vs %d itens)", len(a), len(b))
	}
	for i := range a {
		cA, cB := chaveDeJob(a[i].Job), chaveDeJob(b[i].Job)
		if cA != cB ||
			a[i].Job.ExternalID != b[i].Job.ExternalID ||
			a[i].Job.ID != b[i].Job.ID ||
			a[i].Tentativa != b[i].Tentativa ||
			a[i].Job.Status != b[i].Job.Status ||
			a[i].Job.AllowFailure != b[i].Job.AllowFailure ||
			a[i].Job.Retried != b[i].Job.Retried {
			return false, fmt.Sprintf("inconsistência: tentativa efetiva divergiu entre leituras (%q[%s]#%d/%s vs %q[%s]#%d/%s)",
				cA.Nome, cA.Produtor, a[i].Job.ID, a[i].Job.Status, cB.Nome, cB.Produtor, b[i].Job.ID, b[i].Job.Status)
		}
	}
	return true, ""
}

func (o *ObservadorCI) revalidarMR(ctx context.Context, alvo AlvoCI, antes MRCI, modo string) (bool, error) {
	depois, err := o.leitor().LerMR(ctx, alvo)
	if err != nil {
		return false, err
	}
	if depois.SHA != antes.SHA {
		return false, nil
	}
	if alvo.Forja == central.ForjaGitHub {
		return true, nil
	}
	if depois.HeadPipeline == nil || antes.HeadPipeline == nil {
		return false, nil
	}
	if depois.HeadPipeline.ID != antes.HeadPipeline.ID ||
		depois.HeadPipeline.SHA != antes.SHA ||
		depois.HeadPipeline.Source != "merge_request_event" {
		return false, nil
	}
	if modo == "aceite" && depois.HeadPipeline.Status != "success" {
		return false, nil
	}
	if (modo == "sinal" || modo == "terminal") && depois.HeadPipeline.Status != antes.HeadPipeline.Status {
		return false, nil
	}
	return true, nil
}

func (o *ObservadorCI) entregarAvisosPendentes(ctx context.Context, confirmados map[chaveAlvoCI]estadoConfirmadoAlvo) error {
	var primeiro error
	// S12: a cada ciclo, reconcilia avisos duráveis em 'incerta' consultando o receptor
	// dedicado (inclusive após ErrCIIncerto ou receptor temporariamente offline), promovendo
	// para 'entregue' somente com recibo válido e com 0 novos envios.
	if o.ConsultarRecibo != nil {
		if err := o.reconciliarAvisosCIIncertos(ctx); err != nil && primeiro == nil {
			primeiro = err
		}
	}
	avisos, err := o.St.AvisosCIPendentes(ctx)
	if err != nil {
		return err
	}
	type chaveEscopoGH struct {
		alvo       chaveAlvoCI
		sha        string
		pipelineID int64
	}
	substituidosGH := map[chaveEscopoGH]map[int64]bool{}
	for _, av := range avisos {
		if ctx.Err() != nil {
			break
		}
		k := chaveAlvoCI{
			forja:     av.Sinal.Forja,
			instancia: strings.ToLower(strings.TrimSpace(av.Sinal.Instancia)),
			projeto:   av.Sinal.Projeto,
			mrIID:     av.Sinal.MRIID,
		}
		est, existe := confirmados[k]
		if !existe || !est.confirmado {
			// Erro de acesso (ex.: HTTP 401/403) ou alvo não confirmado neste ciclo: suspende reenvio (S2).
			continue
		}
		if av.Sinal.SHA != est.sha {
			// Evidência positiva de push (novo SHA): invalida definitivamente sem entregar.
			_ = o.St.RegistrarFalhaAvisoCI(ctx, av.Sinal.ID, av.Assinante, central.PrefixoMotivoSuperado+" sha substituído")
			continue
		}
		if est.pipelineID == 0 {
			// Mesmo SHA mas MR parcial sem head_pipeline confirmada: suspende e NÃO cancela (S1).
			continue
		}
		if av.Sinal.PipelineID != est.pipelineID {
			// Evidência positiva de nova pipeline real para o mesmo SHA: invalida definitivamente.
			_ = o.St.RegistrarFalhaAvisoCI(ctx, av.Sinal.ID, av.Assinante, central.PrefixoMotivoSuperado+" pipeline substituída")
			continue
		}
		substituido := false
		if est.forja == central.ForjaGitHub {
			// B1 R21: no GitHub usa a mesma prova individual P1 das cadeias reconstruídas do histórico,
			// eliminando inferência paralela por maior ID sem considerar coexistência.
			ke := chaveEscopoGH{alvo: k, sha: av.Sinal.SHA, pipelineID: av.Sinal.PipelineID}
			mapa, ok := substituidosGH[ke]
			if !ok {
				m, err := o.substituidosNoHistoricoGitHub(ctx, av.Sinal, est.ativas)
				if err == nil {
					mapa = m
				}
				substituidosGH[ke] = mapa
			}
			substituido = mapa[av.Sinal.JobID]
		} else {
			substituido = sinalSubstituidoEmAtivas(est.forja, av.Sinal, est.ativas)
		}
		if est.falhasConfirmadasPorID[av.Sinal.JobID] {
			// Execução específica confirmada em falha ativa neste ciclo: procede com entrega (B2 R12).
		} else if est.resolvidosPorID[av.Sinal.JobID] || substituido {
			// Evidência positiva de resolução do próprio ID ou substituição individual comprovada: cancela.
			_ = o.St.RegistrarFalhaAvisoCI(ctx, av.Sinal.ID, av.Assinante, central.PrefixoMotivoSuperado+" tentativa substituída ou resolvida")
			continue
		} else {
			// Resposta incerta (ex.: confirmação vazia [], sem failure_reason ou check omitido): suspende e NÃO cancela (S2/B2/R21).
			continue
		}
		// Reserva exclusiva na Central antes do envio do aviso de CI (A1 + A2 + R2 #1/#2).
		chaveCI := central.ChaveAvisoCI{
			SinalID:            av.Sinal.ID,
			Assinante:          av.Assinante,
			VinculoInstanciaID: av.VinculoInstanciaID,
		}
		emissorCI := "daemon-ci"
		usandoReservaCI := true
		reservadasCI, errResCI := o.St.ReservarAvisosCI(ctx, emissorCI, []central.ChaveAvisoCI{chaveCI})
		if errResCI != nil {
			if output.AsError(errResCI).Code == "operacao_incompativel_versao" {
				usandoReservaCI = false
				reservadasCI = []central.ChaveAvisoCI{chaveCI}
			} else {
				if primeiro == nil {
					primeiro = errResCI
				}
				continue
			}
		}
		if len(reservadasCI) == 0 {
			// S12: reserva pode ter expirado para 'incerta'; consulta o receptor dedicado antes de desistir
			// para promover para 'entregue' mediante prova de recibo sem reenviar ao agente.
			if usandoReservaCI && o.ConsultarRecibo != nil {
				if reciboID, ok, errRec := o.ConsultarRecibo(ctx, av); errRec == nil && ok && strings.TrimSpace(reciboID) != "" {
					_ = o.St.ConfirmarEntregaAvisoCI(ctx, emissorCI, chaveCI, central.StatusAvisoEntregue, motivoReciboCI(av, reciboID))
				}
			}
			continue
		}
		entregar := o.Entregar
		if entregar == nil {
			entregar = o.entregarViaHerdr
		}
		if err := entregar(ctx, av); err != nil {
			if usandoReservaCI {
				// B6: somente erro tipado ErrCIPreEnvio libera como falha_pre_envio;
				// qualquer incerteza ou erro de transporte mantém incerta sem re-reservar.
				stConf := central.StatusAvisoIncerta
				if errors.Is(err, ErrCIPreEnvio) {
					stConf = central.StatusAvisoFalhaPreEnvio
				}
				_ = o.St.ConfirmarEntregaAvisoCI(ctx, emissorCI, chaveCI, stConf, err.Error())
			} else {
				_ = o.St.RegistrarFalhaAvisoCI(ctx, av.Sinal.ID, av.Assinante, err.Error())
			}
			if primeiro == nil {
				primeiro = err
			}
			continue
		}
		if usandoReservaCI {
			if err := o.St.ConfirmarEntregaAvisoCI(ctx, emissorCI, chaveCI, central.StatusAvisoEntregue, ""); err != nil && primeiro == nil {
				primeiro = err
			}
		} else if err := o.St.MarcarAvisoCIEntregue(ctx, av.Sinal.ID, av.Assinante); err != nil && primeiro == nil {
			primeiro = err
		}
	}
	return primeiro
}

// motivoReciboCI monta o motivo de promoção incerta->entregue com o recibo e a instância do
// receptor dedicado (S12/B5).
func motivoReciboCI(av central.AvisoCI, reciboID string) string {
	id := strings.TrimSpace(reciboID)
	if av.Vinculo != nil && strings.TrimSpace(av.Vinculo.InstanciaReceptorID) != "" {
		return "recibo:" + id + ":" + strings.TrimSpace(av.Vinculo.InstanciaReceptorID)
	}
	return "recibo:" + id
}

// reconciliarAvisosCIIncertos consulta recibos no receptor dedicado para avisos de CI em
// 'incerta', promovendo via ConfirmarEntregaAvisoCI sem reenviar nada (S12).
func (o *ObservadorCI) reconciliarAvisosCIIncertos(ctx context.Context) error {
	incertos, err := o.St.AvisosCIIncertosParaReconciliar(ctx)
	if err != nil {
		// Compatibilidade graciosa com servidor/cliente API < v20 (método novo): sem lista.
		if output.AsError(err).Code == "operacao_incompativel_versao" {
			return nil
		}
		return err
	}
	emissorCI := "daemon-ci"
	var primeiro error
	for _, av := range incertos {
		if ctx.Err() != nil {
			break
		}
		reciboID, ok, errRec := o.ConsultarRecibo(ctx, av)
		if errRec != nil {
			o.logf("ci reconciliação incerta sinal=%d/%s: %v", av.Sinal.ID, av.Assinante, errRec)
			if primeiro == nil {
				primeiro = errRec
			}
			continue
		}
		reciboID = strings.TrimSpace(reciboID)
		if !ok || reciboID == "" {
			continue
		}
		chaveCI := central.ChaveAvisoCI{
			SinalID:            av.Sinal.ID,
			Assinante:          av.Assinante,
			VinculoInstanciaID: av.VinculoInstanciaID,
		}
		if errConf := o.St.ConfirmarEntregaAvisoCI(ctx, emissorCI, chaveCI, central.StatusAvisoEntregue, motivoReciboCI(av, reciboID)); errConf != nil {
			o.logf("ci reconciliação incerta sinal=%d/%s falhou: %v", av.Sinal.ID, av.Assinante, errConf)
			if primeiro == nil {
				primeiro = errConf
			}
		}
	}
	return primeiro
}

// TextoAvisoCI formata o aviso antecipado numa linha segura para entrega ao assinante/coordenador.
func TextoAvisoCI(av central.AvisoCI) string {
	s := av.Sinal
	motivo := ""
	if s.FailureReason != nil && *s.FailureReason != "" {
		motivo = " (" + *s.FailureReason + ")"
	}
	shaCurto := s.SHA
	if len(shaCurto) > 8 {
		shaCurto = shaCurto[:8]
	}
	linha := fmt.Sprintf("[orq-ci] falha obrigatória (diagnóstico antecipado, sem aceite): %s!%d pipeline #%d sha %s job %s tentativa %d%s %s",
		s.Projeto, s.MRIID, s.PipelineID, shaCurto, s.Job, s.Tentativa, motivo, s.WebURL)
	return strings.Map(func(r rune) rune {
		if output.UnsafeRune(r) {
			return ' '
		}
		return r
	}, linha)
}

// Erros tipados de entrega de CI (B6: nunca classificar incerteza como falha pré-envio por substring).
var (
	ErrCIPreEnvio = errors.New("falha pré-envio de aviso de CI")
	ErrCIIncerto  = errors.New("entrega incerta de aviso de CI")
)

func (o *ObservadorCI) entregarViaHerdr(ctx context.Context, av central.AvisoCI) error {
	if av.Vinculo != nil && av.Vinculo.Runtime == central.RuntimeHerdrCore {
		// No herdr-core, o envio exige o canal exclusivo do receptor dedicado (A1/A2);
		// nunca degrada para herdr legado nem terminal.send cego.
		return fmt.Errorf("%w: aviso CI em onda herdr-core bloqueado sem receptor dedicado configurado", ErrCIPreEnvio)
	}
	if strings.TrimSpace(av.PaneID) == "" {
		return nil // assinante sem pane do Herdr consome via CLI/API `orq ci sinais`
	}
	out, err := o.F.Rodar(ctx, "herdr", "agent", "get", av.PaneID)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCIPreEnvio, err)
	}
	var r struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
			} `json:"agent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return fmt.Errorf("%w: %v", ErrCIPreEnvio, err)
	}
	if st := r.Result.Agent.Status; st != "idle" && st != "done" {
		return fmt.Errorf("%w: assinante %s ocupado (%s)", ErrCIPreEnvio, av.Assinante, st)
	}
	if _, err = o.F.Rodar(ctx, "herdr", "agent", "prompt", av.PaneID, TextoAvisoCI(av)); err != nil {
		return fmt.Errorf("%w: %v", ErrCIIncerto, err)
	}
	return nil
}
