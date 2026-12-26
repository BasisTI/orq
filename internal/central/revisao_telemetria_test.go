package central

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func ponteiro[T any](v T) *T { return &v }

func TestRevisaoZeroAchadosVsAusenteECausasETrocaDeModelo(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return t0 }

	a := coord(t, s, "a", "w1:p1", "orq")
	o := onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87"), us(t, "88")}})

	// US 87: r1 devolvida por Astra com achados e causa=codigo; r2 devolvida por Fable por CI com 0 achados;
	// r3 aprovada por Sol com 0 achados explícitos.
	s.Now = func() time.Time { return t0.Add(5 * time.Minute) }
	r1, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       1,
		SHA:          ponteiro("ABCDEF1234567"),
		Resultado:    "devolvida",
		Modelo:       ponteiro("gpt-6.3-astra"),
		Esforco:      ponteiro("medium"),
		Achados:      &AchadosRevisao{Bloqueante: 2, Serio: 1, Menor: 3},
		CausaRetorno: ponteiro("codigo"),
		Observacao:   ponteiro("faltou validar erro"),
	})
	if err != nil || !r1.Criada || r1.Atualizada {
		t.Fatalf("r1 = %+v, %v", r1, err)
	}
	if r1.Revisao.Familia == nil || *r1.Revisao.Familia != "gpt" || r1.Revisao.SHA == nil || *r1.Revisao.SHA != "abcdef1234567" {
		t.Fatalf("r1 derivação = %+v", r1.Revisao)
	}

	// Reenvio idêntico da r1: idempotente, sem dupla contagem nem evento extra no diário.
	r1Dup, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       1,
		SHA:          ponteiro("abcdef1234567"),
		Resultado:    "devolvida",
		Modelo:       ponteiro("gpt-6.3-astra"),
		Esforco:      ponteiro("medium"),
		Achados:      &AchadosRevisao{Bloqueante: 2, Serio: 1, Menor: 3},
		CausaRetorno: ponteiro("codigo"),
		Observacao:   ponteiro("faltou validar erro"),
	})
	if err != nil || r1Dup.Criada || r1Dup.Atualizada || r1Dup.Revisao.ID != r1.Revisao.ID {
		t.Fatalf("reenvio r1 = %+v, %v", r1Dup, err)
	}

	// Correção da r1: atualiza sem duplicar e grava anterior no diário.
	s.Now = func() time.Time { return t0.Add(6 * time.Minute) }
	r1Cor, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       1,
		SHA:          ponteiro("abcdef1234567"),
		Resultado:    "devolvida",
		Modelo:       ponteiro("gpt-6.3-astra"),
		Esforco:      ponteiro("medium"),
		Achados:      &AchadosRevisao{Bloqueante: 2, Serio: 1, Menor: 4},
		CausaRetorno: ponteiro("codigo"),
		Observacao:   ponteiro("faltou validar erro"),
	})
	if err != nil || r1Cor.Criada || !r1Cor.Atualizada || r1Cor.Revisao.ID != r1.Revisao.ID || r1Cor.Revisao.Achados.Menor != 4 {
		t.Fatalf("correção r1 = %+v, %v", r1Cor, err)
	}

	// r2 devolvida por CI com 0 achados (troca de modelo para Claude).
	s.Now = func() time.Time { return t0.Add(20 * time.Minute) }
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       2,
		SHA:          ponteiro("1111111"),
		Resultado:    "devolvida",
		Modelo:       ponteiro("claude-fable-5-2"),
		Esforco:      ponteiro("high"),
		Achados:      &AchadosRevisao{Bloqueante: 0, Serio: 0, Menor: 0},
		CausaRetorno: ponteiro("ci"),
	}); err != nil {
		t.Fatal(err)
	}

	// r3 aprovada com zero achados explícitos (troca de modelo para Sol).
	s.Now = func() time.Time { return t0.Add(35 * time.Minute) }
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:    3,
		SHA:       ponteiro("2222222"),
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.1-sol"),
		Esforco:   ponteiro("medium"),
		Achados:   &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}

	// US 88: r1 aprovada com achados AUSENTES (nil) — deve distinguir de zero achados!
	s.Now = func() time.Time { return t0.Add(40 * time.Minute) }
	r88, err := s.RegistrarRevisao(ctx, &a, us(t, "88"), NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.1-sol"),
		Esforco:   ponteiro("medium"),
		Achados:   nil,
	})
	if err != nil || !r88.Criada || r88.Revisao.Achados != nil {
		t.Fatalf("r88 = %+v, %v", r88, err)
	}

	// Reabrir US 87 (done -> exec --forcar): abre ciclo 2 e conserva histórico do ciclo 1!
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	uReab, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "exec", Forcar: true})
	if err != nil || !alterada || uReab.Ciclo != 2 {
		t.Fatalf("reabertura = %+v, %v, %v", uReab, alterada, err)
	}
	s.Now = func() time.Time { return t0.Add(60 * time.Minute) }
	r87c2, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       1,
		Resultado:    "devolvida",
		Modelo:       ponteiro("gpt-6.3-astra"),
		Esforco:      ponteiro("medium"),
		Achados:      &AchadosRevisao{Bloqueante: 1},
		CausaRetorno: ponteiro("evidencia_insuficiente"),
	})
	if err != nil || !r87c2.Criada || r87c2.Revisao.Ciclo != 2 {
		t.Fatalf("r87c2 = %+v, %v", r87c2, err)
	}

	// Snapshot expõe todas as rodadas preservadas (3 do ciclo 1 + 1 do ciclo 2) e distingue zero vs null em JSON.
	snap, err := s.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	u87 := snap.Coordenadores[0].Ondas[0].US[0]
	u88 := snap.Coordenadores[0].Ondas[0].US[1]
	if len(u87.Revisoes) != 4 || u87.Revisoes[0].Ciclo != 1 || u87.Revisoes[3].Ciclo != 2 {
		t.Fatalf("u87 revisoes = %+v", u87.Revisoes)
	}
	b87, _ := json.Marshal(u87.Revisoes[2])
	if !strings.Contains(string(b87), `"achados":{"bloqueante":0,"serio":0,"menor":0}`) {
		t.Fatalf("zero achados mal serializado: %s", b87)
	}
	b88, _ := json.Marshal(u88.Revisoes[0])
	if !strings.Contains(string(b88), `"achados":null`) {
		t.Fatalf("achados ausentes mal serializado: %s", b88)
	}

	// ConsultarMetricas agrega corretamente por modelo, projeto, período e US/ciclo.
	rel, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{Projeto: "orq", De: "2026-12-10", Ate: "2026-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rel.Revisoes) != 5 {
		t.Fatalf("total revisoes = %d, queria 5", len(rel.Revisoes))
	}
	// Verifica gpt-6.1-sol: 2 rodadas aprovadas, 1 com zero achados (u87 r3) e 1 com achados ausentes (u88 r1).
	var achouSol bool
	for _, m := range rel.PorModelo {
		if m.Modelo != nil && *m.Modelo == "gpt-6.1-sol" {
			achouSol = true
			if m.Rodadas != 2 || m.Aprovadas != 2 || m.ComAchadosInformados != 1 || m.SemAchadosInformados != 1 || m.AprovadasZeroAchados != 1 {
				t.Fatalf("sol = %+v", m)
			}
		}
	}
	if !achouSol {
		t.Fatalf("sol ausente em %+v", rel.PorModelo)
	}
	// Verifica USRodadas: u87 c1 aprovada na 3ª rodada; u87 c2 ainda não aprovada (nil).
	for _, ur := range rel.USRodadas {
		if ur.US == "orq/87" && ur.Ciclo == 1 {
			if !ur.Aprovada || ur.RodadasAteAprovacao == nil || *ur.RodadasAteAprovacao != 3 {
				t.Fatalf("u87 c1 = %+v", ur)
			}
		}
		if ur.US == "orq/87" && ur.Ciclo == 2 {
			if ur.Aprovada || ur.RodadasAteAprovacao != nil {
				t.Fatalf("u87 c2 = %+v", ur)
			}
		}
	}

	// Filtro por modelo retorna só as rodadas daquele modelo.
	relAstra, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{Modelo: "gpt-6.3-astra"})
	if err != nil || len(relAstra.Revisoes) != 2 {
		t.Fatalf("filtro astra = %+v, %v", relAstra.Revisoes, err)
	}

	// Diário traz us.revisao incluindo a correção com anterior e sem duplicar no reenvio idêntico.
	es, err := s.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	nRevEv := 0
	temAnterior := false
	for _, e := range es {
		if e.Tipo == "us.revisao" {
			nRevEv++
			if strings.Contains(string(e.Detalhe), `"atualizada":true`) && strings.Contains(string(e.Detalhe), `"anterior":`) {
				temAnterior = true
			}
		}
	}
	// 5 criações + 1 correção = 6 eventos (reenvio idêntico não gera evento).
	if nRevEv != 6 || !temAnterior {
		t.Fatalf("eventos us.revisao = %d, temAnterior=%v", nRevEv, temAnterior)
	}
}

