package central

import (
	"sort"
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
			if v != "" {
				comp[k] = v
			}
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

// MesclarProdutorCI funde dois produtores por componentes (ex.: app, suite) de forma idempotente
// e comutativa para campos parciais (S1 R15):
//   - componente ausente em um dos lados é incorporado sem conflito;
//   - componente presente em ambos com o mesmo valor é igual semanticamente sem conflito;
//   - componente presente em ambos com valores distintos marca conflito e preserva o valor já registrado.
func MesclarProdutorCI(atual, novo string) (string, bool) {
	cA := parseComponentesProdutorCI(atual)
	cB := parseComponentesProdutorCI(novo)
	if len(cA) == 0 {
		return formatarComponentesProdutorCI(cB), false
	}
	if len(cB) == 0 {
		return formatarComponentesProdutorCI(cA), false
	}
	res := make(map[string]string, len(cA)+len(cB))
	for k, v := range cA {
		res[k] = v
	}
	conflito := false
	for k, vB := range cB {
		if vA, existe := res[k]; !existe {
			res[k] = vB
		} else if vA != vB {
			conflito = true
		}
	}
	return formatarComponentesProdutorCI(res), conflito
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
//   - funde produtor por componentes, external_id e instantes RFC3339Nano (início mais cedo, fim mais tarde);
//   - mantém visto_lote imutável e avança ultimo_lote monotonicamente;
//   - acumula conflito monotonicamente sem impedir enriquecimento compatível.
func MesclarCheckCI(atual, novo CheckCI) CheckCI {
	out := atual
	prod, confProd := MesclarProdutorCI(atual.Produtor, novo.Produtor)
	ext, confExt := MesclarExternalIDCI(atual.ExternalID, novo.ExternalID)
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

	out.Produtor = prod
	out.ExternalID = ext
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
	out.Conflito = atual.Conflito || novo.Conflito || confProd || confExt || confIni || confFim || confStatus
	return out
}
