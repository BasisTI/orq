package credencial

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestChaveDaMaquina(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "estado")
	env := func(k string) string {
		if k == "ORQ_STATE_DIR" {
			return dir
		}
		return ""
	}
	// Dois processos que sobem juntos ficam com a mesma chave.
	chaves := make([]string, 8)
	var wg sync.WaitGroup
	for i := range chaves {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := Maquina(env)
			if err != nil {
				t.Error(err)
				return
			}
			chaves[i] = m.Chave
		}()
	}
	wg.Wait()
	host, _ := os.Hostname()
	m, err := Maquina(env)
	if err != nil || len(m.Chave) != 32 || m.Hostname != host {
		t.Fatalf("máquina = %+v, %v", m, err)
	}
	for _, c := range chaves {
		if c != m.Chave {
			t.Fatalf("chaves diferentes: %q e %q", c, m.Chave)
		}
	}
	if sobras, _ := filepath.Glob(filepath.Join(dir, "maquina.id.*")); len(sobras) != 0 {
		t.Fatalf("sobraram temporários: %v", sobras)
	}
	// Arquivo estragado é erro, não uma máquina nova em silêncio.
	if err := os.WriteFile(filepath.Join(dir, ArquivoMaquina), []byte("x y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Maquina(env); err == nil {
		t.Fatal("aceitou chave estragada")
	}
}
