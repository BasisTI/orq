package central

import (
	"context"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
)

// TestVinculoImutavelOndaA1R2_1 comprova A1 + R2 #1:
// A cria onda (fixando vinculo_instancia_id v1), B assume o mesmo endereço t7 via keep
// e renova o cadastro em coordenador_maquina (criando v2) ANTES da primeira reserva.
// A onda e todas as reservas (pendência e CI) conservam v1 (A), recusando v2 (B).
func TestVinculoImutavelOndaA1R2_1(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ana, err := s.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx = ComUsuario(ctx, ana)
	ctx = ComMaquina(ctx, MaquinaLocal{Chave: "maq-a1", Hostname: "host-a1"})
	ctx = ComVersaoAPI(ctx, VersaoAPIDesktop)

	// 1. Coordenador A registra instância A em core-1/t7.
	cA, err := s.RegistrarCoord(ctx, Registro{
		Nome:                "coord-desk",
		Pane:                "t7",
		Projeto:             "orq",
		Runtime:             RuntimeHerdrCore,
		CanalRuntime:        "sess-1",
		CoreID:              "core-1",
		InstanciaReceptorID: "rcp-instancia-A",
	})
	if err != nil {
		t.Fatalf("RegistrarCoord A: %v", err)
	}
	if cA.VinculoInstanciaID == nil || *cA.VinculoInstanciaID <= 0 {
		t.Fatalf("esperava vinculo_instancia_id no registro A: %+v", cA)
	}
	vA := *cA.VinculoInstanciaID

	// 2. A cria a onda -> onda trava vinculo_instancia_id = vA.
	onda, err := s.CriarOnda(ctx, cA, NovaOnda{
		Titulo: "Onda A1",
		Nome:   "onda-a1",
		US:     []refs.US{{Projeto: "orq", Ref: 159}},
	})
	if err != nil {
		t.Fatalf("CriarOnda: %v", err)
	}
	if onda.VinculoInstanciaID == nil || *onda.VinculoInstanciaID != vA {
		t.Fatalf("onda não travou vA=%d: %+v", vA, onda.VinculoInstanciaID)
	}

	// 3. ANTES da primeira reserva de aviso, ocupante B assume t7 via keep e renova o cadastro.
	cB, err := s.RegistrarCoord(ctx, Registro{
		Nome:                "coord-desk",
		Pane:                "t7",
		Runtime:             RuntimeHerdrCore,
		CanalRuntime:        "sess-1",
		CoreID:              "core-1",
		InstanciaReceptorID: "rcp-instancia-B",
	})
	if err != nil {
		t.Fatalf("RegistrarCoord B: %v", err)
	}
	if cB.VinculoInstanciaID == nil || *cB.VinculoInstanciaID == vA {
		t.Fatalf("renovação por B deveria criar nova versão imutável de vínculo (vA=%d, vB=%v)", vA, cB.VinculoInstanciaID)
	}
	vB := *cB.VinculoInstanciaID

	// 4. Abre pendência e responde -> AvisosPendentes deve conservar vA (rcp-instancia-A), nunca vB!
	p, err := s.AbrirPendencia(ctx, &cA, refs.US{Projeto: "orq", Ref: 159}, "duvida", "prosseguir?", "t7")
	if err != nil {
		t.Fatalf("AbrirPendencia: %v", err)
	}
	if _, err := s.ResponderPendencia(ctx, &cA, refs.Pend{US: refs.US{Projeto: "orq", Ref: 159}, Numero: p.Numero}, Resposta{Texto: "sim"}); err != nil {
		t.Fatalf("ResponderPendencia: %v", err)
	}
	avs, err := s.AvisosPendentes(ctx)
	if err != nil || len(avs) != 1 {
		t.Fatalf("AvisosPendentes = %+v, err=%v", avs, err)
	}
	if avs[0].Vinculo == nil || avs[0].Vinculo.ID != vA || avs[0].Vinculo.InstanciaReceptorID != "rcp-instancia-A" {
		t.Fatalf("aviso deveria apontar para vA (rcp-instancia-A), veio %+v", avs[0].Vinculo)
	}

	// 5. Tentativa de reservar aviso com vB (instância B) é recusada com vinculo_instancia_divergente.
	chave := ChaveAvisoEntrega{
		Chave:              ChaveDuravelAviso(avs[0]),
		OndaID:             onda.ID,
		Projeto:            "orq",
		Ref:                159,
		Coordenador:        "coord-desk",
		VinculoInstanciaID: &vB,
		TipoEfeito:         TipoEfeitoRespostaPendencia,
		Referencia:         avs[0].Pendencia.Chave,
		Versao:             avs[0].Pendencia.RespostaVersao,
	}
	if _, err := s.ReservarAvisos(ctx, "emissor-1", []ChaveAvisoEntrega{chave}); err == nil || output.AsError(err).Code != "vinculo_instancia_divergente" {
		t.Fatalf("esperava vinculo_instancia_divergente ao tentar reservar com vB, veio %v", err)
	}
	// Reserva com vA (instância A) funciona.
	chave.VinculoInstanciaID = &vA
	res, err := s.ReservarAvisos(ctx, "emissor-1", []ChaveAvisoEntrega{chave})
	if err != nil || len(res) != 1 {
		t.Fatalf("ReservarAvisos com vA falhou: %+v err=%v", res, err)
	}
}

