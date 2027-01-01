package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/central"
)

func TestVistaCentralInatividadeEPausa(t *testing.T) {
	agora := time.Date(2027, 1, 1, 15, 0, 0, 0, time.UTC)
	ultParada := agora.Add(-75 * time.Minute).Format(time.RFC3339)
	avisoEm := agora.Add(-15 * time.Minute).Format(time.RFC3339)
	pausaEm := agora.Add(-30 * time.Minute).Format(time.RFC3339)
	motivoPausa := "janela de deploy"
	pat := "1h"
	motivoParada := central.MotivoInatividadeSemAtualizacoes
	motivoPausada := central.MotivoInatividadeOndaPausada

	oParada := central.Onda{
		ID:                1,
		Coordenador:       "c1",
		Titulo:            "Onda parada",
		AutorizacaoAte:    "merge",
		Ordem:             "estrita",
		CriadaEm:          ultParada,
		UltimaAtividadeEm: &ultParada,
		Inatividade: &central.InatividadeOnda{
			Estado:           central.InatividadeParada,
			Motivo:           &motivoParada,
			ParadaDesde:      &ultParada,
			PatamarAtual:     &pat,
			PatamarIndice:    1,
			AvisoCoordEstado: central.AvisoCoordEnviado,
			AvisoCoordEm:     &avisoEm,
		},
		US: []central.US{{ID: "TG-1", Chave: "orq/1", Projeto: "orq", Ref: 1, Status: "exec"}},
	}
	oPausada := central.Onda{
		ID:                2,
		Coordenador:       "c2",
		Titulo:            "Onda pausada",
		AutorizacaoAte:    "merge",
		Ordem:             "livre",
		CriadaEm:          ultParada,
		PausadaEm:         &pausaEm,
		PausaMotivo:       &motivoPausa,
		UltimaAtividadeEm: &ultParada,
		Inatividade: &central.InatividadeOnda{
			Estado:           central.InatividadePausada,
			Motivo:           &motivoPausada,
			AvisoCoordEstado: central.AvisoCoordNaoAplicavel,
		},
		US: []central.US{{ID: "TG-2", Chave: "orq/2", Projeto: "orq", Ref: 2, Status: "wait"}},
	}

	snap := central.Snapshot{
		Versao: central.VersaoSnapshot,
		Coordenadores: []central.CoordSnapshot{
			{Coordenador: central.Coordenador{Nome: "c1"}, Ondas: []central.Onda{oParada}},
			{Coordenador: central.Coordenador{Nome: "c2"}, Ondas: []central.Onda{oPausada}},
		},
	}

	vc := vistaCentral(snap, agora, Filtro{})
	if len(vc.Ondas) != 2 {
		t.Fatalf("esperava 2 ondas, got %d", len(vc.Ondas))
	}
	if vc.Ondas[0].ID != 1 || vc.Ondas[0].Atencao != 2 || !vc.Ondas[0].Parada {
		t.Fatalf("onda parada deveria vir primeiro com Atencao=2, got %+v", vc.Ondas[0])
	}
	if vc.Ondas[1].ID != 2 || !vc.Ondas[1].Pausada || vc.Ondas[1].Atencao != 0 {
		t.Fatalf("onda pausada deveria vir depois com Atencao=0, got %+v", vc.Ondas[1])
	}
	if !strings.Contains(vc.Ondas[0].AvisoCoord, "coordenador avisado") {
		t.Fatalf("esperava resumo de aviso ao coordenador, got %q", vc.Ondas[0].AvisoCoord)
	}

	temSituacaoParada := false
	for _, it := range vc.Situacao.Itens {
		if strings.Contains(it.Texto, "1 onda parada") {
			temSituacaoParada = true
		}
	}
	if !temSituacaoParada {
		t.Fatalf("SituacaoVista deveria incluir '1 onda parada', got %+v", vc.Situacao.Itens)
	}

	// GET /avisos emite tipo "inatividade" apenas para a onda parada (não para a pausada).
	avs := montarAvisos(snap)
	if len(avs.Itens) != 1 {
		t.Fatalf("esperava 1 aviso de inatividade, got %+v", avs.Itens)
	}
	if avs.Itens[0].Tipo != "inatividade" || avs.Itens[0].ID != "i:1@"+ultParada+":p1" || avs.Itens[0].Href != "/#onda-1" {
		t.Fatalf("aviso de inatividade inesperado: %+v", avs.Itens[0])
	}

	// Diário mascara panes nos 6 novos eventos.
	for _, tipo := range []string{
		"onda.pausar", "onda.retomar",
		"inatividade.alerta", "inatividade.resolvida",
		"inatividade.aviso_coord", "inatividade.aviso_coord_falhou",
	} {
		raw := json.RawMessage(`{"motivo":"falha em wA:p12 (coord)","patamar":"1h","patamar_indice":1,"automatica":true,"gatilho":"us.status"}`)
		ev := vistaEvento(tipo, raw)
		if ev.Omitido {
			t.Fatalf("evento %s não deveria estar omitido no diário", tipo)
		}
		if strings.Contains(ev.Bruto, "wA:p12") || strings.Contains(ev.Citacao, "wA:p12") {
			t.Fatalf("evento %s vazou pane no diário: bruto=%q cit=%q", tipo, ev.Bruto, ev.Citacao)
		}
	}
}
