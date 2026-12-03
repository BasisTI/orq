package pendencias

import (
	"context"
	"testing"

	"github.com/BasisTI/orq/internal/herdrfalso/falsotest"
)

// O daemon que reinicia entre entregar o aviso e conseguir marcá-lo só repete a marcação: o
// coordenador não recebe o mesmo prompt de novo.
func TestAvisoEntregueNaoRepeteDepoisDoReinicio(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	h := falsotest.Novo(t)
	h.AgenteFixo("wA:p1", "coord", "idle")
	estado := t.TempDir()
	st := &semEscrita{Central: a.st, falhando: true}
	daemon := func() *Servico {
		s := servicoCom(t, a, herdrAvisador(h))
		s.St, s.DirEstado = st, estado
		return s
	}
	a.grava(worker+"decisao-yaml.md", decisao)
	if _, err := a.st.EnviarMensagem(ctx, ondaDe(t, a), "pergunta", "cedric"); err != nil {
		t.Fatal(err)
	}
	antes := daemon()
	for range 3 {
		_ = antes.Ciclo(ctx)
	}
	if ps := h.Prompts("wA:p1"); len(ps) != 2 {
		t.Fatalf("prompts antes do reinício = %q", ps)
	}
	st.falhando = false
	depois := daemon()
	for range 3 {
		if err := depois.Ciclo(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if ps := h.Prompts("wA:p1"); len(ps) != 2 {
		t.Fatalf("o reinício repetiu o prompt: %q", ps)
	}
	av, err := a.st.AvisosPendentes(ctx)
	ms, errM := a.st.MensagensParaAvisar(ctx)
	if err != nil || errM != nil || len(av) != 0 || len(ms) != 0 {
		t.Fatalf("não marcou: avisos %+v, mensagens %+v (%v %v)", av, ms, err, errM)
	}
	if n := contar(t, a, "pend.avisada"); n != 1 {
		t.Fatalf("pend.avisada = %d", n)
	}
}