// TestDominioSessaoDoisCoresT7ECacheParticionadoA4 comprova A4:
// - Dois cores distintos com o mesmo endereço t7 na mesma máquina não colidem nem se desvinculam;
// - Atualização parcial de coordenador herdr-core não faz fallback para 'herdr';
// - Cliente < v19 é recusado ao alterar coordenador ou cache Desktop;
// - Endereço remoto alheio (machine/t7) no cache é rejeitado e labels sensíveis são filtrados;
// - Máquina nula do legado permanece funcional.
func TestDominioSessaoDoisCoresT7ECacheParticionadoA4(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, pgteste.Novo(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Máquina nula do legado intacta.
	if _, err := s.RegistrarCoord(ctx, Registro{Nome: "legado-sem-maq", Pane: "wA:p1"}); err != nil {
		t.Fatalf("legado sem máquina falhou: %v", err)
	}

	ana, err := s.GarantirUsuario(ctx, "ana", "Ana")
	if err != nil {
		t.Fatal(err)
	}
	ctx19 := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-a4", Hostname: "h4"}), VersaoAPIDesktop)

	// Dois cores distintos com mesmo endereço t7 na mesma máquina.
	c1, err := s.RegistrarCoord(ctx19, Registro{Nome: "c1", Pane: "t7", Runtime: RuntimeHerdrCore, CanalRuntime: "s1", CoreID: "core-A"})
	if err != nil {
		t.Fatalf("c1: %v", err)
	}
	c2, err := s.RegistrarCoord(ctx19, Registro{Nome: "c2", Pane: "t7", Runtime: RuntimeHerdrCore, CanalRuntime: "s2", CoreID: "core-B"})
	if err != nil {
		t.Fatalf("c2: %v", err)
	}
	// Conferir que c1 NÃO perdeu t7 quando c2 registrou t7 em outro core!
	coords, err := s.ListarCoords(ctx19)
	if err != nil {
		t.Fatal(err)
	}
	achados := map[string]Coordenador{}
	for _, c := range coords {
		achados[c.Nome] = c
	}
	if achados["c1"].PaneID == nil || *achados["c1"].PaneID != "t7" || achados["c2"].PaneID == nil || *achados["c2"].PaneID != "t7" {
		t.Fatalf("colisão ou desvinculação cruzada entre cores: c1=%+v c2=%+v", achados["c1"], achados["c2"])
	}

	// Atualização parcial de c1 (só projeto) preserva runtime=herdr-core sem fallback para 'herdr'.
	c1Atual, err := s.RegistrarCoord(ctx19, Registro{Nome: "c1", Projeto: "orq"})
	if err != nil {
		t.Fatalf("atualização parcial c1: %v", err)
	}
	if c1Atual.Runtime != RuntimeHerdrCore || c1Atual.CoreID != "core-A" || c1Atual.CanalRuntime != "s1" {
		t.Fatalf("fallback indevido em atualização parcial: %+v", c1Atual)
	}
	_ = c1
	_ = c2

	// Cliente < v19 recusado ao tentar alterar coordenador herdr-core ou gravar cache Desktop.
	ctx18 := ComVersaoAPI(ComMaquina(ComUsuario(ctx, ana), MaquinaLocal{Chave: "maq-a4", Hostname: "h4"}), 18)
	if _, err := s.RegistrarCoord(ctx18, Registro{Nome: "c1", Projeto: "outro"}); err == nil || output.AsError(err).Code != "operacao_incompativel_versao" {
		t.Fatalf("cliente v18 deveria ser recusado em RegistrarCoord herdr-core, veio %v", err)
	}
	if err := s.GravarCache(ctx18, FonteHerdr, "sessao:herdr-core:s1:core-A", SessaoHerdr{}, nil); err == nil || output.AsError(err).Code != "operacao_incompativel_versao" {
		t.Fatalf("cliente v18 deveria ser recusado em GravarCache herdr-core, veio %v", err)
	}

	// Endereço remoto alheio (machine/t7) recusado no cache; labels sensíveis sanitizados.
	errRemoto := s.GravarCache(ctx19, FonteHerdr, "sessao:herdr-core:s1:core-A", SessaoHerdr{
		Runtime: RuntimeHerdrCore,
		CoreID:  "core-A",
		Panes:   map[string]PaneHerdr{"outra-maq/t7": {Status: "idle"}},
	}, nil)
	if errRemoto == nil || !strings.Contains(errRemoto.Error(), "remoto") {
		t.Fatalf("esperava recusa de endereço remoto no cache, veio %v", errRemoto)
	}
	if err := s.GravarCache(ctx19, FonteHerdr, "sessao:herdr-core:s1:core-A", SessaoHerdr{
		Runtime: RuntimeHerdrCore,
		CoreID:  "core-A",
		Panes: map[string]PaneHerdr{
			"t7": {Status: "idle", Labels: map[string]string{"orq.us": "orq/159", "token_envio": "segredo"}},
		},
	}, nil); err != nil {
		t.Fatalf("GravarCache particionado válido falhou: %v", err)
	}
	linhas, err := s.LerCache(ctx19, FonteHerdr)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range linhas {
		if strings.Contains(string(c.Valor), "segredo") || strings.Contains(string(c.Valor), "token_envio") {
			t.Fatalf("cache vazou campo sensível: %s", string(c.Valor))
		}
	}
}
