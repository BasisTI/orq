package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
)

// Daemon descreve o daemon em execução, lido da trava e de /proc; nil sem daemon. A versão sai
// de /proc/<pid>/exe, que continua apontando para o arquivo antigo depois que o go install ou o
// build do plugin o trocam.
func (a Ambiente) Daemon() *Binario {
	ativo, pid, err := enriquecer.DaemonAtivo(a.Dir)
	if err != nil || !ativo {
		return nil
	}
	b := &Binario{Rotulos: []string{RotuloDaemon}, PID: pid, Caminho: filepath.Join("/proc", pid, "exe")}
	if alvo, err := os.Readlink(b.Caminho); err == nil {
		b.real = alvo
	}
	return b
}

// argsDoDaemon lê do processo o --tick e o --intervalo-remoto com que ele sobe, para o novo
// daemon repetir.
func argsDoDaemon(pid string) []string {
	b, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	if err != nil {
		return nil
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	var out []string
	for i := 1; i < len(args); i++ {
		for _, flag := range []string{"--tick", "--intervalo-remoto"} {
			var v string
			switch {
			case args[i] == flag && i+1 < len(args):
				v = args[i+1]
				i++
			case strings.HasPrefix(args[i], flag+"="):
				v = strings.TrimPrefix(args[i], flag+"=")
			default:
				continue
			}
			if _, err := time.ParseDuration(v); err == nil {
				out = append(out, flag, v)
			}
		}
	}
	return out
}

const (
	esperaConfirmacaoDaemon = 300 * time.Millisecond
	passoConfirmacaoDaemon  = 25 * time.Millisecond
	blocoLeituraProcLocks   = 64 * 1024
)

// verificadorDaemon reúne as fontes de leitura e o sinalizador de confirmarDaemon/parar,
// permitindo exercitar a janela de leitura e as recusas de forma determinística em teste.
type verificadorDaemon struct {
	procRaiz     string
	espera       time.Duration
	passo        time.Duration
	agora        func() time.Time
	dormir       func(context.Context, time.Duration) error
	daemonAtivo  func(dir string) (bool, string, error)
	statArquivo  func(caminho string) (dev uint64, ino uint64, ok bool)
	lerProcLocks func() ([]byte, error)
	sinalizar    func(pid int) error
}

func verificadorPadrao() verificadorDaemon {
	return verificadorDaemon{
		procRaiz: "/proc",
		espera:   esperaConfirmacaoDaemon,
		passo:    passoConfirmacaoDaemon,
		agora:    time.Now,
		dormir:   dormirContexto,
		daemonAtivo: func(dir string) (bool, string, error) {
			return enriquecer.DaemonAtivo(dir)
		},
		statArquivo: statDevIno,
		lerProcLocks: func() ([]byte, error) {
			return lerArquivoEmBlocos("/proc/locks", blocoLeituraProcLocks)
		},
		sinalizar: enviarSIGTERM,
	}
}

func (v verificadorDaemon) comPadroes() verificadorDaemon {
	p := verificadorPadrao()
	if v.procRaiz == "" {
		v.procRaiz = p.procRaiz
	}
	if v.espera == 0 {
		v.espera = p.espera
	}
	if v.passo == 0 {
		v.passo = p.passo
	}
	if v.agora == nil {
		v.agora = p.agora
	}
	if v.dormir == nil {
		v.dormir = p.dormir
	}
	if v.daemonAtivo == nil {
		v.daemonAtivo = p.daemonAtivo
	}
	if v.statArquivo == nil {
		v.statArquivo = p.statArquivo
	}
	if v.lerProcLocks == nil {
		procLocks := filepath.Join(v.procRaiz, "locks")
		v.lerProcLocks = func() ([]byte, error) {
			return lerArquivoEmBlocos(procLocks, blocoLeituraProcLocks)
		}
	}
	if v.sinalizar == nil {
		v.sinalizar = p.sinalizar
	}
	return v
}

func dormirContexto(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func statDevIno(caminho string) (uint64, uint64, bool) {
	st, err := os.Stat(caminho)
	if err != nil {
		return 0, 0, false
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return uint64(sys.Dev), sys.Ino, true
}

func enviarSIGTERM(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGTERM)
}

// lerArquivoEmBlocos lê um pseudo-arquivo (como /proc/locks, cujo tamanho reportado é 0) com
// blocos grandes até EOF. Reduz a quantidade de syscalls read() sobre seq_file em comparação com
// os.ReadFile (que começa em 512 bytes), mantendo a leitura completa mesmo além de tamBloco.
func lerArquivoEmBlocos(caminho string, tamBloco int) ([]byte, error) {
	f, err := os.Open(caminho)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if tamBloco <= 0 {
		tamBloco = blocoLeituraProcLocks
	}
	var out []byte
	buf := make([]byte, tamBloco)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// confirmarDaemon confere que o pid da trava é o daemon do orq deste diretório de estado, antes
// de qualquer sinal: processo do mesmo usuário, executável chamado orq, `daemon` como
// subcomando, ORQ_STATE_DIR (quando definido) igual ao alvo e dono da flock de daemon.lock
// segundo /proc/<pid>/fdinfo ou /proc/locks. Na dúvida, recusa: um pid reaproveitado ou um
// arquivo de trava adulterado não pode levar um SIGTERM a outro programa.
func (a Ambiente) confirmarDaemon(pid string) error {
	return a.confirmarDaemonCom(context.Background(), pid, verificadorPadrao())
}

func recusaDaemonAlheio(dir, pid, motivo string) error {
	return &output.Error{
		Code:     "daemon_alheio",
		Cause:    fmt.Sprintf("o pid %q da trava de %s não é o daemon do orq deste diretório de estado: %s", pid, dir, motivo),
		Recovery: "nada foi sinalizado; confira com `ps` quem é esse processo e, se o daemon do orq morreu, apague o daemon.lock órfão e rode `orq upgrade` de novo",
		Exit:     output.ExitConflict,
	}
}

func (a Ambiente) confirmarDaemonCom(ctx context.Context, pid string, v verificadorDaemon) error {
	v = v.comPadroes()
	return a.confirmarDaemonAte(ctx, pid, v, v.agora().Add(v.espera))
}

func (a Ambiente) confirmarDaemonAte(ctx context.Context, pid string, v verificadorDaemon, prazo time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	v = v.comPadroes()
	recusa := func(motivo string) error {
		return recusaDaemonAlheio(a.Dir, pid, motivo)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 1 {
		return recusa("pid inválido")
	}
	arquivo := filepath.Join(a.Dir, enriquecer.ArquivoTravaDaemon)
	var (
		refDev uint64
		refIno uint64
		temRef bool
	)
	for tentativa := 0; ; tentativa++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if tentativa > 0 && !v.agora().Before(prazo) {
			return recusa("ele não é o dono da flock de " + enriquecer.ArquivoTravaDaemon)
		}
		if err := v.conferirIdentidade(a.Dir, pid, recusa); err != nil {
			return err
		}
		if ativo, dono, err := v.daemonAtivo(a.Dir); err != nil || !ativo || dono != pid {
			return recusa("a trava não aponta para ele")
		}
		dev, ino, ok := v.statArquivo(arquivo)
		if !ok {
			return recusa("ele não é o dono da flock de " + enriquecer.ArquivoTravaDaemon)
		}
		if !temRef {
			refDev, refIno, temRef = dev, ino, true
		} else if dev != refDev || ino != refIno {
			return recusa("a trava " + enriquecer.ArquivoTravaDaemon + " foi substituída durante a confirmação")
		}
		if v.seguraTrava(n, dev, ino) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if v.agora().After(prazo) {
				return recusa("ele não é o dono da flock de " + enriquecer.ArquivoTravaDaemon)
			}
			return nil
		}
		restante := prazo.Sub(v.agora())
		if restante <= 0 {
			return recusa("ele não é o dono da flock de " + enriquecer.ArquivoTravaDaemon)
		}
		esperar := v.passo
		if esperar > restante {
			esperar = restante
		}
		if err := v.dormir(ctx, esperar); err != nil {
			return err
		}
	}
}

func (v verificadorDaemon) conferirIdentidade(dir, pid string, recusa func(string) error) error {
	raiz := filepath.Join(v.procRaiz, pid)
	st, err := os.Stat(raiz)
	if err != nil {
		return recusa("o processo não existe")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != os.Getuid() {
		return recusa("pertence a outro usuário")
	}
	exe, err := os.Readlink(filepath.Join(raiz, "exe"))
	if err != nil {
		return recusa("não consegui ler o executável")
	}
	if nome := filepath.Base(strings.TrimSuffix(exe, " (deleted)")); !strings.HasPrefix(nome, "orq") {
		return recusa("o executável é " + exe)
	}
	b, err := os.ReadFile(filepath.Join(raiz, "cmdline"))
	if err != nil {
		return recusa("não consegui ler a linha de comando")
	}
	args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	if len(args) < 2 || args[1] != "daemon" {
		return recusa("a linha de comando não é `orq daemon`")
	}
	for _, kv := range ambienteDoProcessoEm(v.procRaiz, pid) {
		if val, ok := strings.CutPrefix(kv, "ORQ_STATE_DIR="); ok && filepath.Clean(val) != filepath.Clean(dir) {
			return recusa("ele usa o diretório de estado " + val)
		}
	}
	return nil
}

// ConfirmarDaemon é confirmarDaemon para quem só quer saber se o pid da trava de dir é o daemon
// do orq daquele diretório (o orq plugin doctor, antes de ler o ambiente dele). Não manda sinal.
func ConfirmarDaemon(dir, pid string) error { return Ambiente{Dir: dir}.confirmarDaemon(pid) }

// seguraTrava diz se o pid é o dono de uma flock sobre (dev, ino), consultando primeiro os
// descritores do próprio processo em /proc/<pid>/fdinfo e, se não houver prova positiva ali,
// recorrendo à lista global /proc/locks.
func (v verificadorDaemon) seguraTrava(pid int, dev, ino uint64) bool {
	if v.seguraTravaFDInfo(pid, dev, ino) {
		return true
	}
	return v.seguraTravaProcLocks(pid, dev, ino)
}

func (v verificadorDaemon) seguraTravaFDInfo(pid int, dev, ino uint64) bool {
	dir := filepath.Join(v.procRaiz, strconv.Itoa(pid), "fdinfo")
	entradas, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, ent := range entradas {
		b, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			if resto, ok := strings.CutPrefix(l, "lock:"); ok && travaNaLinha(resto, pid, dev, ino) {
				return true
			}
		}
	}
	return false
}

func (v verificadorDaemon) seguraTravaProcLocks(pid int, dev, ino uint64) bool {
	b, err := v.lerProcLocks()
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if travaNaLinha(l, pid, dev, ino) {
			return true
		}
	}
	return false
}

// ambienteDoProcesso lê o ambiente de um processo; nil quando não dá.
func ambienteDoProcesso(pid string) []string {
	return ambienteDoProcessoEm("/proc", pid)
}

func ambienteDoProcessoEm(procRaiz, pid string) []string {
	b, err := os.ReadFile(filepath.Join(procRaiz, pid, "environ"))
	if err != nil || len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
}

// copiarExecutavel guarda uma cópia do binário do daemon antigo, para subir de novo o que
// estava rodando se nenhum dos novos subir.
func copiarExecutavel(origem, destino string) error {
	if err := os.MkdirAll(filepath.Dir(destino), 0o700); err != nil {
		return err
	}
	in, err := os.Open(origem)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destino, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Parar manda SIGTERM ao daemon e espera a trava soltar. Não usa SIGKILL: o daemon limpa os
// tokens de sidebar ao sair, e se ele não sai o upgrade o deixa rodando.
func (a Ambiente) parar(ctx context.Context, pid string, espera time.Duration) error {
	return a.pararCom(ctx, pid, espera, verificadorPadrao())
}

func (a Ambiente) pararCom(ctx context.Context, pid string, espera time.Duration, v verificadorDaemon) error {
	if ctx == nil {
		ctx = context.Background()
	}
	v = v.comPadroes()
	if err := ctx.Err(); err != nil {
		return err
	}
	prazo := v.agora().Add(v.espera)
	if err := a.confirmarDaemonAte(ctx, pid, v, prazo); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.agora().After(prazo) {
		return recusaDaemonAlheio(a.Dir, pid, "ele não é o dono da flock de "+enriquecer.ArquivoTravaDaemon)
	}
	n, _ := strconv.Atoi(pid)
	if err := v.sinalizar(n); err != nil {
		return fmt.Errorf("SIGTERM ao pid %d: %w", n, err)
	}
	limite := time.NewTimer(espera)
	defer limite.Stop()
	tique := time.NewTicker(50 * time.Millisecond)
	defer tique.Stop()
	for {
		if ativo, _, _ := v.daemonAtivo(a.Dir); !ativo {
			return nil
		}
		select {
		case <-tique.C:
		case <-limite.C:
			return fmt.Errorf("o daemon (pid %d) não soltou a trava em %s", n, espera)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// subir roda `<bin> daemon --detach` com o ambiente e os argumentos dados. Devolve o pid.
func (a Ambiente) subir(ctx context.Context, bin string, env []string, args []string) (string, error) {
	argv := append([]string{"daemon", "--detach", "--output", "json"}, args...)
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out, err := rodarEm(ctx, "", append(env, "ORQ_STATE_DIR="+a.Dir), bin, argv...)
	if err != nil {
		return "", fmt.Errorf("%s daemon --detach: %w: %s", bin, err, causaDe(out))
	}
	var r struct{ Estado, PID string }
	if err := json.NewDecoder(bytes.NewReader([]byte(out))).Decode(&r); err != nil || r.PID == "" {
		return "", fmt.Errorf("%s daemon --detach: resposta inesperada %s", bin, resumo(out))
	}
	return r.PID, nil
}

// causaDe tira da saída o `cause` do envelope de erro do filho (JSON), quando há; senão resume.
func causaDe(out string) string {
	var e struct{ Error struct{ Cause string } }
	if json.Unmarshal([]byte(out), &e) == nil && e.Error.Cause != "" {
		return resumo(e.Error.Cause)
	}
	return resumo(out)
}

func resumo(s string) string {
	t := strings.Join(strings.Fields(s), " ")
	if r := []rune(t); len(r) > 300 {
		t = string(r[:300]) + "…"
	}
	if t == "" {
		return "sem saída"
	}
	return t
}

// travaNaLinha diz se uma linha de /proc/locks é a flock do pid sobre o arquivo de dispositivo
// dev (st_dev) e inode ino: "1: FLOCK  ADVISORY  WRITE 12345 fc:00:131 0 EOF". Compara
// major:minor (em hexadecimal) e inode, porque o mesmo inode existe em outros sistemas de arquivos.
func travaNaLinha(l string, pid int, dev, ino uint64) bool {
	f := strings.Fields(l)
	if len(f) < 6 || f[1] != "FLOCK" || f[4] != strconv.Itoa(pid) {
		return false
	}
	partes := strings.Split(f[5], ":")
	if len(partes) != 3 {
		return false
	}
	maior, err1 := strconv.ParseUint(partes[0], 16, 64)
	menor, err2 := strconv.ParseUint(partes[1], 16, 64)
	if err1 != nil || err2 != nil || partes[2] != strconv.FormatUint(ino, 10) {
		return false
	}
	// st_dev no Linux: major em dev[8..19] e dev[32..], minor em dev[0..7] e dev[12..31].
	dmaior := (dev>>8)&0xfff | (dev>>32)&^uint64(0xfff)
	dmenor := dev&0xff | (dev>>12)&^uint64(0xff)
	return maior == dmaior && menor == dmenor
}
