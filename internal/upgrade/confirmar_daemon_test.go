package upgrade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
)

// cenarioConfirmacao monta um /proc sintético e um relógio controlado para exercitar
// confirmarDaemonCom e pararCom sem depender de processos reais nem de carga externa.
type cenarioConfirmacao struct {
	t      *testing.T
	proc   string
	dir    string
	pid    string
	pidInt int
	dev    uint64
	ino    uint64
	agora  time.Time
	sinais []int
}

func novoCenarioConfirmacao(t *testing.T) *cenarioConfirmacao {
	t.Helper()
	raiz := t.TempDir()
	c := &cenarioConfirmacao{
		t:      t,
		proc:   filepath.Join(raiz, "proc"),
		dir:    filepath.Join(raiz, "estado"),
		pid:    "4242",
		pidInt: 4242,
		dev:    uint64(252) << 8, // fc:00
		ino:    131,
		agora:  time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC),
	}
	if err := os.MkdirAll(filepath.Join(c.proc, c.pid, "fdinfo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	orqBin := filepath.Join(raiz, "orq")
	escrever(t, orqBin, "", 0o755)
	if err := os.Symlink(orqBin, filepath.Join(c.proc, c.pid, "exe")); err != nil {
		t.Fatal(err)
	}
	escrever(t, filepath.Join(c.proc, c.pid, "cmdline"), "/usr/local/bin/orq\x00daemon\x00--tick\x005s\x00", 0o644)
	escrever(t, filepath.Join(c.proc, c.pid, "environ"), "HOME=/tmp\x00ORQ_STATE_DIR="+c.dir+"\x00", 0o644)
	escrever(t, filepath.Join(c.dir, enriquecer.ArquivoTravaDaemon), c.pid+"\n", 0o600)
	return c
}

func (c *cenarioConfirmacao) linhaValida() string {
	return fmt.Sprintf("1: FLOCK  ADVISORY  WRITE %d fc:00:%d 0 EOF", c.pidInt, c.ino)
}

func (c *cenarioConfirmacao) verificadorBase() verificadorDaemon {
	ativo := true
	return verificadorDaemon{
		procRaiz: c.proc,
		espera:   300 * time.Millisecond,
		passo:    25 * time.Millisecond,
		agora:    func() time.Time { return c.agora },
		dormir: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.agora = c.agora.Add(d)
			return ctx.Err()
		},
		daemonAtivo: func(string) (bool, string, error) {
			return ativo, c.pid, nil
		},
		statArquivo: func(string) (uint64, uint64, bool) {
			return c.dev, c.ino, true
		},
		lerProcLocks: func() ([]byte, error) {
			return nil, nil
		},
		sinalizar: func(pid int) error {
			c.sinais = append(c.sinais, pid)
			ativo = false
			return nil
		},
	}
}

func exigirDaemonAlheio(t *testing.T, err error, sinais []int) {
	t.Helper()
	if err == nil {
		t.Fatal("esperava erro daemon_alheio, obteve nil")
	}
	oe := output.AsError(err)
	if oe.Code != "daemon_alheio" || oe.Exit != output.ExitConflict {
		t.Fatalf("erro = %v (code=%q exit=%d), quero daemon_alheio/ExitConflict", err, oe.Code, oe.Exit)
	}
	if len(sinais) != 0 {
		t.Fatalf("processo recebeu sinais indevidos: %v", sinais)
	}
}

func TestConfirmarDaemonPorFDInfoSemProcLocks(t *testing.T) {
	c := novoCenarioConfirmacao(t)
	// Simula descritor desaparecido (symlink quebrado), descritor com outra trava e descritor válido.
	if err := os.Symlink(filepath.Join(c.proc, "inexistente"), filepath.Join(c.proc, c.pid, "fdinfo", "3")); err != nil {
		t.Fatal(err)
	}
	escrever(t, filepath.Join(c.proc, c.pid, "fdinfo", "4"), "pos:\t0\nlock:\t1: FLOCK  ADVISORY  WRITE 4242 fc:00:999 0 EOF\n", 0o644)
	escrever(t, filepath.Join(c.proc, c.pid, "fdinfo", "5"), "pos:\t6\nflags:\t02100002\nlock:\t"+c.linhaValida()+"\n", 0o644)

	v := c.verificadorBase()
	v.lerProcLocks = func() ([]byte, error) {
		return nil, errors.New("/proc/locks indisponível")
	}

	if err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v); err != nil {
		t.Fatalf("pararCom: %v", err)
	}
	if len(c.sinais) != 1 || c.sinais[0] != c.pidInt {
		t.Fatalf("sinais = %v, quero [%d]", c.sinais, c.pidInt)
	}
}

