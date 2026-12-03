package enriquecer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BasisTI/orq/internal/central"
)

// A URL do banco pode levar senha, e nenhuma ferramenta externa precisa dela.
func TestFerramentasNaoRecebemAURLDoBanco(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "falsa")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec /usr/bin/env\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(central.VarBanco, "postgres://orq:segredo@127.0.0.1:5432/orq")
	t.Setenv("ORQ_MARCA_DO_TESTE", "fica")
	f := Ferramentas{Env: func(k string) string {
		for _, v := range VariavelBin {
			if k == v {
				return bin
			}
		}
		return ""
	}}
	for nome := range VariavelBin {
		for _, extra := range [][]string{nil, {"MAIS=1", central.VarBanco + "=postgres://outra"}} {
			out, err := f.RodarComEnv(context.Background(), extra, nome)
			if err != nil {
				t.Fatal(err)
			}
			s := string(out)
			if strings.Contains(s, central.VarBanco) || !strings.Contains(s, "ORQ_MARCA_DO_TESTE=fica") || (extra != nil && !strings.Contains(s, "MAIS=1")) {
				t.Errorf("%s (extra %v): ambiente errado; tem a URL = %v", nome, extra, strings.Contains(s, central.VarBanco))
			}
		}
	}
}
