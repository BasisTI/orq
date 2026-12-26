package pendencias_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/hcfalso"
	"github.com/BasisTI/orq/internal/pendencias"
	"github.com/BasisTI/orq/internal/pgteste"
	"github.com/BasisTI/orq/internal/refs"
	"github.com/BasisTI/orq/internal/runtime"
)

func TestTG180_AvisoSemReceptorESocketInativoRegistraCausaERecuperacaoSemCaminho(t *testing.T) {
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
		central.ComMaquina(central.ComUsuario(ctx, ana), central.MaquinaLocal{Chave: "m-tg180-av", Hostname: "m-tg180-av"}),
		central.VersaoAPIDesktop,
	)

	dir, err := os.MkdirTemp("", "rcp-tg180-av-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	srv := hcfalso.Novo("core-av-180")
	hc := srv.Adaptador("qa", dir)

	// 1. Coordenador SEM receptor registrado na criação da onda.
	cSem, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-sem-rcp", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-av-180",
	})
	if err != nil {
		t.Fatalf("RegistrarCoord sem receptor: %v", err)
	}
	u1 := refs.US{Projeto: "orq", Ref: 180}
	if _, err := st.CriarOnda(ctx, cSem, central.NovaOnda{Nome: "onda-sem-rcp", Titulo: "Onda Sem Receptor", US: []refs.US{u1}}); err != nil {
		t.Fatal(err)
	}
	p1, err := st.AbrirPendencia(ctx, &cSem, u1, "duvida", "Decidir?", "Decidir?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &cSem, refs.Pend{US: u1, Numero: p1.Numero}, central.Resposta{Texto: "Opcao 1", Por: "ana"}); err != nil {
		t.Fatal(err)
	}

	// Registrar um receptor DEPOIS de criar a onda NÃO pode desviar o aviso da onda já criada!
	instPosterior := runtime.GerarInstanciaID()
	sinkPosterior := &sinkReciboR4{}
	rcpPosterior := &runtime.Receptor{InstanciaID: instPosterior, DirEstado: dir, Sink: sinkPosterior}
	if err := rcpPosterior.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpPosterior.Fechar()
	if _, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-sem-rcp", Pane: "t1", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-av-180",
		InstanciaReceptorID: instPosterior,
	}); err != nil {
		t.Fatalf("re-registrar coord com receptor posterior: %v", err)
	}

	svc := &pendencias.Servico{
		St:        st,
		Av:        pendencias.Roteado{DirEstado: dir, Desktop: hc},
		DirEstado: dir,
	}
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar (sem receptor): %v", err)
	}
	if sinkPosterior.chamadas != 0 {
		t.Fatalf("aviso da onda antiga não pode ser desviado para receptor registrado depois: chamadas=%d", sinkPosterior.chamadas)
	}
	if srv.SendCalls != 0 {
		t.Fatalf("nunca deve degradar para terminal.send: SendCalls=%d", srv.SendCalls)
	}
	falhas, err := st.ListarAvisosEntrega(ctx, &u1, central.StatusAvisoFalhaPreEnvio)
	if err != nil || len(falhas) != 1 {
		t.Fatalf("esperado 1 registro falha_pre_envio, veio len=%d err=%v", len(falhas), err)
	}
	mot1 := ""
	if falhas[0].MotivoErro != nil {
		mot1 = *falhas[0].MotivoErro
	}
	if !strings.Contains(mot1, "orq runtime receptor") || !strings.Contains(mot1, "orq coord registrar") {
		t.Fatalf("falha_pre_envio sem receptor deve registrar causa e recuperação: %q", mot1)
	}
	if strings.Contains(mot1, dir) || strings.Contains(mot1, ".sock") {
		t.Fatalf("falha_pre_envio não deve expor caminho do socket: %q", mot1)
	}

	// 2. Coordenador COM receptor registrado, mas socket INATIVO.
	instInat := runtime.GerarInstanciaID()
	sockInat := filepath.Join(dir, "receptores", instInat+".sock")
	cInat, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-sock-inat", Pane: "t2", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-av-180",
		InstanciaReceptorID: instInat,
	})
	if err != nil {
		t.Fatal(err)
	}
	u2 := refs.US{Projeto: "orq", Ref: 181}
	if _, err := st.CriarOnda(ctx, cInat, central.NovaOnda{Nome: "onda-sock-inat", Titulo: "Onda Socket Inativo", US: []refs.US{u2}}); err != nil {
		t.Fatal(err)
	}
	p2, err := st.AbrirPendencia(ctx, &cInat, u2, "duvida", "Seguir?", "Seguir?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &cInat, refs.Pend{US: u2, Numero: p2.Numero}, central.Resposta{Texto: "Sim", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar (socket inativo): %v", err)
	}
	falhas2, err := st.ListarAvisosEntrega(ctx, &u2, central.StatusAvisoFalhaPreEnvio)
	if err != nil || len(falhas2) != 1 {
		t.Fatalf("esperado 1 registro falha_pre_envio para socket inativo, veio len=%d err=%v", len(falhas2), err)
	}
	mot2 := ""
	if falhas2[0].MotivoErro != nil {
		mot2 = *falhas2[0].MotivoErro
	}
	if !strings.Contains(mot2, "socket inativo") {
		t.Fatalf("falha_pre_envio de socket inativo deve registrar causa clara: %q", mot2)
	}
	if strings.Contains(mot2, dir) || strings.Contains(mot2, sockInat) || strings.Contains(mot2, ".sock") {
		t.Fatalf("falha_pre_envio de socket inativo vazou caminho do socket: %q", mot2)
	}

	// 3. Coordenador COM receptor ativo preparado antes da onda -> 1 entrega exata por versão.
	instAtivo := runtime.GerarInstanciaID()
	sinkAtivo := &sinkReciboR4{}
	cAtivo, err := st.RegistrarCoord(ctx, central.Registro{
		Nome: "coord-ativo", Pane: "t3", Runtime: central.RuntimeHerdrCore, CanalRuntime: "qa", CoreID: "core-av-180",
		InstanciaReceptorID: instAtivo,
	})
	if err != nil || cAtivo.VinculoInstanciaID == nil {
		t.Fatalf("RegistrarCoord ativo: %v", err)
	}
	rcpAtivo := &runtime.Receptor{
		InstanciaID: instAtivo, VinculoInstanciaID: *cAtivo.VinculoInstanciaID, DirEstado: dir, Sink: sinkAtivo,
	}
	if err := rcpAtivo.Iniciar(); err != nil {
		t.Fatal(err)
	}
	defer rcpAtivo.Fechar()

	u3 := refs.US{Projeto: "orq", Ref: 182}
	if _, err := st.CriarOnda(ctx, cAtivo, central.NovaOnda{Nome: "onda-ativa", Titulo: "Onda Ativa", US: []refs.US{u3}}); err != nil {
		t.Fatal(err)
	}
	p3, err := st.AbrirPendencia(ctx, &cAtivo, u3, "duvida", "Aprovar?", "Aprovar?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ResponderPendencia(ctx, &cAtivo, refs.Pend{US: u3, Numero: p3.Numero}, central.Resposta{Texto: "Aprovado", Por: "ana"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar (ativo): %v", err)
	}
	if sinkAtivo.chamadas != 1 {
		t.Fatalf("esperada exatamente 1 entrega ao receptor ativo, houve %d", sinkAtivo.chamadas)
	}
	// Segundo ciclo não pode reenviar a mesma versão.
	if err := svc.Avisar(ctx); err != nil {
		t.Fatalf("Servico.Avisar (2o ciclo): %v", err)
	}
	if sinkAtivo.chamadas != 1 {
		t.Fatalf("2o ciclo não deveria reenviar aviso já entregue: chamadas=%d", sinkAtivo.chamadas)
	}
	entregues, err := st.ListarAvisosEntrega(ctx, &u3, central.StatusAvisoEntregue)
	if err != nil || len(entregues) != 1 {
		t.Fatalf("esperado 1 aviso entregue no banco, veio len=%d err=%v", len(entregues), err)
	}
}