func TestConfirmarDaemonRecorreAoProcLocksQuandoFDInfoTemOutraTrava(t *testing.T) {
	c := novoCenarioConfirmacao(t)
	// Outro descritor expõe linha lock:, mas de outro arquivo: o fallback global ainda deve rodar.
	escrever(t, filepath.Join(c.proc, c.pid, "fdinfo", "3"), "pos:\t0\nlock:\t1: FLOCK  ADVISORY  WRITE 4242 fc:00:999 0 EOF\n", 0o644)

	v := c.verificadorBase()
	v.lerProcLocks = func() ([]byte, error) {
		return []byte("1: POSIX  ADVISORY  READ 9999 fc:00:10 0 EOF\n" + c.linhaValida() + "\n"), nil
	}

	if err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v); err != nil {
		t.Fatalf("pararCom: %v", err)
	}
	if len(c.sinais) != 1 || c.sinais[0] != c.pidInt {
		t.Fatalf("sinais = %v, quero [%d]", c.sinais, c.pidInt)
	}
}

func TestConfirmarDaemonLeProcLocksAlemDe64KiB(t *testing.T) {
	c := novoCenarioConfirmacao(t)
	var b strings.Builder
	for i := 0; i < 1600; i++ {
		fmt.Fprintf(&b, "%d: POSIX  ADVISORY  READ 10000 fc:00:%d 0 EOF\n", i+1, 10000+i)
	}
	if b.Len() <= blocoLeituraProcLocks {
		t.Fatalf("fixture menor que 64 KiB: %d", b.Len())
	}
	b.WriteString(c.linhaValida() + "\n")
	escrever(t, filepath.Join(c.proc, "locks"), b.String(), 0o644)

	v := c.verificadorBase()
	v.lerProcLocks = nil // usa lerArquivoEmBlocos em filepath.Join(c.proc, "locks")

	if err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v); err != nil {
		t.Fatalf("pararCom: %v", err)
	}
	if len(c.sinais) != 1 || c.sinais[0] != c.pidInt {
		t.Fatalf("sinais = %v, quero [%d]", c.sinais, c.pidInt)
	}
}

func TestConfirmarDaemonRecuperaAusenciaTransitoriaNoProcLocks(t *testing.T) {
	c := novoCenarioConfirmacao(t)
	v := c.verificadorBase()
	leituras := 0
	v.lerProcLocks = func() ([]byte, error) {
		leituras++
		if leituras == 1 {
			return []byte("1: POSIX  ADVISORY  READ 9999 fc:00:10 0 EOF\n"), nil
		}
		return []byte(c.linhaValida() + "\n"), nil
	}

	if err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v); err != nil {
		t.Fatalf("pararCom: %v", err)
	}
	if leituras != 2 {
		t.Fatalf("leituras = %d, quero 2", leituras)
	}
	if len(c.sinais) != 1 || c.sinais[0] != c.pidInt {
		t.Fatalf("sinais = %v, quero [%d]", c.sinais, c.pidInt)
	}
}

