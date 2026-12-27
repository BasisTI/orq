package central

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/refs"
)

func TestVariantesR4IdentidadeSQL(t *testing.T) {
	s := novoStore(t)
	for _, url := range []string{
		"http://github.com:80/BasisTI/orq/pull/88?x=1",
		"https://GitLab.test.:00443/Grupo/App/-/merge_requests/41/",
		"http://gitlab.test:8181/Grupo/App/-/merge_requests/41",
		"https://gitlab.test.:08182/Grupo/App/-/merge_requests/41",
		"http://[::1]:8181/Grupo/App/-/merge_requests/41",
	} {
		mr, e := refs.ParseMR(url)
		exigirR2(t, e)
		id, e := refs.IdentidadePR(url)
		exigirR2(t, e)
		var obtido string
		exigirR2(t, s.db.QueryRow("SELECT "+identidadePRSQL("$1::text"), mr.URL).Scan(&obtido))
		if obtido != id {
			t.Errorf("%s: SQL %q, Go %q", url, obtido, id)
		}
	}
}

func TestVariantesR4VigilanciaPortas(t *testing.T) {
	s, ctx, c, o, u := prepararAmbienteRetomada(t, 172)
	const primeira = "http://gitlab.test:8181/Grupo/App/-/merge_requests/41"
	const segunda = "http://gitlab.test:8182/Grupo/App/-/merge_requests/41"
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for url, sha := range map[string]string{primeira: a, segunda: b} {
		_, _, e := s.AdicionarMR(ctx, &c, u, url)
		exigirR2(t, e)
		exigirR2(t, s.GravarMR(ctx, url, ValorMR{Estado: "aberta", SHA: sha}, nil))
	}
	r, e := s.ReservarCapacidade(ctx, &c, PedidoReserva{OndaID: o.ID, US: &u, Classe: ClasseRevisor, Papel: "revisao", Dono: c.Nome, ChaveIdempotente: "revisao", TTLMS: 300000})
	exigirR2(t, e)
	zero := 0
	observar := func(url, sha string) (EventoAcompanhamento, bool, error) {
		return s.RegistrarObservacaoAcompanhamento(ctx, ObservacaoLocalAcompanhamento{
			OndaID: o.ID, US: &u, Ciclo: 1, Rodada: 1, Papel: "revisao", ReservaID: r.ID, ReservaGeracao: r.Geracao, Tipo: TipoEventoRelatorioEntregue,
			Evidencia: EvidenciaObservacaoLocal{PRURL: url, SHAAlvo: sha, RelatorioHash: strings.Repeat("e", 64), RelatorioVeredito: "aprovada", AchadosBloqueantes: &zero, AchadosSerios: &zero},
		})
	}
	for _, tc := range []struct{ url, sha, codigo string }{
		{strings.Replace(primeira, "8181", "8183", 1), a, "pr_divergente_da_mr"},
		{strings.Replace(primeira, ":8181", "", 1), a, "pr_divergente_da_mr"},
		{primeira, b, "sha_divergente_da_mr"},
		{segunda, a, "sha_divergente_da_mr"},
	} {
		if _, _, e := observar(tc.url, tc.sha); codigoErro(e) != tc.codigo {
			t.Fatalf("%s: esperava %s, veio %v", tc.url, tc.codigo, e)
		}
	}
	alias, e := refs.IdentidadePR(primeira)
	exigirR2(t, e)
	ev, nova, e := observar(alias, a)
	if e != nil || !nova || ev.Evidencia["pr_url"] != alias {
		t.Fatalf("entrega %+v %v", ev, e)
	}
	if rep, nova, e := observar(primeira, a); e != nil || nova || rep.EventoUID != ev.EventoUID {
		t.Fatalf("replay %+v %v", rep, e)
	}
	exigirR2(t, s.AvaliarVigilancia(ctx, o.ID))
	ds, e := s.ConsultarVigilancia(ctx, o.ID, &u)
	if e != nil || len(ds) != 1 || len(ds[0].Entregas) != 1 || ds[0].Entregas[0].PR != primeira || ds[0].Entregas[0].SHA != a {
		t.Fatalf("diagnóstico %+v %v", ds, e)
	}
	// A mesma tentativa não pode ser reconciliada por transição de outra porta.
	inserir := func(chave, url string) int64 {
		t.Helper()
		var id int64
		err := s.db.QueryRow(`INSERT INTO transicao_execucao(chave_idempotente,conteudo_hash,onda_id,projeto,ref,ciclo,rodada,origem_etapa,pr_url,sha,papel_produtor,reserva_produtora_id,reserva_produtora_geracao,coordenador,titular_execucao,estado,criado_em,atualizado_em,relatorio_hash)
 VALUES($1,'h',$2,'orq',172,1,1,'revisao',$3,$4,'revisao',$5,$6,$7,'teste','em_andamento',$8,$8,$9) RETURNING id`, chave, o.ID, url, a, r.ID, r.Geracao, c.Nome, s.agora(), strings.Repeat("e", 64)).Scan(&id)
		exigirR2(t, err)
		return id
	}
	conferir := func(id int64) {
		t.Helper()
		q, err := s.ReconciliarEntregasOnda(ctx, PedidoEntregas{OndaID: o.ID, Coordenador: c.Nome})
		if err != nil || len(q.Entregas) != 1 || q.Entregas[0].TransicaoID != id {
			t.Fatalf("reconciliação %+v %v", q.Entregas, err)
		}
	}
	inserir("outra", segunda)
	conferir(0)
	conferir(inserir("correta", primeira))
	// Grafias duplicadas com caches incompatíveis exigem conferência.
	_, _, e = s.AdicionarMR(ctx, &c, u, alias)
	exigirR2(t, e)
	exigirR2(t, s.GravarMR(ctx, alias, ValorMR{Estado: "aberta", SHA: b}, nil))
	if _, _, e = observar(primeira, a); codigoErro(e) != "sha_divergente_da_mr" {
		t.Fatalf("cache incompatível: %v", e)
	}
	ds, e = s.ConsultarVigilancia(ctx, o.ID, &u)
	if e != nil || len(ds) != 1 || ds[0].Motivo != "entrega_ambigua" {
		t.Fatalf("ambiguidade %+v %v", ds, e)
	}
}