func TestStatusComAchadosUsaModeloDoRevisor(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "exec", Modelo: ponteiro("gemini-4-neon"), Esforco: ponteiro("medium"), Rodada: ponteiro(1)}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "rev", Modelo: ponteiro("gpt-6.3-astra"), Esforco: ponteiro("medium"), Rodada: ponteiro(1)}); err != nil {
		t.Fatal(err)
	}
	// Retorno da revisão para exec com --achados e --causa-retorno.
	u, alterada, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{
		Status:       "exec",
		Rodada:       ponteiro(1),
		Achados:      &AchadosRevisao{Bloqueante: 1, Serio: 2, Menor: 0},
		CausaRetorno: ponteiro("codigo"),
		SHA:          ponteiro("deadbeef"),
	})
	if err != nil || !alterada || len(u.Revisoes) != 1 {
		t.Fatalf("retorno = %+v, %v, %v", u, alterada, err)
	}
	r := u.Revisoes[0]
	if r.Resultado != "devolvida" || r.Modelo == nil || *r.Modelo != "gpt-6.3-astra" || r.Familia == nil || *r.Familia != "gpt" || r.Achados == nil || r.Achados.Bloqueante != 1 || r.Achados.Serio != 2 {
		t.Fatalf("revisão via status = %+v", r)
	}
}

