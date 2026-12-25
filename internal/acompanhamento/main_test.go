package acompanhamento_test

import (
	"os"
	"testing"

	"github.com/BasisTI/orq/internal/pgteste"
)

func TestMain(m *testing.M) {
	os.Exit(pgteste.Main(m.Run))
}