func TestConfirmarDaemonInterrompeEmDivergenciasDeIdentidade(t *testing.T) {
	casos := []struct {
		nome       string
		configurar func(c *cenarioConfirmacao, v *verificadorDaemon)
	}{
		{
			nome: "perda da trava na segunda tentativa",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				chamadas := 0
				v.daemonAtivo = func(string) (bool, string, error) {
					chamadas++
					if chamadas == 1 {
						return true, c.pid, nil
					}
					return false, "", nil
				}
				v.lerProcLocks = func() ([]byte, error) {
					if chamadas > 1 {
						return []byte(c.linhaValida() + "\n"), nil
					}
					return nil, nil
				}
			},
		},
		{
			nome: "pid vazio na trava",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				v.daemonAtivo = func(string) (bool, string, error) {
					return true, "", nil
				}
			},
		},
		{
			nome: "pid alterado na segunda tentativa",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				chamadas := 0
				v.daemonAtivo = func(string) (bool, string, error) {
					chamadas++
					if chamadas == 1 {
						return true, c.pid, nil
					}
					return true, "9999", nil
				}
			},
		},
		{
			nome: "inode trocado entre tentativas mesmo com linha valida para o novo inode",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				chamadas := 0
				v.statArquivo = func(string) (uint64, uint64, bool) {
					chamadas++
					if chamadas == 1 {
						return c.dev, 131, true
					}
					return c.dev, 222, true
				}
				v.lerProcLocks = func() ([]byte, error) {
					if chamadas >= 2 {
						return []byte(fmt.Sprintf("1: FLOCK  ADVISORY  WRITE %d fc:00:222 0 EOF\n", c.pidInt)), nil
					}
					return nil, nil
				}
			},
		},
		{
			nome: "dispositivo trocado entre tentativas",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				chamadas := 0
				v.statArquivo = func(string) (uint64, uint64, bool) {
					chamadas++
					if chamadas == 1 {
						return uint64(252) << 8, c.ino, true
					}
					return uint64(8)<<8 | 1, c.ino, true
				}
			},
		},
		{
			nome: "cmdline alterada durante a espera",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				dormiu := false
				dormirOrig := v.dormir
				v.dormir = func(ctx context.Context, d time.Duration) error {
					if !dormiu {
						dormiu = true
						escrever(c.t, filepath.Join(c.proc, c.pid, "cmdline"), "/usr/local/bin/orq\x00tui\x00", 0o644)
					}
					return dormirOrig(ctx, d)
				}
				v.lerProcLocks = func() ([]byte, error) {
					if dormiu {
						return []byte(c.linhaValida() + "\n"), nil
					}
					return nil, nil
				}
			},
		},
		{
			nome: "fonte global indisponivel sem fdinfo",
			configurar: func(c *cenarioConfirmacao, v *verificadorDaemon) {
				v.lerProcLocks = func() ([]byte, error) {
					return nil, errors.New("falha ao ler /proc/locks")
				}
			},
		},
	}

	for _, tc := range casos {
		t.Run(tc.nome, func(t *testing.T) {
			c := novoCenarioConfirmacao(t)
			v := c.verificadorBase()
			tc.configurar(c, &v)

			err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
			exigirDaemonAlheio(t, err, c.sinais)
		})
	}
}

func TestConfirmarDaemonRespeitaPrazoECancelamentoSemSinalizar(t *testing.T) {
	t.Run("prazo esgotado mesmo com linha valida depois do prazo", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		v := c.verificadorBase()
		inicio := c.agora
		v.lerProcLocks = func() ([]byte, error) {
			// Só fica válida depois de estourar os 300 ms.
			if c.agora.Sub(inicio) > 300*time.Millisecond {
				return []byte(c.linhaValida() + "\n"), nil
			}
			return nil, nil
		}

		err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
		exigirDaemonAlheio(t, err, c.sinais)
		if decorrido := c.agora.Sub(inicio); decorrido != 300*time.Millisecond {
			t.Fatalf("decorrido = %s, quero 300ms", decorrido)
		}
	})

	t.Run("atraso no despertar alem de 300ms recusa mesmo com linha valida", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		v := c.verificadorBase()
		leituras := 0
		v.dormir = func(ctx context.Context, _ time.Duration) error {
			c.agora = c.agora.Add(301 * time.Millisecond)
			return ctx.Err()
		}
		v.lerProcLocks = func() ([]byte, error) {
			leituras++
			if leituras > 1 {
				return []byte(c.linhaValida() + "\n"), nil
			}
			return nil, nil
		}

		err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
		exigirDaemonAlheio(t, err, c.sinais)
		if leituras != 1 {
			t.Fatalf("leituras = %d, quero 1 (não deveria consultar após expirar)", leituras)
		}
	})

	t.Run("leitura positiva que termina apos 300ms recusa sem sinalizar", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		v := c.verificadorBase()
		v.lerProcLocks = func() ([]byte, error) {
			c.agora = c.agora.Add(301 * time.Millisecond)
			return []byte(c.linhaValida() + "\n"), nil
		}

		err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
		exigirDaemonAlheio(t, err, c.sinais)
	})

	t.Run("relogio real rejeita linha que so aparece depois do prazo", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		v := c.verificadorBase()
		v.espera = 80 * time.Millisecond
		v.passo = 20 * time.Millisecond
		v.agora = time.Now
		v.dormir = dormirContexto
		inicio := time.Now()
		v.lerProcLocks = func() ([]byte, error) {
			if time.Since(inicio) >= v.espera {
				return []byte(c.linhaValida() + "\n"), nil
			}
			return nil, nil
		}

		err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
		exigirDaemonAlheio(t, err, c.sinais)
	})

	t.Run("leitura positiva antes do limite autoriza o sinal", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		v := c.verificadorBase()
		v.lerProcLocks = func() ([]byte, error) {
			c.agora = c.agora.Add(299 * time.Millisecond)
			return []byte(c.linhaValida() + "\n"), nil
		}

		if err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v); err != nil {
			t.Fatalf("pararCom: %v", err)
		}
		if len(c.sinais) != 1 || c.sinais[0] != c.pidInt {
			t.Fatalf("sinais = %v, quero [%d]", c.sinais, c.pidInt)
		}
	})

	t.Run("cancelamento durante a espera nao sinaliza", func(t *testing.T) {
		c := novoCenarioConfirmacao(t)
		ctx, cancel := context.WithCancel(context.Background())
		v := c.verificadorBase()
		chamadas := 0
		v.dormir = func(ctx context.Context, d time.Duration) error {
			cancel()
			return ctx.Err()
		}
		v.lerProcLocks = func() ([]byte, error) {
			chamadas++
			if chamadas > 1 {
				return []byte(c.linhaValida() + "\n"), nil
			}
			return nil, nil
		}

		err := (Ambiente{Dir: c.dir}).pararCom(ctx, c.pid, time.Second, v)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("erro = %v, quero context.Canceled", err)
		}
		if len(c.sinais) != 0 {
			t.Fatalf("sinais enviados apos cancelamento: %v", c.sinais)
		}
	})
}