func TestTelemetriaDuasPendenciasSimultaneasEUniaoDeIntervalos(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ts := func(min int) *string {
		v := base.Add(time.Duration(min) * time.Minute).Format(time.RFC3339)
		return &v
	}
	s.Now = func() time.Time { return base }

	a := coord(t, s, "a", "w1:p1", "orq")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	// Abre duas pendências simultâneas reais na Central.
	p1, err := s.AbrirPendencia(ctx, &a, us(t, "87"), "decisao", "Pergunta 1", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.AbrirPendencia(ctx, &a, us(t, "87"), "decisao", "Pergunta 2", "w1:p2")
	if err != nil {
		t.Fatal(err)
	}

	reg := func(n NovoEventoTelemetria) ResultadoTelemetria {
		t.Helper()
		res, err := s.RegistrarTelemetria(ctx, &a, us(t, "87"), n)
		if err != nil {
			t.Fatalf("RegistrarTelemetria(%s/%s): %v", n.Tipo, n.Chave, err)
		}
		return res
	}

	// Elegível às 10:00, despacho r1 às 10:05 (fila = 5 min = 300s).
	reg(NovoEventoTelemetria{Tipo: "elegivel", Chave: "c1-eleg", OrigemEm: ts(0)})
	reg(NovoEventoTelemetria{Tipo: "despacho", Chave: "c1-r1-exec", Rodada: ponteiro(1), Papel: ponteiro("implementacao"), Modelo: ponteiro("gemini-4-neon"), OrigemEm: ts(5)})

	// Duas pendências simultâneas:
	// P1 bloqueia 10:10 -> resposta 10:25 -> retomada 10:40
	// P2 bloqueia 10:20 -> resposta 10:35 -> retomada 10:50
	b1 := reg(NovoEventoTelemetria{Tipo: "bloqueio", Chave: "bloq-p1", Referencia: ponteiro(p1.ID), Causa: ponteiro("pendencia"), OrigemEm: ts(10)})
	if !b1.Criado {
		t.Fatal("b1 deveria ser criado")
	}
	// Reenvio idêntico não duplica.
	b1Dup := reg(NovoEventoTelemetria{Tipo: "bloqueio", Chave: "bloq-p1", Referencia: ponteiro(p1.ID), Causa: ponteiro("pendencia"), OrigemEm: ts(10)})
	if b1Dup.Criado || b1Dup.Evento.ID != b1.Evento.ID {
		t.Fatalf("reenvio b1 = %+v", b1Dup)
	}
	reg(NovoEventoTelemetria{Tipo: "bloqueio", Chave: "bloq-p2", Referencia: ponteiro(p2.ID), Causa: ponteiro("pendencia"), OrigemEm: ts(20)})
	reg(NovoEventoTelemetria{Tipo: "resposta", Chave: "resp-p1", Referencia: ponteiro(p1.ID), OrigemEm: ts(25)})
	reg(NovoEventoTelemetria{Tipo: "resposta", Chave: "resp-p2", Referencia: ponteiro(p2.ID), OrigemEm: ts(35)})

	// Resolver as pendências na Central NÃO demonstra retomada!
	if _, err := s.ResolverPendencia(ctx, &a, refs.Pend{US: us(t, "87"), Numero: 1}, "ok 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResolverPendencia(ctx, &a, refs.Pend{US: us(t, "87"), Numero: 2}, "ok 2"); err != nil {
		t.Fatal(err)
	}

	relAntes, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{US: ponteiro(us(t, "87"))})
	if err != nil || len(relAntes.Ciclos) != 1 {
		t.Fatalf("antes retomada = %+v, %v", relAntes.Ciclos, err)
	}
	mcAntes := relAntes.Ciclos[0]
	if mcAntes.BloqueiosEmAberto != 2 || mcAntes.BloqueioS != nil {
		t.Fatalf("resolução de pendência não pode fechar bloqueio: %+v", mcAntes)
	}
	// União das respostas: [10:10,10:25] U [10:20,10:35] = [10:10,10:35] = 25 min = 1500s.
	if mcAntes.RespostaS == nil || *mcAntes.RespostaS != 1500 {
		t.Fatalf("resposta_s = %v, queria 1500", mcAntes.RespostaS)
	}

	// Agora registra retomadas reais e fim da execução + revisão (duas rodadas).
	reg(NovoEventoTelemetria{Tipo: "retomada", Chave: "ret-p1", Referencia: ponteiro(p1.ID), OrigemEm: ts(40)})
	reg(NovoEventoTelemetria{Tipo: "retomada", Chave: "ret-p2", Referencia: ponteiro(p2.ID), OrigemEm: ts(50)})
	// Execução r1 fecha às 11:00 ([10:05, 11:00] = 55 min = 3300s).
	reg(NovoEventoTelemetria{Tipo: "relatorio_disponivel", Chave: "rel-r1", Rodada: ponteiro(1), Papel: ponteiro("implementacao"), OrigemEm: ts(60)})
	// Revisão r1: [11:05, 11:20] = 15 min = 900s.
	reg(NovoEventoTelemetria{Tipo: "revisao_inicio", Chave: "rev-i-r1", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra"), OrigemEm: ts(65)})
	reg(NovoEventoTelemetria{Tipo: "revisao_fim", Chave: "rev-f-r1", Rodada: ponteiro(1), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.3-astra"), OrigemEm: ts(80)})
	// Revisão r2: [11:30, 11:40] = 10 min = 600s. Total revisão = 1500s.
	reg(NovoEventoTelemetria{Tipo: "revisao_inicio", Chave: "rev-i-r2", Rodada: ponteiro(2), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.1-sol"), OrigemEm: ts(90)})
	reg(NovoEventoTelemetria{Tipo: "revisao_fim", Chave: "rev-f-r2", Rodada: ponteiro(2), Papel: ponteiro("revisao"), Modelo: ponteiro("gpt-6.1-sol"), OrigemEm: ts(100)})

	relDepois, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{US: ponteiro(us(t, "87"))})
	if err != nil || len(relDepois.Ciclos) != 1 {
		t.Fatalf("depois retomada = %+v, %v", relDepois.Ciclos, err)
	}
	mc := relDepois.Ciclos[0]
	if mc.BloqueiosEmAberto != 0 {
		t.Fatalf("bloqueios em aberto = %d", mc.BloqueiosEmAberto)
	}
	// Fila = 300s ([0,5]), Exec = 3300s ([5,60]), Bloqueio = 2400s ([10,40] U [20,50] = [10,50]),
	// Pos-resposta até retomada = [25,40] U [35,50] = [25,50] = 1500s,
	// Revisao = [65,80] U [90,100] = 1500s,
	// Caminho crítico = [0,5] U [5,60] U [10,50] U [65,80] U [90,100] = [0,60] (3600s) + [65,80] (900s) + [90,100] (600s) = 5100s!
	check := func(nome string, got *int64, quer int64) {
		t.Helper()
		if got == nil || *got != quer {
			t.Errorf("%s = %v, queria %d", nome, got, quer)
		}
	}
	check("fila_s", mc.FilaS, 300)
	check("execucao_s", mc.ExecucaoS, 3300)
	check("bloqueio_s", mc.BloqueioS, 2400)
	check("resposta_s", mc.RespostaS, 1500)
	check("pos_resposta_ate_retomada_s", mc.PosRespostaAteRetomada, 1500)
	check("revisao_s", mc.RevisaoS, 1500)
	check("caminho_critico_s", mc.CaminhoCriticoS, 5100)
}

func TestValidacoesAdversasRevisaoETelemetria(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	// ParseAchados inválido.
	for _, bad := range []string{"", "bloqueante=-1", "bloqueante=1,bloqueante=2", "critico=1", "bloqueante", "bloqueante=abc"} {
		if _, err := ParseAchados(bad); codigo(err) != "uso" {
			t.Errorf("ParseAchados(%q) = %v, queria uso", bad, err)
		}
	}
	// ParseAchados zero explícito.
	for _, z := range []string{"0", "zero", "nenhum", "bloqueante=0,sério=0,menor=0"} {
		ach, err := ParseAchados(z)
		if err != nil || ach == nil || ach.Total() != 0 {
			t.Errorf("ParseAchados(%q) = %+v, %v", z, ach, err)
		}
	}

	// Revisão aprovada com causa_retorno deve falhar.
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:       1,
		Resultado:    "aprovada",
		CausaRetorno: ponteiro("codigo"),
	}); codigo(err) != "uso" {
		t.Errorf("aprovada com causa = %v", err)
	}
	// Causa desconhecida / SHA inválido / rodada 0.
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{Rodada: 1, Resultado: "devolvida", CausaRetorno: ponteiro("inventada")}); codigo(err) != "uso" {
		t.Errorf("causa inválida = %v", err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{Rodada: 1, Resultado: "devolvida", SHA: ponteiro("nao-hex!")}); codigo(err) != "uso" {
		t.Errorf("sha inválido = %v", err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{Rodada: 0, Resultado: "aprovada"}); codigo(err) != "uso" {
		t.Errorf("rodada 0 = %v", err)
	}
	// Telemetria inválida.
	if _, err := s.RegistrarTelemetria(ctx, &a, us(t, "87"), NovoEventoTelemetria{Tipo: "inexistente", Chave: "k"}); codigo(err) != "uso" {
		t.Errorf("tipo inválido = %v", err)
	}
	if _, err := s.RegistrarTelemetria(ctx, &a, us(t, "87"), NovoEventoTelemetria{Tipo: "bloqueio", Chave: "com espaco"}); codigo(err) != "uso" {
		t.Errorf("chave inválida = %v", err)
	}
	if _, err := s.RegistrarTelemetria(ctx, &a, us(t, "87"), NovoEventoTelemetria{Tipo: "bloqueio", Chave: "k", OrigemEm: ponteiro("amanha")}); codigo(err) != "uso" {
		t.Errorf("origem inválida = %v", err)
	}
}

// Banco migrado na 0021 continua legível por binário anterior (schema 20), preservando dados históricos.
// Usa migrationsAte("0021") para não depender de 21 ser a última migration quando novas entrarem (ex. 2C).
func TestBancoMigrado21LidoPorBinarioAnterior20(t *testing.T) {
	ctx := context.Background()
	u21 := pgteste.Novo(t)

	// Migra exatamente até a 0021, grava onda, US, revisão e telemetria.
	stNovo, err := OpenCom(ctx, u21, Opcoes{Migracoes: migrationsAte(t, "0021")})
	if err != nil {
		t.Fatal(err)
	}
	e, err := stNovo.Versoes(ctx)
	if err != nil || e.Banco != 21 || e.LeitorMinimo != 17 || e.EscritorMinimo != 19 {
		t.Fatalf("versões 21 = %+v, %v", e, err)
	}
	a := coord(t, stNovo, "a", "w1:p1", "orq")
	o := onda(t, stNovo, a, NovaOnda{Titulo: "hist", US: []refs.US{us(t, "87")}})
	if _, err := stNovo.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada:    1,
		Resultado: "aprovada",
		Modelo:    ponteiro("gpt-6.3-astra"),
		Achados:   &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := stNovo.RegistrarTelemetria(ctx, &a, us(t, "87"), NovoEventoTelemetria{
		Tipo:  "elegivel",
		Chave: "hist-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := stNovo.Close(); err != nil {
		t.Fatal(err)
	}

	// Reabre o mesmo banco (com dados gravados na 21) com um binário anterior de schema 20.
	stAntigo, err := OpenCom(ctx, u21, Opcoes{Migracoes: migrationsAte(t, "0020")})
	if err != nil {
		t.Fatalf("binário anterior (schema 20) devia abrir banco 21: %v", err)
	}
	defer stAntigo.Close()
	ondas, err := stAntigo.ListarOndas(ctx, FiltroOndas{})
	if err != nil || len(ondas) != 1 || ondas[0].ID != o.ID {
		t.Fatalf("binário anterior ler ondas = %+v, %v", ondas, err)
	}
	evs, err := stAntigo.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil || len(evs) < 3 {
		t.Fatalf("binário anterior ler diário = %d eventos, %v", len(evs), err)
	}
}

func TestMetricasERevisaoRespeitamRecorteDePapeis(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "ana", "Ana", false)
	bob := pessoa(t, s, "bob", "Bob", false)
	ger := pessoa(t, s, "ger", "Gerente", true)

	ca, err := s.RegistrarCoord(ana, Registro{Nome: "ca", Pane: "w1:p1", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CriarOnda(ana, ca, NovaOnda{Titulo: "onda-ana", Nome: "onda-ana", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{us(t, "87")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ana, &ca, us(t, "87"), NovaRevisao{Rodada: 1, Resultado: "aprovada", Achados: &AchadosRevisao{}}); err != nil {
		t.Fatal(err)
	}
	// Bob não pode operar US de Ana nem ver métricas dela.
	if _, err := s.RegistrarRevisao(bob, nil, us(t, "87"), NovaRevisao{Rodada: 2, Resultado: "aprovada"}); codigo(err) != "nao_encontrado" {
		t.Errorf("bob registrar revisão na US de ana = %v", err)
	}
	relBob, err := s.ConsultarMetricas(bob, nil, FiltroMetricas{})
	if err != nil || len(relBob.Revisoes) != 0 {
		t.Errorf("bob não devia ver métricas de ana: %+v, %v", relBob.Revisoes, err)
	}
	// Gerente vê tudo, mas não pode operar onda de outro dono.
	relGer, err := s.ConsultarMetricas(ger, nil, FiltroMetricas{})
	if err != nil || len(relGer.Revisoes) != 1 {
		t.Errorf("gerente devia ver 1 revisão: %+v, %v", relGer.Revisoes, err)
	}
	if _, err := s.RegistrarRevisao(ger, nil, us(t, "87"), NovaRevisao{Rodada: 2, Resultado: "aprovada"}); codigo(err) != CodigoSomenteComunicacao {
		t.Errorf("gerente operar onda de ana = %v", err)
	}
}

// Regressão Bloqueante 1 (r1): mover US de onda encerrada para nova onda com outro limite
// (seja via CriarOnda ou AdicionarUS) avança o ciclo e preserva as rodadas da onda anterior.
func TestNovaOndaComOutroLimiteAvancaCicloEPreservaHistoricoPorOnda(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")

	// Onda 1 até mr-pronta: R1 devolvida com 1 sério, R2 aprovada, done e encerra.
	o1 := onda(t, s, a, NovaOnda{Titulo: "o1", Nome: "o1", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{us(t, "87"), us(t, "88")}})
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, Resultado: "devolvida", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 2, Resultado: "aprovada", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "88"), NovaRevisao{
		Rodada: 1, Resultado: "aprovada", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "88"), MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(ctx, a.Nome, o1.ID); err != nil {
		t.Fatal(err)
	}

	// Onda 2 até merge: inclui 87 na criação e 88 via AdicionarUS.
	o2 := onda(t, s, a, NovaOnda{Titulo: "o2", Nome: "o2", Ate: "merge", Ordem: "livre", US: []refs.US{us(t, "87")}})
	if _, err := s.AdicionarUS(ctx, &a, o2.ID, NovaAdicao{US: []refs.US{us(t, "88")}}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"87", "88"} {
		res, err := s.RegistrarRevisao(ctx, &a, us(t, ref), NovaRevisao{
			Rodada: 1, Resultado: "aprovada", Modelo: ponteiro("gemini-4-neon"), Achados: &AchadosRevisao{},
		})
		if err != nil || !res.Criada || res.Atualizada || res.Revisao.Ciclo != 2 || res.Revisao.OndaID != o2.ID {
			t.Fatalf("US %s nova R1 = %+v, %v", ref, res, err)
		}
	}

	// Consultar métricas por onda: onda 1 conserva 3 revisões (2 da 87 + 1 da 88) com gpt-6.3-astra;
	// onda 2 tem 2 revisões (1 da 87 + 1 da 88) com gemini-4-neon.
	m1, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{OndaID: o1.ID})
	if err != nil || len(m1.Revisoes) != 3 {
		t.Fatalf("métricas onda 1 = %+v, %v", m1.Revisoes, err)
	}
	for _, r := range m1.Revisoes {
		if r.Modelo == nil || *r.Modelo != "gpt-6.3-astra" || r.OndaID != o1.ID {
			t.Errorf("onda 1 corrompida: %+v", r)
		}
	}
	m2, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{OndaID: o2.ID})
	if err != nil || len(m2.Revisoes) != 2 {
		t.Fatalf("métricas onda 2 = %+v, %v", m2.Revisoes, err)
	}
	for _, r := range m2.Revisoes {
		if r.Modelo == nil || *r.Modelo != "gemini-4-neon" || r.OndaID != o2.ID || r.Ciclo != 2 {
			t.Errorf("onda 2 incorreta: %+v", r)
		}
	}
}

// Regressão Bloqueante 2 (r1): após transferir US de onda encerrada de Ana para Bia, as métricas
// preservam a revisão para Bia e isolam telemetria pela onda de origem (#171).
func TestMetricasSeguemNovoDonoAposTransferenciaDeOndaEncerrada(t *testing.T) {
	s := novoStore(t)
	ana := pessoa(t, s, "ana", "Ana", false)
	bia := pessoa(t, s, "bia", "Bia", false)
	ger := pessoa(t, s, "ger", "Gerente", true)

	coAna, err := s.RegistrarCoord(ana, Registro{Nome: "co-ana", Pane: "w1:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	coBia, err := s.RegistrarCoord(bia, Registro{Nome: "co-bia", Pane: "w2:p1", Projeto: "alfa"})
	if err != nil {
		t.Fatal(err)
	}
	oAna, err := s.CriarOnda(ana, coAna, NovaOnda{Titulo: "ana", Nome: "ana", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "alfa", Ref: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ana, &coAna, refs.US{Projeto: "alfa", Ref: 1}, NovaRevisao{
		Rodada: 1, Resultado: "aprovada", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarTelemetria(ana, &coAna, refs.US{Projeto: "alfa", Ref: 1}, NovoEventoTelemetria{
		Tipo: "elegivel", Chave: "c1-eleg",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EncerrarOnda(ana, coAna.Nome, oAna.ID); err != nil {
		t.Fatal(err)
	}

	// Bia cria onda e assume alfa/1 (mesmo limite, sem abrir nova rodada).
	oBia, err := s.CriarOnda(bia, coBia, NovaOnda{Titulo: "bia", Nome: "bia", Ate: "mr-pronta", Ordem: "livre", US: []refs.US{{Projeto: "alfa", Ref: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	oVerBia, err := s.VerOnda(bia, oBia.ID)
	if err != nil || len(oVerBia.US) != 1 || len(oVerBia.US[0].Revisoes) != 1 || len(oVerBia.US[0].Telemetria) != 1 {
		t.Fatalf("US na onda de Bia = %+v, %v", oVerBia.US, err)
	}

	// A revisão segue a US. Só Ana e gerente veem o marco da onda de Ana.
	mBia, err := s.ConsultarMetricas(bia, nil, FiltroMetricas{Projeto: "alfa"})
	if err != nil || len(mBia.Revisoes) != 1 || len(mBia.Ciclos) != 1 || mBia.Ciclos[0].Eventos != 0 {
		t.Fatalf("métricas Bia = rev:%d ciclos:%d, %v", len(mBia.Revisoes), len(mBia.Ciclos), err)
	}
	mAna, err := s.ConsultarMetricas(ana, nil, FiltroMetricas{Projeto: "alfa"})
	if err != nil || len(mAna.Revisoes) != 0 || len(mAna.Ciclos) != 1 || mAna.Ciclos[0].Eventos != 1 {
		t.Fatalf("métricas Ana = rev:%d ciclos:%d, %v", len(mAna.Revisoes), len(mAna.Ciclos), err)
	}
	mGer, err := s.ConsultarMetricas(ger, nil, FiltroMetricas{OndaID: oAna.ID})
	if err != nil || len(mGer.Revisoes) != 1 || len(mGer.Ciclos) != 1 {
		t.Fatalf("métricas Gerente (onda origem) = rev:%d ciclos:%d, %v", len(mGer.Revisoes), len(mGer.Ciclos), err)
	}
}

// Regressão Sério 1 (r1): reenviar R1 omitindo modelo/esforço depois de R2 trocar o modelo da US
// preserva a autoria original da R1 e não grava evento de correção no diário.
func TestReenvioR1SemModeloAposTrocaNaR2PreservaAutoriaOriginal(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")
	o := onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	// R1 com gpt-6.3-astra medium; registra devolvida omitindo modelo/esforço (herda na criação).
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "rev", Rodada: ponteiro(1), Modelo: ponteiro("gpt-6.3-astra"), Esforco: ponteiro("medium")}); err != nil {
		t.Fatal(err)
	}
	r1, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, SHA: ponteiro("abcdef1"), Resultado: "devolvida", Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo"),
	})
	if err != nil || !r1.Criada || r1.Revisao.Modelo == nil || *r1.Revisao.Modelo != "gpt-6.3-astra" || r1.Revisao.Esforco == nil || *r1.Revisao.Esforco != "medium" {
		t.Fatalf("r1 = %+v, %v", r1, err)
	}

	// Passa para R2 com claude-fable-5-2 high e aprova.
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "rev", Rodada: ponteiro(2), Modelo: ponteiro("claude-fable-5-2"), Esforco: ponteiro("high")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 2, SHA: ponteiro("1234567"), Resultado: "aprovada", Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}

	// Reenvia exatamente a primeira chamada (sem modelo/esforço): deve ser no-op e manter GPT!
	r1Dup, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, SHA: ponteiro("abcdef1"), Resultado: "devolvida", Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo"),
	})
	if err != nil || r1Dup.Criada || r1Dup.Atualizada {
		t.Fatalf("reenvio r1 não foi idempotente: %+v, %v", r1Dup, err)
	}
	if r1Dup.Revisao.Modelo == nil || *r1Dup.Revisao.Modelo != "gpt-6.3-astra" || r1Dup.Revisao.Esforco == nil || *r1Dup.Revisao.Esforco != "medium" {
		t.Fatalf("autoria da r1 mudou para %+v", r1Dup.Revisao)
	}
	evs, err := s.Diario(ctx, nil, FiltroDiario{OndaID: o.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Tipo == "us.revisao" && strings.Contains(string(e.Detalhe), `"atualizada":true`) {
			t.Fatalf("diário não devia ter evento de correção: %s", e.Detalhe)
		}
	}
}

// Regressão Sério 2 (r1): filtrar por modelo que aprovou na R2 não pode encurtar
// rodadas_ate_aprovacao de 2 para 1.
func TestFiltroPorSegundoModeloMantemRodadasAteAprovacaoDoCiclo(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, Resultado: "devolvida", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{Serio: 1}, CausaRetorno: ponteiro("codigo"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 2, Resultado: "aprovada", Modelo: ponteiro("claude-fable-5-2"), Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}

	semFiltro, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{US: ponteiro(us(t, "87"))})
	if err != nil || len(semFiltro.USRodadas) != 1 || semFiltro.USRodadas[0].RodadasAteAprovacao == nil || *semFiltro.USRodadas[0].RodadasAteAprovacao != 2 {
		t.Fatalf("sem filtro = %+v, %v", semFiltro.USRodadas, err)
	}
	comClaude, err := s.ConsultarMetricas(ctx, nil, FiltroMetricas{Modelo: "claude-fable-5-2"})
	if err != nil || len(comClaude.USRodadas) != 1 {
		t.Fatalf("com filtro claude = %+v, %v", comClaude.USRodadas, err)
	}
	ur := comClaude.USRodadas[0]
	if ur.Rodadas != 1 || !ur.Aprovada || ur.RodadasAteAprovacao == nil || *ur.RodadasAteAprovacao != 2 {
		t.Fatalf("filtro pelo 2º modelo distorceu aprovação: %+v", ur)
	}
}

// Regressão Menor (r1): um escritor antigo (schema 19/20) que faz UPDATE us SET status = 'exec'
// saindo de done sem conhecer a coluna ciclo ainda avança o ciclo via trigger us_ciclo_reabrir.
func TestEscritorAntigoQueReabreSemTocarCicloAvancaCicloViaTrigger(t *testing.T) {
	s := novoStore(t)
	ctx := context.Background()
	a := coord(t, s, "a", "w1:p1", "orq")
	onda(t, s, a, NovaOnda{Titulo: "o", US: []refs.US{us(t, "87")}})

	if _, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, Resultado: "aprovada", Modelo: ponteiro("gpt-6.3-astra"), Achados: &AchadosRevisao{},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AtualizarStatus(ctx, &a, us(t, "87"), MudancaStatus{Status: "done"}); err != nil {
		t.Fatal(err)
	}

	// Simula o UPDATE de um binário de schema 20 (sem mencionar ciclo).
	cru(t, s, `UPDATE us SET status = 'exec' WHERE projeto = 'orq' AND ref = 87`)

	// Nova R1 gravada na 21 deve entrar no ciclo 2, sem sobrescrever a R1 aprovada do ciclo 1.
	r2, err := s.RegistrarRevisao(ctx, &a, us(t, "87"), NovaRevisao{
		Rodada: 1, Resultado: "devolvida", Modelo: ponteiro("claude-fable-5-2"), Achados: &AchadosRevisao{Bloqueante: 1}, CausaRetorno: ponteiro("codigo"),
	})
	if err != nil || !r2.Criada || r2.Atualizada || r2.Revisao.Ciclo != 2 {
		t.Fatalf("nova R1 após escritor antigo = %+v, %v", r2, err)
	}
	snap, err := s.Snapshot(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	u87 := snap.Coordenadores[0].Ondas[0].US[0]
	if u87.Ciclo != 2 || len(u87.Revisoes) != 2 || u87.Revisoes[0].Resultado != "aprovada" || u87.Revisoes[1].Resultado != "devolvida" {
		t.Fatalf("histórico após escritor antigo = ciclo:%d revisoes:%+v", u87.Ciclo, u87.Revisoes)
	}
}
