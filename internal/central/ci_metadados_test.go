package central

import "testing"

func TestCIMetadadosProdutorComutativoEConflito(t *testing.T) {
	casosParciais := [][3]string{
		{"suite:1020", "app:20|suite:1020", "app:20|suite:1020"},
		{"app:20", "app:20|suite:1020", "app:20|suite:1020"},
		{"app:20", "suite:1020", "app:20|suite:1020"},
		{"suite:1020|app:20", "app:20", "app:20|suite:1020"},
		{"", "suite:1020", "suite:1020"},
	}
	for _, tc := range casosParciais {
		m1, c1 := MesclarProdutorCI(tc[0], tc[1])
		m2, c2 := MesclarProdutorCI(tc[1], tc[0])
		if c1 || c2 {
			t.Fatalf("parciais (%q, %q) não deveriam gerar conflito: c1=%v c2=%v", tc[0], tc[1], c1, c2)
		}
		if m1 != tc[2] || m2 != tc[2] {
			t.Fatalf("esperado %q comutativo, veio m1=%q m2=%q", tc[2], m1, m2)
		}
		// Idempotência
		m3, c3 := MesclarProdutorCI(m1, m1)
		if c3 || m3 != m1 {
			t.Fatalf("não idempotente para %q: m3=%q c3=%v", m1, m3, c3)
		}
	}

	if _, conf := MesclarProdutorCI("app:20|suite:1020", "app:30|suite:1020"); !conf {
		t.Fatalf("troca de app 20->30 deveria marcar conflito")
	}
	if _, conf := MesclarProdutorCI("app:20|suite:1020", "app:20|suite:1021"); !conf {
		t.Fatalf("troca de suite 1020->1021 deveria marcar conflito")
	}
	// B1 R16: jamais incorporar suite de um app contraditório
	if p, conf := MesclarProdutorCI("app:20", "app:30|suite:1020"); !conf || p != "app:20" {
		t.Fatalf("amostra incompatível não pode incorporar suite: p=%q conf=%v", p, conf)
	}
	if p, conf := MesclarProdutorCI("app:30|suite:1020", "app:20"); !conf || p != "app:30|suite:1020" {
		t.Fatalf("ordem inversa incompatível deve preservar anterior e marcar conflito: p=%q conf=%v", p, conf)
	}
	// Produtor externo livre contraditório
	if p, conf := MesclarProdutorCI("ci-externo-a", "ci-externo-b|suite:1020"); !conf || p != "ci-externo-a" {
		t.Fatalf("produtor externo contraditório não pode incorporar suite: p=%q conf=%v", p, conf)
	}
}

