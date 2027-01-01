package runtime

import (
	"slices"
	"testing"
)

// R4 (R3 Sério 1): a sessão explícita nunca herda HC_SESSION/HC_SOCKET do chamador.
func TestR4_EnvHCSessaoExplicitaRemoveSelecaoHerdada(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HC_SESSION=b", "HC_SOCKET=/tmp/sock-b", "HOME=/h"}

	got := EnvHCSessaoExplicita(base, nil)
	if want := []string{"PATH=/usr/bin", "HOME=/h"}; !slices.Equal(got, want) {
		t.Fatalf("sem envExtra: %v, esperava %v", got, want)
	}

	got = EnvHCSessaoExplicita(base, []string{"HC_SOCKET=/tmp/sock-pedido"})
	if want := []string{"PATH=/usr/bin", "HOME=/h", "HC_SOCKET=/tmp/sock-pedido"}; !slices.Equal(got, want) {
		t.Fatalf("HC_SOCKET explícito: %v, esperava %v", got, want)
	}

	got = EnvHCSessaoExplicita(base, []string{"HC_SOCKET="})
	if want := []string{"PATH=/usr/bin", "HOME=/h"}; !slices.Equal(got, want) {
		t.Fatalf("HC_SOCKET vazio: %v, esperava %v", got, want)
	}

	// O caminho não explícito continua herdando (comportamento anterior preservado).
	if got := mesclarEnvHC(base, nil); !slices.Equal(got, base) {
		t.Fatalf("mesclarEnvHC mudou o ambiente herdado: %v", got)
	}
}
