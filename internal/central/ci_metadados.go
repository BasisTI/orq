package central

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// ModoInstanteCI define o envelope temporal conservador usado quando dois instantes válidos
// divergem para o mesmo job_id (B1 R15):
//   - ModoInstanteInicio conserva o início mais cedo plausível (min), evitando provar não sobreposição
//     com um início tardiamente reportado;
//   - ModoInstanteFim conserva o término mais tarde plausível (max), exigindo que qualquer retry
//     seja posterior a todos os términos observados.
type ModoInstanteCI int

const (
	ModoInstanteInicio ModoInstanteCI = iota
	ModoInstanteFim
)

// StatusAtivoCI diz se o status de um job/check ainda representa execução em andamento que pode
// transitar legitimamente para um estado terminal.
func StatusAtivoCI(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "pending", "created", "waiting_for_resource", "preparing", "scheduled", "queued", "in_progress":
		return true
	default:
		return false
	}
}

// ParseInstanteCI interpreta um instante RFC3339/RFC3339Nano preservando precisão de subsegundos
// e devolve o instante em UTC e sua forma textual canônica em UTC.
func ParseInstanteCI(s string) (time.Time, string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, "", false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, "", false
	}
	u := t.UTC()
	return u, u.Format(time.RFC3339Nano), true
}

// MesclarInstanteCI realiza fusão semântica, idempotente e comutativa de dois instantes de CI:
//   - ausente ("") nunca gera conflito e completa o campo vazio;
//   - instantes RFC3339Nano equivalentes no tempo (ex.: Z vs +00:00 vs -03:00 vs .000Z) são
//     tratados como iguais sem conflito e normalizados em UTC preservando precisão;
//   - instantes válidos divergentes marcam conflito e preservam o limite conservador
//     (início mais cedo para ModoInstanteInicio; fim mais tarde para ModoInstanteFim);
//   - valores malformados marcam conflito e nunca são mascarados por outro valor.
func MesclarInstanteCI(atual, novo string, modo ModoInstanteCI) (string, bool) {
	atual = strings.TrimSpace(atual)
	novo = strings.TrimSpace(novo)
	if atual == "" && novo == "" {
		return "", false
	}
	if atual == "" {
		if _, norm, ok := ParseInstanteCI(novo); ok {
			return norm, false
		}
		return novo, true
	}
	if novo == "" {
		if _, norm, ok := ParseInstanteCI(atual); ok {
			return norm, false
		}
		return atual, true
	}
	tA, normA, okA := ParseInstanteCI(atual)
	tB, normB, okB := ParseInstanteCI(novo)
	if !okA || !okB {
		if !okA {
			return atual, true
		}
		return novo, true
	}
	if tA.Equal(tB) {
		return normA, false
	}
	if modo == ModoInstanteInicio {
		if tB.Before(tA) {
			return normB, true
		}
		return normA, true
	}
	if tB.After(tA) {
		return normB, true
	}
	return normA, true
}

func parseComponentesProdutorCI(p string) map[string]string {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil
	}
	comp := map[string]string{}
	for _, parte := range strings.Split(p, "|") {
		parte = strings.TrimSpace(parte)
		if parte == "" {
			continue
		}
		if k, v, ok := strings.Cut(parte, ":"); ok {
			k = strings.ToLower(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			if k == "app_slug" || v == "" {
				continue
			}
			comp[k] = v
		} else {
			comp[""] = parte
		}
	}
	if len(comp) == 0 {
		return nil
	}
	return comp
}

func formatarComponentesProdutorCI(comp map[string]string) string {
	if len(comp) == 0 {
		return ""
	}
	chaves := make([]string, 0, len(comp))
	for k := range comp {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	partes := make([]string, 0, len(chaves))
	for _, k := range chaves {
		if k == "" {
			partes = append(partes, comp[k])
		} else {
			partes = append(partes, k+":"+comp[k])
		}
	}
	return strings.Join(partes, "|")
}

// NormalizarProdutorCI devolve a representação canônica ordenada por componentes (ex.: app:20|suite:1020).
func NormalizarProdutorCI(p string) string {
	return formatarComponentesProdutorCI(parseComponentesProdutorCI(p))
}

// ExtrairAppESuiteProdutorCI extrai os IDs numéricos canônicos de `app` e `suite` de um produtor
// persistido (ex.: "app:20|suite:1020"), devolvendo 0 para componentes ausentes ou não numéricos.
func ExtrairAppESuiteProdutorCI(p string) (appID, suiteID int64) {
	comp := parseComponentesProdutorCI(p)
	if v := comp["app"]; v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			appID = n
		}
	}
	if v := comp["suite"]; v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			suiteID = n
		}
	}
	return appID, suiteID
}