func TestCIMetadadosAppIDVersusSlug(t *testing.T) {
	// app_slug é descartado na normalização; identidade depende apenas de app numérico e suite (R18)
	if got := NormalizarProdutorCI("app:20|app_slug:build|suite:1020"); got != "app:20|suite:1020" {
		t.Fatalf("app_slug deveria ser descartado: veio %q", got)
	}
	if got := NormalizarProdutorCI("app_slug:build|suite:1020"); got != "suite:1020" {
		t.Fatalf("app_slug isolado deveria ser descartado: veio %q", got)
	}

	// Omissão e enriquecimento de app.id nas duas ordens preservam app:20 sem conflito
	p1, c1 := MesclarProdutorCI("app:20|suite:1020", "suite:1020")
	p2, c2 := MesclarProdutorCI("suite:1020", "app:20|suite:1020")
	if c1 || c2 || p1 != "app:20|suite:1020" || p2 != p1 {
		t.Fatalf("omissão/enriquecimento de app.id falhou: (%q,%v) vs (%q,%v)", p1, c1, p2, c2)
	}

	// IDs divergentes (mesmo com slug igual descartado): DEVE gerar conflito sem incorporar suite
	if p, conf := MesclarProdutorCI("app:20|app_slug:build", "app:30|app_slug:build|suite:1020"); !conf || p != "app:20" {
		t.Fatalf("IDs divergentes deveriam marcar conflito sem incorporar suite: p=%q conf=%v", p, conf)
	}

	// ProdutoresSubstituiveisCI: exige igualdade canônica (app numérico e suite), sem inferir com ID ausente
	if !ProdutoresSubstituiveisCI("app:20|app_slug:build|suite:1020", "app:20|app_slug:build-v2|suite:1020") {
		t.Fatalf("mesmo app.id e suite com slug diferente deveria permitir substituição")
	}
	if !ProdutoresSubstituiveisCI("app:20|app_slug:build|suite:1020", "app:20|suite:1020") {
		t.Fatalf("mesmo app.id e suite com slug omitido deveria permitir substituição")
	}
	if ProdutoresSubstituiveisCI("app:20|suite:1020", "app:30|suite:1020") {
		t.Fatalf("app.id divergente nunca pode substituir")
	}
	if ProdutoresSubstituiveisCI("app:20|suite:1020", "suite:1020") {
		t.Fatalf("ausência de app.id no novo não pode provar substituição de app:20")
	}
	if ProdutoresSubstituiveisCI("suite:1020", "app:20|suite:1020") {
		t.Fatalf("ausência de app.id no anterior não pode provar substituição")
	}
	if ProdutoresSubstituiveisCI("", "") {
		t.Fatalf("duas identidades vazias nunca podem provar origem comum entre IDs distintos (B1 R19)")
	}
	if !ProdutoresSubstituiveisCI("suite:1020", "suite:1020") || !ProdutoresSubstituiveisCI("app:20", "app:20") {
		t.Fatalf("evidência canônica positiva igual (app ou suite) deveria permitir substituição")
	}
}

func TestCIMetadadosIdentidadeBlocoEMonotonicidade(t *testing.T) {
	// Conflito em external_id impede incorporar produtor da amostra incompatível
	n, p, e, ci := MesclarIdentidadeCI("unit", "app:20", "linux", "unit", "app:20|suite:1020", "windows")
	if !ci || n != "unit" || p != "app:20" || e != "linux" {
		t.Fatalf("conflito de external_id não pode complementar suite: (%q,%q,%q,%v)", n, p, e, ci)
	}
	// Conflito em nome do job impede incorporar produtor e external_id
	n, p, e, ci = MesclarIdentidadeCI("unit", "app:20", "", "unit-outro", "app:20|suite:1020", "linux")
	if !ci || n != "unit" || p != "app:20" || e != "" {
		t.Fatalf("conflito de nome não pode complementar identidade: (%q,%q,%q,%v)", n, p, e, ci)
	}
	// Complementação compatível completa todos os campos sem conflito
	n, p, e, ci = MesclarIdentidadeCI("unit", "app:20", "", "unit", "app:20|suite:1020", "linux")
	if ci || n != "unit" || p != "app:20|suite:1020" || e != "linux" {
		t.Fatalf("complementação compatível falhou: (%q,%q,%q,%v)", n, p, e, ci)
	}

	// Separação entre conflito temporal e ConflitoIdentidade em MesclarCheckCI
	f1 := "2026-12-13T10:05:00Z"
	f2 := "2026-12-13T10:11:00Z"
	base := CheckCI{Job: "unit", Produtor: "app:20|suite:1020", ExternalID: "linux", Status: "failed", FinalizadoEm: &f1, VistoLote: 1, UltimoLote: 1}
	tempDiff := CheckCI{Job: "unit", Produtor: "app:20|suite:1020", ExternalID: "linux", Status: "failed", FinalizadoEm: &f2, UltimoLote: 2}
	resTemp := MesclarCheckCI(base, tempDiff)
	if !resTemp.Conflito || resTemp.ConflitoIdentidade {
		t.Fatalf("divergência apenas temporal deve marcar Conflito=true e ConflitoIdentidade=false: %+v", resTemp)
	}
	if resTemp.FinalizadoEm == nil || *resTemp.FinalizadoEm != f2 {
		t.Fatalf("divergência temporal deve manter fim mais tarde %s, veio %v", f2, resTemp.FinalizadoEm)
	}

	// Conflito de identidade é monotônico e impede complementação posterior
	idBase := CheckCI{Job: "unit", Produtor: "app:20", ExternalID: "linux", Status: "failed", VistoLote: 1, UltimoLote: 1}
	idBad := CheckCI{Job: "unit", Produtor: "app:30|suite:1020", ExternalID: "linux", Status: "failed", UltimoLote: 2}
	idGoodLate := CheckCI{Job: "unit", Produtor: "app:20|suite:1020", ExternalID: "linux", Status: "failed", UltimoLote: 3}
	res1 := MesclarCheckCI(idBase, idBad)
	if !res1.ConflitoIdentidade || !res1.Conflito || res1.Produtor != "app:20" {
		t.Fatalf("conflito de identidade deve travar sem incorporar suite: %+v", res1)
	}
	res2 := MesclarCheckCI(res1, idGoodLate)
	if !res2.ConflitoIdentidade || res2.Produtor != "app:20" {
		t.Fatalf("ConflitoIdentidade deve permanecer monotônico após amostra posterior: %+v", res2)
	}
}

