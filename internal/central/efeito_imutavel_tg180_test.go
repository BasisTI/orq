package central_test

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// Testa a imutabilidade estrita de efeitos de identidade (`:identidade_hc`) e permissão de
// lançamento (`:lancamento_hc`), inclusive contra Liberar, preservando repetição idêntica
// e mantendo inalterada a semântica preexistente dos locks transitórios (US #180 R5).
func TestTG180_R5_EfeitoImutavelIdentidadeELancamentoPreservaLocksTransitorios(t *testing.T) {
	ctx := context.Background()
	st, err := central.Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ana, err := st.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = central.ComVersaoAPI(
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-tg180-imut", Hostname: "m-tg180-imut"}),
		central.VersaoAPIDesktop,
	)

	coord, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-imut", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-imut",
	})
	if err != nil {
		t.Fatal(err)
	}
	u := refs.US{Projeto: "orq", Ref: 180}
	onda, err := st.CriarOnda(ctx, coord, central.NovaOnda{Nome: "onda-imut", Titulo: "Onda Imut", US: []refs.US{u}})
	if err != nil {
		t.Fatal(err)
	}
	titular := "titular-imut-1"

	for _, sufixo := range []string{"identidade_hc", "lancamento_hc", "projecao_us", "finalizacao"} {
		chave := "despacho:1:" + sufixo
		resOrig := `{"tentativa_id":"desp-1-r1-t1-abc","instancia_receptor_id":"rcp-1","core_id":"core-imut"}`
		resAlt := `{"tentativa_id":"desp-1-r1-t1-xyz","instancia_receptor_id":"rcp-2","core_id":"core-imut"}`

		// 1. Reivindica e conclui pela 1a vez.
		lk1, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID,
		})
		if err != nil || lk1.JaConcluido {
			t.Fatalf("%s 1a reivindicação: lk=%+v err=%v", sufixo, lk1, err)
		}
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resOrig,
		}); err != nil {
			t.Fatalf("%s 1a conclusão: %v", sufixo, err)
		}

		// 2. Repetição idêntica preserva o primeiro resultado sem erro.
		lkRep, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resOrig,
		})
		if err != nil || !lkRep.JaConcluido || lkRep.ResultadoJSON == nil || *lkRep.ResultadoJSON != resOrig {
			t.Fatalf("%s repetição idêntica deveria preservar resultado original: lk=%+v err=%v", sufixo, lkRep, err)
		}

		// 3. Sobrescrita com resultado diferente é recusada.
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Estado: central.EfeitoConcluido, ResultadoJSON: resAlt,
		}); output.AsError(err).Code != "efeito_ja_concluido" {
			t.Fatalf("%s sobrescrita deveria falhar com efeito_ja_concluido, veio: %v", sufixo, err)
		}

		// 4. Remoção via Liberar=true é RECUSADA (efeito_imutavel) e preserva o resultado original!
		if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID, Liberar: true,
		}); output.AsError(err).Code != "efeito_imutavel" {
			t.Fatalf("%s Liberar=true deveria falhar com efeito_imutavel, veio: %v", sufixo, err)
		}

		// 5. Nova reivindicação ainda devolve JaConcluido=true com o MESMO resultado original.
		lkFim, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
			Chave: chave, Titular: titular, OndaID: onda.ID,
		})
		if err != nil || !lkFim.JaConcluido || lkFim.ResultadoJSON == nil || *lkFim.ResultadoJSON != resOrig {
			t.Fatalf("%s deveria continuar concluído com o primeiro resultado: lk=%+v err=%v", sufixo, lkFim, err)
		}
	}

	// 6. Lock transitório comum (`:execucao`) preserva semântica preexistente, inclusive Liberar=true.
	chaveTrans := "despacho:1:execucao"
	if _, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID,
	}); err != nil {
		t.Fatalf("reivindicar lock transitório: %v", err)
	}
	if _, err := st.ConcluirEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID, Liberar: true,
	}); err != nil {
		t.Fatalf("Liberar=true em lock transitório deveria funcionar: %v", err)
	}
	// Após liberar, pode ser reivindicado novamente como não concluído.
	lkRe, err := st.ReivindicarEfeitoDespacho(ctx, &coord, central.PedidoEfeitoDespacho{
		Chave: chaveTrans, Titular: titular, OndaID: onda.ID,
	})
	if err != nil || lkRe.JaConcluido {
		t.Fatalf("reivindicar lock transitório após Liberar: lk=%+v err=%v", lkRe, err)
	}
}
