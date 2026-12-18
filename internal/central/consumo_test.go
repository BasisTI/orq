package central_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

func hash64(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func ptrStr(s string) *string { return &s }
func ptrInt(n int) *int       { return &n }
func ptrI64(n int64) *int64   { return &n }

// Matriz #3: Mesclagem parcial (chamada incompleta completada depois), rejeição de conflito,
// replay puro sem novo evento no diário e reimportação concorrente de recortes sobrepostos.
func TestMatriz3ConsumoIdempotenciaMesclagemConflitoEConcorrencia(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctxAna := central.ComUsuario(ctx, ana)
	coord, err := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-146", Projeto: "orq"})
	if err != nil {
		t.Fatal(err)
	}
	onda, err := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda 457",
		Nome:   "onda-457",
		US:     []refs.US{{Projeto: "orq", Ref: 146}},
	})
	if err != nil {
		t.Fatal(err)
	}

	sess := hash64("sess-retomada-1")
	evParcial := central.EventoConsumoFerramenta{
		Projeto:          ptrStr("orq"),
		Ref:              ptrInt(146),
		Ciclo:            ptrInt(1),
		SessaoHash:       sess,
		ChaveEvento:      hash64("call-parcial-1"),
		Harness:          "canonico",
		Origem:           "coordenador",
		Fase:             "nao_classificada",
		Papel:            "coordenador",
		Ferramenta:       "shell",
		Subferramenta:    ptrStr("orq"),
		InicioEm:         ptrStr("2026-12-18T10:00:00Z"),
		Resultado:        "desconhecido",
		ComandosEscritos: 1,
	}

	// 1. Importa chamada parcial (sem fim_em, sem chars, fase nao_classificada).
	r1, err := st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{evParcial},
	})
	if err != nil {
		t.Fatalf("RegistrarConsumo parcial: %v", err)
	}
	if r1.Inseridos != 1 || !r1.DiarioRegistrado {
		t.Fatalf("esperava 1 inserido e diario=true, veio %+v", r1)
	}

	// 2. Replay puro idêntico: duplicados=1, SEM novo evento no diário!
	rReplay, err := st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{evParcial},
	})
	if err != nil {
		t.Fatalf("RegistrarConsumo replay: %v", err)
	}
	if rReplay.Duplicados != 1 || rReplay.Inseridos != 0 || rReplay.Completados != 0 || rReplay.DiarioRegistrado {
		t.Fatalf("replay puro não deveria gravar no diário nem reinserir: %+v", rReplay)
	}

	// 3. Completa apenas os campos ausentes após término da chamada (fim_em, chars, resultado, fase).
	evCompleto := evParcial
	evCompleto.Fase = "despacho"
	evCompleto.FimEm = ptrStr("2026-12-18T10:00:01.500Z")
	evCompleto.Resultado = "ok"
	evCompleto.CharsResposta = ptrI64(250)
	rComp, err := st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{evCompleto},
	})
	if err != nil {
		t.Fatalf("RegistrarConsumo completado: %v", err)
	}
	if rComp.Completados != 1 || rComp.Inseridos != 0 || !rComp.DiarioRegistrado {
		t.Fatalf("esperava completados=1 e diario=true, veio %+v", rComp)
	}

	// 4. Conflito em campo já preenchido (chars diferente) deve ser recusado com conflito_consumo.
	evConflito := evCompleto
	evConflito.CharsResposta = ptrI64(999)
	_, err = st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{evConflito},
	})
	if err == nil || output.AsError(err).Code != central.CodigoConflitoConsumo {
		t.Fatalf("esperava erro %s para conflito de campo preenchido, veio %v", central.CodigoConflitoConsumo, err)
	}

	// 5. Reimportação concorrente de recortes sobrepostos (evCompleto já gravado + nova tentativa real).
	evNovo := evCompleto
	evNovo.ChaveEvento = hash64("call-nova-tentativa-2")
	evNovo.InicioEm = ptrStr("2026-12-18T10:00:02Z")
	evNovo.FimEm = ptrStr("2026-12-18T10:00:03Z")
	evNovo.CharsResposta = ptrI64(100)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
				Harness: "canonico",
				Eventos: []central.EventoConsumoFerramenta{evCompleto, evNovo},
			})
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("goroutine %d falhou: %v", i, e)
		}
	}

	rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: onda.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo: %v", err)
	}
	if rel.Resumo.InvocacoesCoordenador != 2 {
		t.Fatalf("esperava exatamente 2 invocações após reimportação concorrente, veio %d", rel.Resumo.InvocacoesCoordenador)
	}
	if rel.Resumo.CharsRespostaTotal == nil || *rel.Resumo.CharsRespostaTotal != 350 {
		t.Fatalf("esperava 350 chars totais, veio %v", rel.Resumo.CharsRespostaTotal)
	}
}