func TestCIMetadadosInstanteFusoPrecisaoEEnvelopeComutativo(t *testing.T) {
	// Equivalência semântica de fuso e fração zero (S2 R15)
	equivalentes := [][2]string{
		{"2026-12-13T10:00:00Z", "2026-12-13T10:00:00+00:00"},
		{"2026-12-13T10:00:00Z", "2026-12-13T07:00:00-03:00"},
		{"2026-12-13T10:00:00.000Z", "2026-12-13T10:00:00Z"},
		{"2026-12-13T10:05:00.500Z", "2026-12-13T07:05:00.500000000-03:00"},
	}
	for _, tc := range equivalentes {
		for _, modo := range []ModoInstanteCI{ModoInstanteInicio, ModoInstanteFim} {
			m1, c1 := MesclarInstanteCI(tc[0], tc[1], modo)
			m2, c2 := MesclarInstanteCI(tc[1], tc[0], modo)
			if c1 || c2 || m1 != m2 {
				t.Fatalf("equivalentes (%q, %q) modo=%v: m1=%q c1=%v m2=%q c2=%v", tc[0], tc[1], modo, m1, c1, m2, c2)
			}
		}
	}

	// Conflito temporal comutativo: início preserva min, fim preserva max (B1 R15)
	ini1, ci1 := MesclarInstanteCI("2026-12-13T10:05:00.5Z", "2026-12-13T10:05:00.4Z", ModoInstanteInicio)
	ini2, ci2 := MesclarInstanteCI("2026-12-13T10:05:00.4Z", "2026-12-13T10:05:00.5Z", ModoInstanteInicio)
	if !ci1 || !ci2 || ini1 != "2026-12-13T10:05:00.4Z" || ini2 != ini1 {
		t.Fatalf("início divergente deveria preservar min comutativo: (%q,%v) vs (%q,%v)", ini1, ci1, ini2, ci2)
	}

	fim1, cf1 := MesclarInstanteCI("2026-12-13T10:05:00Z", "2026-12-13T10:11:00Z", ModoInstanteFim)
	fim2, cf2 := MesclarInstanteCI("2026-12-13T10:11:00Z", "2026-12-13T10:05:00Z", ModoInstanteFim)
	if !cf1 || !cf2 || fim1 != "2026-12-13T10:11:00Z" || fim2 != fim1 {
		t.Fatalf("fim divergente deveria preservar max comutativo: (%q,%v) vs (%q,%v)", fim1, cf1, fim2, cf2)
	}

	// Valor malformado marca conflito e não é mascarado
	mInv, cInv := MesclarInstanteCI("2026-12-13T10:05:00Z", "nao-e-data", ModoInstanteFim)
	if !cInv || mInv != "nao-e-data" {
		t.Fatalf("valor inválido deveria marcar conflito e ser preservado: m=%q c=%v", mInv, cInv)
	}
}
