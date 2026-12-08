package tui

import (
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
	"github.com/charmbracelet/x/ansi"
)

func TestFaixaMostraAMaquina(t *testing.T) {
	s := snapshot()
	m := central.Maquina{ID: 1, Nome: "laptop\x1b[31m", Online: true, Esta: true}
	s.Coordenadores[0].Ondas[0].Maquina = &m
	s.PendenciasAbertas[0].OndaID = s.Coordenadores[0].Ondas[0].ID
	aqui := cores.Desenhar(s, Opcoes{Coord: "convey", Largura: 120, Agora: agora})
	texto := strings.Join(planas(aqui), "\n")
	if !strings.Contains(texto, "convey · laptop") || strings.Contains(texto, "offline") || strings.Contains(texto, "\x1b") {
		t.Fatalf("faixa da máquina online:\n%q", texto)
	}
	comPane := func(tl Tela) (n int) {
		for _, l := range tl.Linhas {
			if l.Pane != "" {
				n++
			}
		}
		return n
	}
	if comPane(aqui) == 0 {
		t.Fatal("a onda desta máquina perdeu o foco de pane")
	}
	// De outra máquina e offline: vencida, e sem pane para focar (o mesmo id aqui é outro pane).
	m.Online, m.Esta = false, false
	fora := cores.Desenhar(s, Opcoes{Coord: "convey", Largura: 120, Agora: agora})
	texto = strings.Join(planas(fora), "\n")
	if !strings.Contains(texto, "laptop") || !strings.Contains(texto, "offline, vencido") || strings.Contains(texto, "↗") {
		t.Fatalf("faixa da máquina offline:\n%s", texto)
	}
	if n := comPane(fora); n != 0 {
		t.Fatalf("%d linhas ainda focam um pane de outra máquina", n)
	}
	if s.Coordenadores[0].Ondas[0].US[0].PaneID == nil {
		t.Fatal("Desenhar mudou o snapshot recebido")
	}
	for _, l := range planas(cores.Desenhar(s, Opcoes{Coord: "convey", Largura: 50, Agora: agora})) {
		if got := ansi.StringWidth(l); got > 50 {
			t.Errorf("linha de %d: %q", got, l)
		}
	}
}

func TestFaixaMostraMotivoOffline(t *testing.T) {
	s := snapshot()
	motivoAPI := central.MotivoOfflineAPIDesatualizada
	vCli, vSrv := 4, 6
	m := central.Maquina{ID: 1, Nome: "laptop", Online: false, MotivoOffline: &motivoAPI, APICliente: &vCli, APIServidor: &vSrv}
	s.Coordenadores[0].Ondas[0].Maquina = &m
	texto := strings.Join(planas(cores.Desenhar(s, Opcoes{Coord: "convey", Largura: 120, Agora: agora})), "\n")
	if !strings.Contains(texto, "offline · API v4 ≠ v6, vencido") {
		t.Fatalf("faixa sem motivo de API:\n%s", texto)
	}
	motivoTimeout := central.MotivoOfflineTimeout
	m.MotivoOffline, m.APICliente, m.APIServidor = &motivoTimeout, nil, nil
	texto = strings.Join(planas(cores.Desenhar(s, Opcoes{Coord: "convey", Largura: 120, Agora: agora})), "\n")
	if !strings.Contains(texto, "offline · timeout, vencido") {
		t.Fatalf("faixa sem motivo de timeout:\n%s", texto)
	}
}
