//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package credencial

import "context"

// travar sem flock: só o mutex do processo. Dois processos renovando juntos podem custar um
// orq login novo.
func travar(context.Context, string) (func(), error) { return func() {}, nil }