func TestConfirmarDaemonRecusaLinhasInvalidasEmAmbasAsFontes(t *testing.T) {
	linhasInvalidas := map[string]string{
		"outro pid":         "1: FLOCK  ADVISORY  WRITE 9999 fc:00:131 0 EOF",
		"outro dispositivo": "1: FLOCK  ADVISORY  WRITE 4242 08:01:131 0 EOF",
		"outro inode":       "1: FLOCK  ADVISORY  WRITE 4242 fc:00:132 0 EOF",
		"POSIX":             "1: POSIX  ADVISORY  WRITE 4242 fc:00:131 0 EOF",
	}

	for nome, linha := range linhasInvalidas {
		t.Run("fdinfo_"+nome, func(t *testing.T) {
			c := novoCenarioConfirmacao(t)
			escrever(t, filepath.Join(c.proc, c.pid, "fdinfo", "3"), "pos:\t0\nlock:\t"+linha+"\n", 0o644)
			v := c.verificadorBase()
			v.espera = 25 * time.Millisecond
			err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
			exigirDaemonAlheio(t, err, c.sinais)
		})
		t.Run("proc_locks_"+nome, func(t *testing.T) {
			c := novoCenarioConfirmacao(t)
			v := c.verificadorBase()
			v.espera = 25 * time.Millisecond
			v.lerProcLocks = func() ([]byte, error) {
				return []byte(linha + "\n"), nil
			}
			err := (Ambiente{Dir: c.dir}).pararCom(context.Background(), c.pid, time.Second, v)
			exigirDaemonAlheio(t, err, c.sinais)
		})
	}
}

func TestSeguraTravaRealNoKernel(t *testing.T) {
	dir := t.TempDir()
	arq := filepath.Join(dir, enriquecer.ArquivoTravaDaemon)
	f, err := os.OpenFile(arq, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	dev, ino, ok := statDevIno(arq)
	if !ok {
		t.Fatal("statDevIno falhou")
	}
	v := verificadorPadrao()
	pid := os.Getpid()
	if !v.seguraTrava(pid, dev, ino) {
		t.Errorf("seguraTrava(%d, %x, %d) = false para flock real", pid, dev, ino)
	}
	if v.seguraTrava(pid+1, dev, ino) {
		t.Errorf("seguraTrava aceitou pid indevido %s", strconv.Itoa(pid+1))
	}
}