// MesclarProdutorCI funde dois produtores por componentes canônicos (app numérico, suite ou
// produtor externo; app_slug é descartado como apresentação mutável) de forma idempotente e
// comutativa para campos parciais (S1 R15 / B1 R16 / R18):
//   - valida primeiro TODOS os componentes em comum; se qualquer componente divergir,
//     marca conflito e preserva integralmente o produtor anterior sem incorporar fragmentos
//     da amostra incompatível;
//   - omissão de componente (ex.: app.id ausente) é ausência, não conflito, preservando os
//     dados canônicos já conhecidos;
//   - sem divergência, incorpora componentes ausentes sem conflito.
func MesclarProdutorCI(atual, novo string) (string, bool) {
	cA := parseComponentesProdutorCI(atual)
	cB := parseComponentesProdutorCI(novo)
	if len(cA) == 0 {
		return formatarComponentesProdutorCI(cB), false
	}
	if len(cB) == 0 {
		return formatarComponentesProdutorCI(cA), false
	}
	for k, vB := range cB {
		if vA, existe := cA[k]; existe && vA != vB {
			return formatarComponentesProdutorCI(cA), true
		}
	}
	res := make(map[string]string, len(cA)+len(cB))
	for k, v := range cA {
		res[k] = v
	}
	for k, vB := range cB {
		if _, existe := res[k]; !existe {
			res[k] = vB
		}
	}
	return formatarComponentesProdutorCI(res), false
}

// ProdutoresSubstituiveisCI verifica se dois produtores de job_ids distintos no GitHub comprovam
// positivamente a mesma identidade canônica (`app` numérico, `suite`, produtor externo) para fins
// de substituição (retry) (B1 R19):
//   - exige evidência canônica positiva (produtor não vazio) e igual em ambos os lados;
//   - duas identidades vazias nunca provam origem comum entre IDs distintos.
func ProdutoresSubstituiveisCI(ant, novo string) bool {
	a := NormalizarProdutorCI(ant)
	b := NormalizarProdutorCI(novo)
	if a == "" || b == "" {
		return false
	}
	return a == b
}

// MesclarIdentidadeCI valida e funde em bloco os campos de identidade de um check/sinal
// (nome do job, produtor por componentes e external_id) (B1 R16):
//   - se QUALQUER campo de identidade divergir entre as duas amostras, marca conflitoIdent=true
//     e preserva integralmente a identidade anterior sem incorporar nenhum fragmento da amostra
//     incompatível;
//   - se todos forem compatíveis, completa campos ausentes de forma idempotente e comutativa.
func MesclarIdentidadeCI(nomeA, prodA, extA, nomeB, prodB, extB string) (nome, prod, ext string, conflitoIdent bool) {
	nA := strings.TrimSpace(nomeA)
	nB := strings.TrimSpace(nomeB)
	pANorm := NormalizarProdutorCI(prodA)
	eA := strings.TrimSpace(extA)

	nomeConflito := nA != "" && nB != "" && nA != nB
	pMesclado, prodConflito := MesclarProdutorCI(prodA, prodB)
	eMesclado, extConflito := MesclarExternalIDCI(extA, extB)
	if nomeConflito || prodConflito || extConflito {
		return nA, pANorm, eA, true
	}
	nMesclado := nA
	if nMesclado == "" {
		nMesclado = nB
	}
	return nMesclado, pMesclado, eMesclado, false
}

