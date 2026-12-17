package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
)

// intervaloAvisoAPI limita a frequência de avisos de fim de suporte no stderr e no log do daemon.
const intervaloAvisoAPI = 6 * time.Hour

const arquivoAvisoAPI = "aviso-api.json"

type limitadorAvisoAPI struct {
	mu         sync.Mutex
	dir        string
	componente string
	intervalo  time.Duration
	now        func() time.Time
	out        io.Writer
	memoria    map[string]time.Time
}

func novoLimitadorAvisoAPI(env func(string) string, componente string, out io.Writer, now func() time.Time) *limitadorAvisoAPI {
	dir, _ := central.DirPadrao(env)
	if now == nil {
		now = time.Now
	}
	return &limitadorAvisoAPI{
		dir:        dir,
		componente: componente,
		intervalo:  intervaloAvisoAPI,
		now:        now,
		out:        out,
		memoria:    map[string]time.Time{},
	}
}

func (l *limitadorAvisoAPI) Avisar(av api.AvisoAPI) {
	if l == nil || l.out == nil {
		return
	}
	chave := fmt.Sprintf("%s|%s|%d|%d", l.componente, av.Servidor, av.ClienteAPI, av.ServidorAPI)
	agora := l.now().UTC()

	l.mu.Lock()
	defer l.mu.Unlock()

	if ult, ok := l.memoria[chave]; ok && agora.Sub(ult) < l.intervalo {
		return
	}
	destravar := travarArquivoAvisoAPI(l.dir)
	defer destravar()

	estado := l.lerDisco()
	if estado == nil {
		estado = map[string]string{}
	}
	if raw, ok := estado[chave]; ok {
		if ult, err := time.Parse(time.RFC3339, raw); err == nil && agora.Sub(ult) < l.intervalo {
			l.memoria[chave] = ult
			return
		}
	}
	l.memoria[chave] = agora
	estado[chave] = agora.Format(time.RFC3339)
	l.gravarDisco(estado)
	_, _ = fmt.Fprintln(l.out, av.Mensagem())
}

func (l *limitadorAvisoAPI) lerDisco() map[string]string {
	out := map[string]string{}
	if l.dir == "" {
		return out
	}
	b, err := os.ReadFile(filepath.Join(l.dir, arquivoAvisoAPI))
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]string{}
	}
	return out
}

func (l *limitadorAvisoAPI) gravarDisco(estado map[string]string) {
	if l.dir == "" {
		return
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return
	}
	b, err := json.Marshal(estado)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(l.dir, ".aviso-api-*.tmp")
	if err != nil {
		return
	}
	nome := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(nome)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(nome)
		return
	}
	if err := os.Rename(nome, filepath.Join(l.dir, arquivoAvisoAPI)); err != nil {
		_ = os.Remove(nome)
	}
}
