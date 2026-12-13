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

// ResumirTentativasAtivas agrupa jobs por nome ordenando por ID e devolve a tentativa mais recente
// de cada job, numerada 1-based (igual ao contrato da PR #96).
func ResumirTentativasAtivas(jobs []JobCI) []TentativaAtivaCI {
	porNome := map[string][]JobCI{}
	for _, j := range jobs {
		porNome[j.Name] = append(porNome[j.Name], j)
	}
	nomes := make([]string, 0, len(porNome))
	for n := range porNome {
		nomes = append(nomes, n)
	}
	sort.Strings(nomes)
	out := make([]TentativaAtivaCI, 0, len(nomes))
	for _, n := range nomes {
		lista := porNome[n]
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

// ObservadorCI consolida a observação de CI no daemon: mantém um único fluxo de consultas por
// (forja, projeto, MR, SHA, pipeline) compartilhado entre múltiplos assinantes, reconcilia após
// reinício via banco sem repetir alertas, mede fila/primeira falha/término e mantém diagnóstico
// antecipado separado do aceite.
type ObservadorCI struct {
	St     api.Central
	F      Ferramentas
	Leitor LeitorCI
	// Entregar envia um aviso antecipado a um assinante. Quando nil, usa entrega padrão via Herdr
	// (quando o assinante possui PaneID).
	Entregar func(ctx context.Context, av central.AvisoCI) error
	Now      func() time.Time
	Log      func(format string, args ...any)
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
// 1. Deduplica assinaturas ativas desta máquina por (forja, projeto, mr_iid).
// 2. Faz um único fluxo de consultas por alvo, atualizando a observação e gravando sinais novos.
// 3. Entrega avisos pendentes (no máximo um por tentativa por assinante), reconciliando após reinício.
func (o *ObservadorCI) Ciclo(ctx context.Context) error {
	assinaturas, err := o.St.ListarAssinaturasCI(ctx, central.FiltroAssinaturasCI{SoAtivas: true, SoDaqui: true})
	if err != nil {
		return err
	}
	type chaveAlvo struct {
		forja, projeto string
		mrIID          int
	}
	grupos := map[chaveAlvo][]central.AssinaturaCI{}
	var ordem []chaveAlvo
	for _, a := range assinaturas {
		k := chaveAlvo{a.Forja, a.Projeto, a.MRIID}
		if _, ok := grupos[k]; !ok {
			ordem = append(ordem, k)
		}
		grupos[k] = append(grupos[k], a)
	}
	var primeiroErro error
	for _, k := range ordem {
		if ctx.Err() != nil {
			break
		}
		lista := grupos[k]
		alvo, err := AlvoCIDeURL(lista[0].MRURL)
		if err != nil {
			alvo = AlvoCI{Forja: k.forja, Projeto: k.projeto, MRIID: k.mrIID, MRURL: lista[0].MRURL}
		}
		if err := o.observarAlvo(ctx, alvo, lista); err != nil {
			o.logf("ci %s %s#%d: %v", alvo.Forja, alvo.Projeto, alvo.MRIID, err)
			if primeiroErro == nil {
				primeiroErro = err
			}
		}
	}
	if err := o.entregarAvisosPendentes(ctx); err != nil {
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

func (o *ObservadorCI) observarAlvo(ctx context.Context, alvo AlvoCI, assinaturas []central.AssinaturaCI) error {
	l := o.leitor()
	mr, err := l.LerMR(ctx, alvo)
	if err != nil {
		// Erro de leitura da MR: falha fechada, sem emitir sinal nem aceitar.
		return err
	}
	if mr.HeadPipeline == nil || mr.HeadPipeline.SHA != mr.SHA {
		// Head ainda sem pipeline correspondente (ou pipeline de SHA anterior): aguarda sem aceitar nem sinalizar.
		return nil
	}
	p := mr.HeadPipeline
	obsBase := central.ObservacaoCI{
		Forja:                alvo.Forja,
		Projeto:              mr.Projeto,
		ProjectID:            mr.ProjectID,
		MRIID:                alvo.MRIID,
		MRURL:                mr.MRURL,
		SHA:                  mr.SHA,
		PipelineID:           p.ID,
		PipelineSource:       p.Source,
		PipelineStatus:       p.Status,
		PipelineURL:          p.WebURL,
		EstadoAceite:         central.EstadoAceitePendente,
		PipelineCriadaEm:     p.CreatedAt,
		PipelineIniciadaEm:   p.StartedAt,
		PipelineFinalizadaEm: p.FinishedAt,
	}

	if alvo.Forja == central.ForjaGitLab {
		if p.Source == "" {
			obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
			obsBase.UltimoErroCodigo = ErrRespostaInvalida
			obsBase.UltimoErroMensagem = fmt.Sprintf("origem da pipeline #%d ausente", p.ID)
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
		}
		if p.Source != "merge_request_event" {
			// Pipeline externa (external / external_pull_request_event) ou push nunca aceita nem emite sinal.
			obsBase.EstadoAceite = central.EstadoAceitePendente
			_, err := o.St.RegistrarObservacaoCI(ctx, obsBase)
			return err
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
			return regErr
		}
		return err
	}

	if obsBase.PipelineIniciadaEm == nil {
		obsBase.PipelineIniciadaEm = menorInicioJobs(jobs)
	}
	if obsBase.PipelineFinalizadaEm == nil {
		obsBase.PipelineFinalizadaEm = maiorFimJobs(jobs)
	}

	ativas := ResumirTentativasAtivas(jobs)

	// No GitHub, o status consolidado da "pipeline" do commit deriva dos check-runs ativos.
	if alvo.Forja == central.ForjaGitHub {
		obsBase.PipelineStatus = derivarStatusGitHub(ativas)
		p.Status = obsBase.PipelineStatus
	}

	switch p.Status {
	case "success":
		return o.avaliarAceite(ctx, alvo, mr, obsBase, ativas)
	case "failed", "canceled", "skipped", "manual":
		if descartou, err := o.avaliarFalhasObrigatorias(ctx, alvo, mr, obsBase, assinaturas, ativas); err != nil || descartou {
			return err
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
			return err
		}
		if !ok {
			return nil
		}
		agora := o.agoraISO()
		obsBase.EstadoAceite = central.EstadoAceiteReprovada
		obsBase.TerminoEm = &agora
		if cq, ok := acharJobAtivo(ativas, "check-quality"); ok {
			obsBase.CheckQualityStatus = cq.Job.Status
		}
		_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return err
	default:
		// Pipeline em execução (running, pending, created, preparing, waiting_for_resource, scheduled).
		if _, err := o.St.RegistrarObservacaoCI(ctx, obsBase); err != nil {
			return err
		}
		_, err := o.avaliarFalhasObrigatorias(ctx, alvo, mr, obsBase, assinaturas, ativas)
		return err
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

// avaliarFalhasObrigatorias identifica falhas obrigatórias não transitórias, revalida a MR e faz a
// segunda consulta de jobs para confirmar a tentativa ativa antes de gravar sinais.
// Conserva o erro HTTP da segunda consulta de jobs quando ela falha (ressalva da PR #96).
func (o *ObservadorCI) avaliarFalhasObrigatorias(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
	assinaturas []central.AssinaturaCI,
	ativas []TentativaAtivaCI,
) (descartado bool, err error) {
	var candidatas []TentativaAtivaCI
	for _, a := range ativas {
		j := a.Job
		if j.Status != "failed" || j.AllowFailure || j.Retried {
			continue
		}
		if FalhaTransitoriaCI(j.FailureReason) {
			continue
		}
		if !jobInteressaAssinantes(j.Name, assinaturas) {
			continue
		}
		candidatas = append(candidatas, a)
	}
	if len(candidatas) == 0 {
		return false, nil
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
		return false, err
	}
	if !ok {
		return true, nil
	}

	// 2. Segunda consulta de jobs: confirma que cada candidato segue sendo a tentativa ativa
	//    (sem retry superando o job_id). Se esta consulta falhar, CONSERVA o erro HTTP real dela.
	jobsConf, err := o.leitor().LerJobs(ctx, alvo, mr.HeadPipeline.ID, mr.SHA)
	if err != nil {
		cod, msg, stHTTP := erroHTTPDe(err)
		obsBase.EstadoAceite = central.EstadoAceiteInconclusivo
		obsBase.UltimoErroCodigo = cod
		obsBase.UltimoErroMensagem = msg
		obsBase.UltimoErroHTTP = stHTTP
		_, _ = o.St.RegistrarObservacaoCI(ctx, obsBase)
		return false, err
	}
	ativasConf := ResumirTentativasAtivas(jobsConf)
	porNome := map[string]TentativaAtivaCI{}
	for _, a := range ativasConf {
		porNome[a.Job.Name] = a
	}

	for _, c := range candidatas {
		atual, existe := porNome[c.Job.Name]
		if !existe || atual.Job.ID != c.Job.ID || atual.Job.Status != "failed" || atual.Job.AllowFailure || atual.Job.Retried {
			// Substituído por retry ou alterado antes do envio: descarta sinal obsoleto.
			continue
		}
		var reason *string
		if c.Job.FailureReason != "" {
			r := c.Job.FailureReason
			reason = &r
		}
		_, _, err := o.St.RegistrarSinalCI(ctx, central.SinalCI{
			Tipo:                  central.TipoSinalFalhaObrigatoria,
			DiagnosticoAntecipado: true,
			Aceite:                false,
			Forja:                 alvo.Forja,
			Projeto:               mr.Projeto,
			ProjectID:             mr.ProjectID,
			MRIID:                 alvo.MRIID,
			MRURL:                 mr.MRURL,
			PipelineID:            mr.HeadPipeline.ID,
			PipelineStatus:        mr.HeadPipeline.Status,
			PipelineSource:        mr.HeadPipeline.Source,
			Job:                   c.Job.Name,
			JobID:                 c.Job.ID,
			Tentativa:             c.Tentativa,
			SHA:                   mr.SHA,
			Status:                c.Job.Status,
			FailureReason:         reason,
			AllowFailure:          false,
			WebURL:                c.Job.WebURL,
			DetectadoEm:           o.agoraISO(),
		})
		if err != nil {
			return false, err
		}
	}
	return false, nil
}

func (o *ObservadorCI) avaliarAceite(
	ctx context.Context,
	alvo AlvoCI,
	mr MRCI,
	obsBase central.ObservacaoCI,
	ativas []TentativaAtivaCI,
) error {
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
		agora := o.agoraISO()
		obsBase.EstadoAceite = central.EstadoAceiteAceita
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

	// Revalidação final antes de conceder aceite (ou sem_analise).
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

	agora := o.agoraISO()
	obsBase.EstadoAceite = estadoTrace
	obsBase.CheckQualityEvidencia = evidencia
	obsBase.TerminoEm = &agora
	_, err = o.St.RegistrarObservacaoCI(ctx, obsBase)
	return err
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

func (o *ObservadorCI) entregarAvisosPendentes(ctx context.Context) error {
	avisos, err := o.St.AvisosCIPendentes(ctx)
	if err != nil {
		return err
	}
	var primeiro error
	for _, av := range avisos {
		if ctx.Err() != nil {
			break
		}
		entregar := o.Entregar
		if entregar == nil {
			entregar = o.entregarViaHerdr
		}
		if err := entregar(ctx, av); err != nil {
			_ = o.St.RegistrarFalhaAvisoCI(ctx, av.Sinal.ID, av.Assinante, err.Error())
			if primeiro == nil {
				primeiro = err
			}
			continue
		}
		if err := o.St.MarcarAvisoCIEntregue(ctx, av.Sinal.ID, av.Assinante); err != nil && primeiro == nil {
			primeiro = err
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

func (o *ObservadorCI) entregarViaHerdr(ctx context.Context, av central.AvisoCI) error {
	if strings.TrimSpace(av.PaneID) == "" {
		return nil // assinante sem pane do Herdr consome via CLI/API `orq ci sinais`
	}
	out, err := o.F.Rodar(ctx, "herdr", "agent", "get", av.PaneID)
	if err != nil {
		return err
	}
	var r struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
			} `json:"agent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return err
	}
	if st := r.Result.Agent.Status; st != "idle" && st != "done" {
		return fmt.Errorf("assinante %s ocupado (%s)", av.Assinante, st)
	}
	_, err = o.F.Rodar(ctx, "herdr", "agent", "prompt", av.PaneID, TextoAvisoCI(av))
	return err
}
