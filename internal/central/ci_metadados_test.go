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