// MesclarExternalIDCI funde external_id tratando vazio como ausente (sem conflito),
// igualdade como compatível e divergência como conflito real preservando o valor original.
func MesclarExternalIDCI(atual, novo string) (string, bool) {
	atual = strings.TrimSpace(atual)
	novo = strings.TrimSpace(novo)
	if atual == "" {
		return novo, false
	}
	if novo == "" || atual == novo {
		return atual, false
	}
	return atual, true
}

func valorPtrStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func ptrStrOuNil(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

// NormalizarNovoCheckCI normaliza os metadados de um CheckCI recém-observado (primeira inserção),
// preservando sinalização de conflito caso algum timestamp já chegue malformado.
func NormalizarNovoCheckCI(c CheckCI) CheckCI {
	out := c
	out.Job = strings.TrimSpace(c.Job)
	out.Produtor = NormalizarProdutorCI(c.Produtor)
	out.ExternalID = strings.TrimSpace(c.ExternalID)
	out.Status = strings.TrimSpace(c.Status)
	out.WebURL = strings.TrimSpace(c.WebURL)
	ini, confIni := MesclarInstanteCI("", valorPtrStr(c.IniciadoEm), ModoInstanteInicio)
	fim, confFim := MesclarInstanteCI("", valorPtrStr(c.FinalizadoEm), ModoInstanteFim)
	out.IniciadoEm = ptrStrOuNil(ini)
	out.FinalizadoEm = ptrStrOuNil(fim)
	out.Conflito = c.Conflito || confIni || confFim
	return out
}

// MesclarCheckCI funde um novo lote do mesmo job_id sobre o registro persistido em ci_check:
//   - preserva estados terminais (só atualiza status/failure_reason/allow_failure a partir de ativo);
//   - valida identidade em bloco (nome, produtor por componentes, external_id): havendo conflito de
//     identidade, marca ConflitoIdentidade monotonicamente sem incorporar nenhum fragmento da amostra
//     incompatível;
//   - funde instantes RFC3339Nano (início mais cedo, fim mais tarde) separando divergência temporal
//     de conflito de identidade;
//   - mantém visto_lote imutável e avança ultimo_lote monotonicamente.
func MesclarCheckCI(atual, novo CheckCI) CheckCI {
	out := atual
	confIdent := atual.ConflitoIdentidade || novo.ConflitoIdentidade
	if !atual.ConflitoIdentidade {
		nome, prod, ext, ci := MesclarIdentidadeCI(atual.Job, atual.Produtor, atual.ExternalID, novo.Job, novo.Produtor, novo.ExternalID)
		if ci {
			confIdent = true
		}
		out.Job = nome
		out.Produtor = prod
		out.ExternalID = ext
	} else {
		out.Job = strings.TrimSpace(atual.Job)
		out.Produtor = NormalizarProdutorCI(atual.Produtor)
		out.ExternalID = strings.TrimSpace(atual.ExternalID)
	}
	ini, confIni := MesclarInstanteCI(valorPtrStr(atual.IniciadoEm), valorPtrStr(novo.IniciadoEm), ModoInstanteInicio)
	fim, confFim := MesclarInstanteCI(valorPtrStr(atual.FinalizadoEm), valorPtrStr(novo.FinalizadoEm), ModoInstanteFim)

	stAtual := strings.TrimSpace(atual.Status)
	stNovo := strings.TrimSpace(novo.Status)
	confStatus := false
	if StatusAtivoCI(stAtual) {
		if stNovo != "" {
			out.Status = stNovo
		}
		out.FailureReason = novo.FailureReason
		out.AllowFailure = novo.AllowFailure
	} else if stNovo != "" && stNovo != stAtual {
		confStatus = true
	}

	out.IniciadoEm = ptrStrOuNil(ini)
	out.FinalizadoEm = ptrStrOuNil(fim)
	if w := strings.TrimSpace(novo.WebURL); w != "" {
		out.WebURL = w
	}
	if novo.UltimoLote > out.UltimoLote {
		out.UltimoLote = novo.UltimoLote
	}
	if out.UltimoLote < out.VistoLote {
		out.UltimoLote = out.VistoLote
	}
	out.ConflitoIdentidade = confIdent
	out.Conflito = atual.Conflito || novo.Conflito || confIdent || confIni || confFim || confStatus
	return out
}
