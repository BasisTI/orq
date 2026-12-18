//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package cli

func travarArquivoAvisoAPI(string) func() { return func() {} }
