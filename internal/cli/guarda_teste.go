//go:build orq_teste_isolamento

package cli

import (
	"fmt"
	"os"

	"github.com/BasisTI/orq/internal/semdaemon"
	"github.com/BasisTI/orq/internal/web"
)

// Ativo exclusivamente nos binários compilados para testes com -tags orq_teste_isolamento
// (ex.: internal/upgrade). O binário normal de produção não inclui este arquivo.
func init() {
	aoLerConfigPlugin = semdaemon.RegistrarConfigPlugin
	web.AoAbrirSocketUnix = semdaemon.RegistrarSocketWeb
	if err := semdaemon.AtivarGuardaFilho(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
