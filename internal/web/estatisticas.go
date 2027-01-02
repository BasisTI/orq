package web

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type parChaveValor struct {
	Chave string
	Valor int64
}

type linhaPercentis struct {
	Rotulo   string
	Amostras int
	P50      string
	P90      string
}

type paginaEstatisticas struct {
	base
	Rel              central.RelatorioEstatisticas
	PeriodoAtivo     string
	FiltroProjeto    string
	FiltroOnda       string
	FiltroDe         string
	FiltroAte        string
	TemposLinhas     []linhaPercentis
	EsperaLinhas     []linhaPercentis
	MaiorIdadePend   string
	MaiorOciosWorker string
	TaxaPrimeira     string
	RodadasAprov     string
	USPorStatus      []parChaveValor
	EnviosPorSinal   []parChaveValor
	ErrosDaemon      []parChaveValor
}

func formatarSegWeb(seg int64) string {
	if seg < 60 {
		return fmt.Sprintf("%ds", seg)
	}
	if seg < 3600 {
		return fmt.Sprintf("%dm%02ds", seg/60, seg%60)
	}
	return fmt.Sprintf("%dh%02dm", seg/3600, (seg%3600)/60)
}

func linhaDePercentis(rotulo string, p central.PercentisSegundos) linhaPercentis {
	if p.Amostras == 0 || p.P50S == nil || p.P90S == nil {
		return linhaPercentis{Rotulo: rotulo, Amostras: 0, P50: "—", P90: "—"}
	}
	return linhaPercentis{
		Rotulo:   rotulo,
		Amostras: p.Amostras,
		P50:      formatarSegWeb(*p.P50S),
		P90:      formatarSegWeb(*p.P90S),
	}
}

func mapaOrdenado(m map[string]int64) []parChaveValor {
	if len(m) == 0 {
		return nil
	}
	chaves := make([]string, 0, len(m))
	for k := range m {
		chaves = append(chaves, k)
	}
	sort.Strings(chaves)
	out := make([]parChaveValor, 0, len(chaves))
	for _, k := range chaves {
		out = append(out, parChaveValor{Chave: k, Valor: m[k]})
	}
	return out
}

func (s *Servidor) estatisticas(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	periodo := strings.TrimSpace(q.Get("periodo"))
	de := strings.TrimSpace(q.Get("de"))
	ate := strings.TrimSpace(q.Get("ate"))
	projeto := strings.TrimSpace(q.Get("projeto"))
	rawOnda := strings.TrimSpace(q.Get("onda"))

	f := central.FiltroEstatisticas{
		Projeto: projeto,
		De:      de,
		Ate:     ate,
	}
	if rawOnda != "" {
		id, err := strconv.ParseInt(rawOnda, 10, 64)
		if err != nil || id <= 0 {
			s.erro(w, r, http.StatusBadRequest, "Filtro inválido", "O número da onda precisa ser um inteiro positivo.", "/estatisticas")
			return
		}
		f.OndaID = id
	}
	if de == "" && ate == "" && f.OndaID == 0 {
		agora := s.agora().UTC()
		switch periodo {
		case "7d":
			f.De = agora.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
			f.Ate = agora.Format(time.RFC3339)
		case "90d":
			f.De = agora.Add(-90 * 24 * time.Hour).Format(time.RFC3339)
			f.Ate = agora.Format(time.RFC3339)
		default:
			periodo = "30d"
			f.De = agora.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
			f.Ate = agora.Format(time.RFC3339)
		}
	}

	rel, err := s.fonte().ConsultarEstatisticasConsolidadas(r.Context(), f)
	if err != nil {
		e := output.AsError(err)
		if e.Exit == output.ExitUsage {
			s.erro(w, r, http.StatusBadRequest, "Filtro inválido", e.Cause, "/estatisticas")
			return
		}
		if e.Exit == output.ExitNotFound {
			s.erro(w, r, http.StatusNotFound, "Onda não encontrada", e.Cause, "/estatisticas")
			return
		}
		s.falha(w, r, err, "/")
		return
	}

	b := s.comAbasResumo(r, base{
		Titulo:  "Estatísticas",
		Usuario: usuarioDe(r),
		Larga:   true,
		Ativa:   "estatisticas",
	}, "")

	tempos := []linhaPercentis{
		linhaDePercentis("Duração de ondas encerradas", rel.Tempos.OndaDuracao),
		linhaDePercentis("Ciclo completo de US", rel.Tempos.USCicloDuracao),
		linhaDePercentis("Pipelines de CI", rel.Tempos.CIDuracao),
	}
	for _, ep := range rel.Tempos.ExecucaoPorPapel {
		tempos = append(tempos, linhaDePercentis("Execução ("+ep.Papel+")", ep.Duracao))
	}

	esperas := []linhaPercentis{
		linhaDePercentis("Pendência até resposta", rel.Ociosidade.PendenciaAteResposta),
		linhaDePercentis("Pendência até resolução", rel.Ociosidade.PendenciaAteResolucao),
	}

	maiorPend := "—"
	if rel.Ociosidade.MaiorIdadePendenciaS != nil {
		maiorPend = formatarSegWeb(*rel.Ociosidade.MaiorIdadePendenciaS)
	}
	maiorWorker := "—"
	if rel.Ociosidade.MaiorOciosidadeWorkerS != nil {
		maiorWorker = formatarSegWeb(*rel.Ociosidade.MaiorOciosidadeWorkerS)
	}
	taxaPrim := "—"
	if rel.Qualidade.TaxaPrimeiraRodadaPct != nil {
		taxaPrim = fmt.Sprintf("%.1f%%", *rel.Qualidade.TaxaPrimeiraRodadaPct)
	}
	rodAprov := "—"
	if rel.Qualidade.RodadasAteAprovacao.Amostras > 0 && rel.Qualidade.RodadasAteAprovacao.P50S != nil && rel.Qualidade.RodadasAteAprovacao.P90S != nil {
		rodAprov = fmt.Sprintf("P50=%d · P90=%d (n=%d)", *rel.Qualidade.RodadasAteAprovacao.P50S, *rel.Qualidade.RodadasAteAprovacao.P90S, rel.Qualidade.RodadasAteAprovacao.Amostras)
	}

	d := paginaEstatisticas{
		base:             b,
		Rel:              rel,
		PeriodoAtivo:     periodo,
		FiltroProjeto:    projeto,
		FiltroOnda:       rawOnda,
		FiltroDe:         de,
		FiltroAte:        ate,
		TemposLinhas:     tempos,
		EsperaLinhas:     esperas,
		MaiorIdadePend:   maiorPend,
		MaiorOciosWorker: maiorWorker,
		TaxaPrimeira:     taxaPrim,
		RodadasAprov:     rodAprov,
		USPorStatus:      mapaOrdenado(rel.Saude.USPorStatus),
		EnviosPorSinal:   mapaOrdenado(rel.Saude.WorkerEnviosPorSinal),
		ErrosDaemon:      mapaOrdenado(rel.Saude.DaemonErrosPorSubsistema),
	}
	s.pagina(w, http.StatusOK, "estatisticas", d)
}