// Matriz #4: Duas esperas de 600 ms disjuntas (união em precisão nativa = 1200 ms = 1s),
// sleep como espera, sobreposição total (zero vs nulo) e pareamento antes do corte de janela.
func TestMatriz4TempoPrecisaoNativaSobreposicaoESleep(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, _ := st.GarantirUsuario(ctx, "ana", "Ana")
	ctxAna := central.ComUsuario(ctx, ana)
	coord, _ := st.RegistrarCoord(ctxAna, central.Registro{Nome: "coord-tempo", Projeto: "orq"})
	onda, _ := st.CriarOnda(ctxAna, coord, central.NovaOnda{
		Titulo: "Onda Tempo",
		Nome:   "onda-tempo",
		US:     []refs.US{{Projeto: "orq", Ref: 146}, {Projeto: "orq", Ref: 147}},
	})

	sess := hash64("sess-tempo")
	// 1. Duas esperas disjuntas de 600ms (sleep) + 1 ferramenta ativa de 400ms fora delas.
	_, err = st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(146), Ciclo: ptrInt(1),
				SessaoHash: sess, ChaveEvento: hash64("sl1"), Harness: "canonico", Origem: "coordenador",
				Fase: "espera", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("sleep"),
				InicioEm: ptrStr("2026-12-18T12:00:00.000Z"), FimEm: ptrStr("2026-12-18T12:00:00.600Z"),
				Resultado: "ok", ComandosEscritos: 1, CharsResposta: ptrI64(10),
			},
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(146), Ciclo: ptrInt(1),
				SessaoHash: sess, ChaveEvento: hash64("sl2"), Harness: "canonico", Origem: "coordenador",
				Fase: "espera", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("sleep"),
				InicioEm: ptrStr("2026-12-18T12:00:02.000Z"), FimEm: ptrStr("2026-12-18T12:00:02.600Z"),
				Resultado: "ok", ComandosEscritos: 1, CharsResposta: ptrI64(10),
			},
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(146), Ciclo: ptrInt(1),
				SessaoHash: sess, ChaveEvento: hash64("act1"), Harness: "canonico", Origem: "coordenador",
				Fase: "espera", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("orq"),
				InicioEm: ptrStr("2026-12-18T12:00:01.000Z"), FimEm: ptrStr("2026-12-18T12:00:01.400Z"),
				Resultado: "ok", ComandosEscritos: 1, CharsResposta: ptrI64(20),
			},
		},
	})
	if err != nil {
		t.Fatalf("RegistrarConsumo tempo: %v", err)
	}

	rel, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: onda.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo: %v", err)
	}
	if rel.Resumo.TempoEsperaBrutoMS == nil || *rel.Resumo.TempoEsperaBrutoMS != 1200 {
		t.Fatalf("duas esperas de 600ms devem somar 1200ms (1s), veio %v", rel.Resumo.TempoEsperaBrutoMS)
	}
	if rel.Resumo.TempoEsperaLiquidoS == nil || *rel.Resumo.TempoEsperaLiquidoS != 1 {
		t.Fatalf("esperava tempo_espera_liquido_s=1, veio %v", rel.Resumo.TempoEsperaLiquidoS)
	}
	if rel.Resumo.TempoOcupadoMS == nil || *rel.Resumo.TempoOcupadoMS != 400 {
		t.Fatalf("esperava tempo_ocupado_ms=400 (sleep não entra em ocupado), veio %v", rel.Resumo.TempoOcupadoMS)
	}

	// 2. Sobreposição total: US 147 tem bloqueio 12:10:00 -> 12:10:10, mas o coordenador esteve ativo
	// durante todo esse intervalo na US 146 => espera líquida da US 147 deve ser 0 (não nil!).
	u147 := refs.US{Projeto: "orq", Ref: 147}
	_, err = st.RegistrarTelemetria(ctxAna, &coord, u147, central.NovoEventoTelemetria{
		Tipo: "bloqueio", Chave: "blq-1", OrigemEm: ptrStr("2026-12-18T12:10:00Z"), Referencia: ptrStr("P1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.RegistrarTelemetria(ctxAna, &coord, u147, central.NovoEventoTelemetria{
		Tipo: "retomada", Chave: "ret-1", OrigemEm: ptrStr("2026-12-18T12:10:10Z"), Referencia: ptrStr("P1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Par em aberto (sem retomada) deve aparecer em lacunas.pares_espera_em_aberto!
	_, err = st.RegistrarTelemetria(ctxAna, &coord, u147, central.NovoEventoTelemetria{
		Tipo: "bloqueio", Chave: "blq-aberto", OrigemEm: ptrStr("2026-12-18T12:20:00Z"), Referencia: ptrStr("P2"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.RegistrarConsumo(ctxAna, &coord, onda.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(146), Ciclo: ptrInt(1),
				SessaoHash: sess, ChaveEvento: hash64("act-cobre-tudo"), Harness: "canonico", Origem: "coordenador",
				Fase: "execucao", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("orq"),
				InicioEm: ptrStr("2026-12-18T12:10:00Z"), FimEm: ptrStr("2026-12-18T12:10:10Z"),
				Resultado: "ok", ComandosEscritos: 1, CharsResposta: ptrI64(30),
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	rel147, err := st.ConsultarConsumo(ctxAna, &coord, central.FiltroConsumo{OndaID: onda.ID, US: &u147})
	if err != nil {
		t.Fatal(err)
	}
	if rel147.Resumo.TempoEsperaLiquidoMS == nil || *rel147.Resumo.TempoEsperaLiquidoMS != 0 {
		t.Fatalf("espera totalmente coberta por atividade simultânea deve valer 0 (não nil), veio %v", rel147.Resumo.TempoEsperaLiquidoMS)
	}
	if rel147.Resumo.Lacunas.ParesEsperaEmAberto != 1 {
		t.Fatalf("esperava 1 par de espera em aberto, veio %d", rel147.Resumo.Lacunas.ParesEsperaEmAberto)
	}
}

// Matriz #6 e #7: Vínculo histórico exato, visibilidade por usuário (Desenvolvedor vs Gerente),
// US transferida entre donos, pré-agregação sem multiplicação por JOIN e privacidade na Store.
func TestMatriz6E7VisibilidadeVinculoHistoricoEPrivacidadeStore(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ana, _ := st.GarantirUsuario(ctx, "ana", "Ana")
	bob, _ := st.GarantirUsuario(ctx, "bob", "Bob")
	ger, _ := st.GarantirUsuario(ctx, "ger", "Gerente")
	ger.Gerente = true

	ctxAna := central.ComUsuario(ctx, ana)
	ctxBob := central.ComUsuario(ctx, bob)
	ctxGer := central.ComUsuario(ctx, ger)

	cAna, _ := st.RegistrarCoord(ctxAna, central.Registro{Nome: "c-ana", Projeto: "orq"})
	cBob, _ := st.RegistrarCoord(ctxBob, central.Registro{Nome: "c-bob", Projeto: "orq"})

	oAna, _ := st.CriarOnda(ctxAna, cAna, central.NovaOnda{Titulo: "Ana 1", Nome: "ana-1", US: []refs.US{{Projeto: "orq", Ref: 146}}})
	oAna2, _ := st.CriarOnda(ctxAna, cAna, central.NovaOnda{Titulo: "Ana 2", Nome: "ana-2", US: []refs.US{{Projeto: "orq", Ref: 147}}})
	oBob, _ := st.CriarOnda(ctxBob, cBob, central.NovaOnda{Titulo: "Bob 1", Nome: "bob-1", US: []refs.US{{Projeto: "orq", Ref: 200}}})

	// 1. Vínculo histórico: tentar atribuir US 147 (que está em oAna2) à oAna sem prova histórica deve falhar!
	_, err = st.RegistrarConsumo(ctxAna, &cAna, oAna.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(147), Ciclo: ptrInt(1),
				SessaoHash: hash64("s"), ChaveEvento: hash64("k-invalido"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Resultado: "ok", ComandosEscritos: 1,
			},
		},
	})
	if err == nil || output.AsError(err).Code != central.CodigoVinculoUSNaoComprovado {
		t.Fatalf("esperava %s ao atribuir US de outra onda sem prova histórica, veio %v", central.CodigoVinculoUSNaoComprovado, err)
	}

	// 2. Grava consumo válido na onda da Ana + múltiplos achados na mesma US para provar ausência de multiplicação por JOIN.
	_, err = st.RegistrarConsumo(ctxAna, &cAna, oAna.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				Projeto: ptrStr("orq"), Ref: ptrInt(146), Ciclo: ptrInt(1),
				SessaoHash: hash64("s-ana"), ChaveEvento: hash64("k-ana-1"), Harness: "canonico", Origem: "coordenador",
				Fase: "revisao", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("orq"),
				Resultado: "ok", ComandosEscritos: 1, CharsResposta: ptrI64(123),
			},
		},
	})
	if err != nil {
		t.Fatalf("RegistrarConsumo Ana: %v", err)
	}
	u146 := refs.US{Projeto: "orq", Ref: 146}
	for i := 1; i <= 3; i++ {
		_, err = st.RegistrarAchadoRevisao(ctxAna, &cAna, u146, central.NovoAchadoRevisao{
			Rodada:      1,
			PRURL:       "https://github.com/BasisTI/orq/pull/999",
			ClasseCausa: "privacidade",
			Severidade:  "serio",
			Variante:    fmt.Sprintf("v%d", i),
		})
		if err != nil {
			t.Fatalf("RegistrarAchadoRevisao %d: %v", i, err)
		}
	}

	// 3. Bob não vê consumo da Ana (nem globalmente nem filtrando pela onda dela).
	relBob, err := st.ConsultarConsumo(ctxBob, &cBob, central.FiltroConsumo{})
	if err != nil {
		t.Fatalf("ConsultarConsumo Bob: %v", err)
	}
	if relBob.Resumo.InvocacoesCoordenador != 0 {
		t.Fatalf("Bob não deveria ver invocações da Ana, veio %d", relBob.Resumo.InvocacoesCoordenador)
	}
	if _, err := st.ConsultarConsumo(ctxBob, &cBob, central.FiltroConsumo{OndaID: oAna.ID}); err == nil || output.AsError(err).Code != central.CodigoOndaNaoEncontrada {
		t.Fatalf("Bob filtrando onda da Ana deveria receber onda_nao_encontrada, veio %v", err)
	}

	// 4. Gerente vê consumo da Ana (sem multiplicação pelos 3 achados!), mas NÃO pode gravar na onda da Ana.
	relGer, err := st.ConsultarConsumo(ctxGer, nil, central.FiltroConsumo{OndaID: oAna.ID})
	if err != nil {
		t.Fatalf("ConsultarConsumo Gerente: %v", err)
	}
	if relGer.Resumo.InvocacoesCoordenador != 1 || *relGer.Resumo.CharsRespostaTotal != 123 {
		t.Fatalf("Gerente deveria ver exatamente 1 invocação e 123 chars (sem multiplicação por JOIN), veio inv=%d chars=%v",
			relGer.Resumo.InvocacoesCoordenador, relGer.Resumo.CharsRespostaTotal)
	}
	_, err = st.RegistrarConsumo(ctxGer, nil, oAna.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				SessaoHash: hash64("s-ger"), ChaveEvento: hash64("k-ger"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Resultado: "ok", ComandosEscritos: 1,
			},
		},
	})
	if err == nil || output.AsError(err).Code != central.CodigoSomenteComunicacao {
		t.Fatalf("Gerente gravando em onda alheia deveria receber somente_comunicacao, veio %v", err)
	}

	// 5. Privacidade na Store: rejeita campos com caminho/segredo/texto livre.
	_, err = st.RegistrarConsumo(ctxBob, &cBob, oBob.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				SessaoHash: "/home/pessoa-privada/sessao", ChaveEvento: hash64("k"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Resultado: "ok", ComandosEscritos: 1,
			},
		},
	})
	if err == nil || strings.Contains(err.Error(), "pessoa-privada") {
		t.Fatalf("esperava rejeição sem ecoar caminho privado, veio %v", err)
	}
	_, err = st.RegistrarConsumo(ctxBob, &cBob, oBob.ID, central.LoteConsumo{
		Harness: "canonico",
		Eventos: []central.EventoConsumoFerramenta{
			{
				SessaoHash: hash64("s-bob"), ChaveEvento: hash64("k-sub"), Harness: "canonico", Origem: "coordenador",
				Fase: "despacho", Papel: "coordenador", Ferramenta: "shell", Subferramenta: ptrStr("curl -H Bearer segredo"),
				Resultado: "ok", ComandosEscritos: 1,
			},
		},
	})
	if err == nil || strings.Contains(err.Error(), "segredo") {
		t.Fatalf("esperava rejeição de subferramenta fora da allowlist sem ecoar segredo, veio %v", err)
	}
	_ = oAna2
}
