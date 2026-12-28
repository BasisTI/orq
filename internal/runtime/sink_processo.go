package runtime

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ObservadorHC é a fonte opcional de prova de consumo via estado real do terminal no
// Herdr Desktop (hc 0.1.23). *HerdrCore a implementa.
type ObservadorHC interface {
	CoreInfo(ctx context.Context) (InfoCore, error)
	ObterTerminal(ctx context.Context, addr string) (TerminalInfo, error)
}

// SinkProcesso entrega instruções reais a um processo filho (worker ou coordenador)
// conectado via stdin dedicado (PTY real com fallback para pipes), verificando que o processo
// pertence à instância autorizada e devolvendo evidência atribuível à operação e ao
// PID/instância final (B4 / A1 / A2).
type eventoAck struct {
	epoca uint64
	valor string
}

type SinkProcesso struct {
	cmd                     *exec.Cmd
	stdin                   io.WriteCloser
	stdinFile               *os.File
	ptyMaster               *os.File
	ptySlave                *os.File
	usaPTY                  bool
	ecoPTY                  bool
	usarBracketedPasteCodex bool
	writeMu                 sync.Mutex
	filtroSondagem          *filtroSondagemTTY
	stdinPai                *os.File
	stdinPaiEstado          *estadoTTY
	restaurarPaiMu          sync.Once
	wakeW                   *os.File
	fecharWakeMu            sync.Once
	bridgeWG                sync.WaitGroup
	ackCh                   chan eventoAck
	saidaCh                 chan struct{}
	usaAck                  bool
	prefixoAck              string
	timeoutAck              time.Duration
	instancia               string
	stdout                  io.Writer

	obs            ObservadorHC
	enderecoHC     string
	coreIDHC       string
	baselineHC     TerminalInfo
	obsAtivo       bool
	exigirOciosoHC bool
	fecharSlaveMu  sync.Once
	fecharMasterMu sync.Once
	descMu         sync.Mutex
	bytesFim       int
	bytesFimErr    error
	bytesFimOK     bool

	mu       sync.Mutex
	encerrad bool
	errFim   error

	outMu     sync.Mutex
	outSeq    uint64
	outEpoca  uint64
	coletando bool
	outPos    []byte
	saidaEOF  bool
}

// maxOutPosBytes limita o acumulador de saída pós-escrita durante a coleta ativa (Delta B4 R5).
const maxOutPosBytes = 64 * 1024

// OpcoesReceptorProcesso configura o bootstrap real de um worker ou coordenador sob receptor.
type OpcoesReceptorProcesso struct {
	InstanciaID        string
	VinculoInstanciaID int64
	DirEstado          string
	SocketPath         string
	Argv               []string
	Cwd                string
	Env                []string
	Stdin              io.Reader
	Stdout             io.Writer
	Stderr             io.Writer
	// PrefixoAck, quando não vazio, exige que o processo filho imprima uma linha com exatamente
	// "<PrefixoAck><chaveOperacao>" em stdout emitida ESTRITAMENTE após a escrita (protocolo).
	// Quando vazio, confirma entrega por prova atribuível pós-escrita: observador hc (quando
	// configurado) ou saída efetiva do processo filho após ler a instrução (modo agente real).
	PrefixoAck string
	TimeoutAck time.Duration
	// ObservadorHC e EnderecoHC, quando presentes, vinculam a prova ao terminal exato do hc
	// (core_id + address + pid + created_ms). ExigirOciosoHC (ativo nos workers de despacho)
	// exige estado vivo e OciosoComprovado() antes de liberar qualquer escrita ao filho (C5 R9).
	ObservadorHC   ObservadorHC
	EnderecoHC     string
	ExigirOciosoHC bool
	Ctx            context.Context
}

// IniciarSinkProcesso inicia o processo filho real e conecta a entrada exclusiva.
// No modo agente real (sem PrefixoAck) usa PTY real quando disponível (com fallback seguro
// para pipes monitorados); no modo protocolo usa pipes com leitura contínua de stdout.
func IniciarSinkProcesso(op OpcoesReceptorProcesso) (*SinkProcesso, error) {
	if len(op.Argv) == 0 {
		return nil, errors.New("comando do processo filho obrigatório")
	}
	timeoutAck := op.TimeoutAck
	if timeoutAck <= 0 {
		timeoutAck = 10 * time.Second
	}
	sp := &SinkProcesso{
		instancia:               op.InstanciaID,
		usaAck:                  op.PrefixoAck != "",
		prefixoAck:              op.PrefixoAck,
		timeoutAck:              timeoutAck,
		ackCh:                   make(chan eventoAck, 32),
		saidaCh:                 make(chan struct{}, 1),
		stdout:                  op.Stdout,
		exigirOciosoHC:          op.ExigirOciosoHC,
		usarBracketedPasteCodex: ehComandoCodex(op.Argv),
	}
	// Observador hc opcional: captura a identidade termal (core_id/pid/created_ms) antes do envio.
	if op.ObservadorHC != nil && strings.TrimSpace(op.EnderecoHC) != "" {
		ctx := op.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if info, err := op.ObservadorHC.CoreInfo(ctx); err == nil && strings.TrimSpace(info.CoreID) != "" {
			if term, err := op.ObservadorHC.ObterTerminal(ctx, strings.TrimSpace(op.EnderecoHC)); err == nil {
				sp.obs = op.ObservadorHC
				sp.enderecoHC = strings.TrimSpace(op.EnderecoHC)
				sp.coreIDHC = strings.TrimSpace(info.CoreID)
				sp.baselineHC = term
				sp.obsAtivo = true
			}
		}
	}

	var saida io.Reader
	if sp.usaAck {
		cmd := exec.Command(op.Argv[0], op.Argv[1:]...)
		if op.Cwd != "" {
			cmd.Dir = op.Cwd
		}
		if len(op.Env) > 0 {
			cmd.Env = append(os.Environ(), op.Env...)
		}
		stdinR, stdinW, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		stdoutR, stdoutW, err := os.Pipe()
		if err != nil {
			_ = stdinR.Close()
			_ = stdinW.Close()
			return nil, err
		}
		cmd.Stdin = stdinR
		cmd.Stdout = stdoutW
		if op.Stderr != nil {
			cmd.Stderr = op.Stderr
		}
		if err := cmd.Start(); err != nil {
			_ = stdinR.Close()
			_ = stdinW.Close()
			_ = stdoutR.Close()
			_ = stdoutW.Close()
			return nil, err
		}
		_ = stdinR.Close()
		_ = stdoutW.Close()
		sp.cmd = cmd
		sp.stdin = stdinW
		sp.stdinFile = stdinW
		saida = stdoutR
		go func() {
			defer stdoutR.Close()
			sp.lerLinhasAck(stdoutR)
		}()
	} else {
		// Modo agente real: tenta PTY real primeiro (essencial para agentes interativos).
		started := false
		var fPaiTTY *os.File
		if f, ok := op.Stdin.(*os.File); ok && ehTTY(f) {
			fPaiTTY = f
		}
		master, slave, errPTY := abrirPTY()
		if errPTY == nil {
			sp.usaPTY = true
			sp.ecoPTY = desativarEcoPTY(slave) != nil
			if fPaiTTY != nil {
				_ = copiarTamanhoPTY(fPaiTTY, slave)
				sp.filtroSondagem = novoFiltroSondagemTTY()
			}
			cmd := exec.Command(op.Argv[0], op.Argv[1:]...)
			if op.Cwd != "" {
				cmd.Dir = op.Cwd
			}
			if len(op.Env) > 0 {
				cmd.Env = append(os.Environ(), op.Env...)
			}
			cmd.Stdin = slave
			cmd.Stdout = slave
			cmd.Stderr = slave
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
			if err := cmd.Start(); err == nil {
				sp.cmd = cmd
				sp.ptyMaster = master
				sp.ptySlave = slave // mantido para FIONREAD; fechado em Fechar/cleanup
				saida = master
				started = true
				if fPaiTTY != nil {
					if stPai, errRaw := ativarRawTTY(fPaiTTY); errRaw == nil {
						sp.stdinPai = fPaiTTY
						sp.stdinPaiEstado = stPai
						if wakeR, wakeW, errPipe := os.Pipe(); errPipe == nil {
							sp.wakeW = wakeW
							sp.bridgeWG.Add(1)
							go sp.ponteSondagemPai(fPaiTTY, wakeR)
						} else {
							sp.restaurarTTYPai()
						}
					}
				}
			} else {
				_ = slave.Close()
				_ = master.Close()
				sp.usaPTY = false
				sp.filtroSondagem = nil
			}
		}
		if !started {
			// Fallback seguro quando não há PTY: pipes monitorados com leitura contínua.
			cmd := exec.Command(op.Argv[0], op.Argv[1:]...)
			if op.Cwd != "" {
				cmd.Dir = op.Cwd
			}
			if len(op.Env) > 0 {
				cmd.Env = append(os.Environ(), op.Env...)
			}
			stdinR, stdinW, err := os.Pipe()
			if err != nil {
				return nil, err
			}
			stdoutR, stdoutW, err := os.Pipe()
			if err != nil {
				_ = stdinR.Close()
				_ = stdinW.Close()
				return nil, err
			}
			cmd.Stdin = stdinR
			cmd.Stdout = stdoutW
			if op.Stderr != nil {
				cmd.Stderr = op.Stderr
			}
			if err := cmd.Start(); err != nil {
				_ = stdinR.Close()
				_ = stdinW.Close()
				_ = stdoutR.Close()
				_ = stdoutW.Close()
				return nil, err
			}
			_ = stdinR.Close()
			_ = stdoutW.Close()
			sp.cmd = cmd
			sp.stdin = stdinW
			sp.stdinFile = stdinW
			saida = stdoutR
		}
		go func() {
			if f, ok := saida.(*os.File); ok && !sp.usaPTY {
				defer f.Close()
			}
			sp.lerBruto(saida)
		}()
	}
	go func() {
		errW := sp.cmd.Wait()
		// R6/B4: captura o snapshot final de bytesNaoLidos ANTES de fechar o slave e fecha o
		// slave imediatamente para o leitor de ptyMaster drenar a saída e receber EOF/EIO.
		sp.snapshotFimECloseSlave()
		sp.mu.Lock()
		sp.encerrad = true
		sp.errFim = errW
		sp.mu.Unlock()
	}()
	return sp, nil
}

// snapshotFimECloseSlave registra a fila de entrada no instante do término do filho e fecha o
// slave do PTY (idempotente), liberando EOF/EIO no master sem depender de Fechar() (B4 R6).
func (s *SinkProcesso) snapshotFimECloseSlave() {
	s.pararPonteSondagem()
	s.descMu.Lock()
	defer s.descMu.Unlock()
	if !s.bytesFimOK {
		switch {
		case s.usaPTY:
			if s.ptySlave == nil {
				s.bytesFimErr = errors.New("slave PTY indisponível no término do processo filho")
			} else {
				s.bytesFim, s.bytesFimErr = bytesNaoLidosFD(s.ptySlave.Fd())
			}
		case s.stdinFile != nil:
			s.bytesFim, s.bytesFimErr = bytesNaoLidosFD(s.stdinFile.Fd())
		default:
			s.bytesFimErr = errors.New("entrada do processo filho não inspecionável no término")
		}
		s.bytesFimOK = true
	}
	if s.usaPTY {
		s.fecharSlaveMu.Do(func() {
			if s.ptySlave != nil {
				_ = s.ptySlave.Close()
			}
		})
	}
}

func (s *SinkProcesso) sinalizarSaida() {
	select {
	case s.saidaCh <- struct{}{}:
	default:
	}
}

func (s *SinkProcesso) processarSaida(b []byte) uint64 {
	if len(b) == 0 {
		return 0
	}
	s.outMu.Lock()
	s.outSeq++
	epoca := s.outEpoca
	if s.coletando && len(s.outPos) < maxOutPosBytes {
		restante := maxOutPosBytes - len(s.outPos)
		if len(b) > restante {
			b = b[:restante]
		}
		s.outPos = append(s.outPos, b...)
	}
	s.outMu.Unlock()
	s.sinalizarSaida()
	return epoca
}

// novaEpoca incrementa o contador monotônico de época de saída sob outMu e devolve a época
// corrente; eventos lidos antes dela têm época anterior e nunca confirmam a operação (B4).
func (s *SinkProcesso) novaEpoca() uint64 {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.outEpoca++
	s.outSeq++
	s.coletando = true
	s.outPos = nil
	return s.outEpoca
}

// encerrarEpoca desliga a coleta e libera o buffer de saída ao término da operação (Delta B4 R5).
func (s *SinkProcesso) encerrarEpoca() {
	s.outMu.Lock()
	s.coletando = false
	s.outPos = nil
	s.outMu.Unlock()
}

// bytesNaoLidos consulta o kernel (FIONREAD/TIOCINQ) sobre os bytes ainda não lidos na entrada
// do processo filho (slave do PTY ou pipe de stdin). Erro ou >0 impede confirmação direta (B4 R5).
func (s *SinkProcesso) bytesNaoLidos() (int, error) {
	s.descMu.Lock()
	defer s.descMu.Unlock()
	if s.bytesFimOK {
		return s.bytesFim, s.bytesFimErr
	}
	if s.usaPTY {
		if s.ptySlave == nil {
			return 0, errors.New("slave PTY indisponível para inspeção da entrada")
		}
		return bytesNaoLidosFD(s.ptySlave.Fd())
	}
	if s.stdinFile == nil {
		return 0, errors.New("entrada do processo filho não inspecionável")
	}
	return bytesNaoLidosFD(s.stdinFile.Fd())
}

func (s *SinkProcesso) finalizarSaida() {
	s.outMu.Lock()
	s.saidaEOF = true
	s.outMu.Unlock()
	s.sinalizarSaida()
}

// lerLinhasAck lê stdout linha a linha no modo protocolo, encaminha a saída e publica
// linhas com prefixo no canal de ACK.
func (s *SinkProcesso) lerLinhasAck(r io.Reader) {
	defer func() {
		close(s.ackCh)
		s.finalizarSaida()
	}()
	rd := bufio.NewReader(r)
	for {
		linha, err := rd.ReadString('\n')
		if len(linha) > 0 {
			if s.stdout != nil {
				_, _ = io.WriteString(s.stdout, linha)
			}
			epoca := s.processarSaida([]byte(linha))
			semNL := strings.TrimRight(linha, "\r\n")
			if strings.HasPrefix(semNL, s.prefixoAck) {
				val := strings.TrimPrefix(semNL, s.prefixoAck)
				select {
				case s.ackCh <- eventoAck{epoca: epoca, valor: val}:
				default:
				}
			}
		}
		if err != nil {
			return
		}
	}
}

// lerBruto lê continuamente a saída do processo filho (PTY ou pipe) em chunks brutos.
func (s *SinkProcesso) lerBruto(r io.Reader) {
	defer s.finalizarSaida()
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			if s.filtroSondagem != nil {
				// Registra sondagens pendentes ANTES de encaminhar ao TTY pai para
				// eliminar corrida com a resposta imediata do emulador (hc).
				s.filtroSondagem.ObservarSaidaFilho(chunk)
			}
			if s.stdout != nil {
				_, _ = s.stdout.Write(chunk)
			}
			s.processarSaida(chunk)
		}
		if err != nil {
			return
		}
	}
}

// ponteSondagemPai encaminha exclusivamente respostas de terminal correspondentes a sondagens
// pendentes emitidas pelo processo filho (ex.: OSC 7501, DECRQM, Kitty keyboard, OSC 11),
// descartando integralmente qualquer digitação livre ou Enter concorrente (C5 R8).
func (s *SinkProcesso) ponteSondagemPai(fPai, wakeR *os.File) {
	defer s.bridgeWG.Done()
	defer wakeR.Close()
	buf := make([]byte, 4096)
	for {
		pronto, encerrado, err := aguardarLeituraOuCancelar(int(fPai.Fd()), int(wakeR.Fd()))
		if encerrado || err != nil || !pronto {
			return
		}
		n, errR := syscall.Read(int(fPai.Fd()), buf)
		if n <= 0 || errR != nil {
			if errors.Is(errR, syscall.EINTR) || errors.Is(errR, syscall.EAGAIN) {
				continue
			}
			return
		}
		permitido := s.filtroSondagem.FiltrarEntradaPai(buf[:n])
		if len(permitido) == 0 {
			continue
		}
		s.writeMu.Lock()
		if s.ptyMaster != nil {
			_, _ = s.ptyMaster.Write(permitido)
		}
		s.writeMu.Unlock()
	}
}

func (s *SinkProcesso) restaurarTTYPai() {
	s.restaurarPaiMu.Do(func() {
		if s.stdinPai != nil && s.stdinPaiEstado != nil {
			_ = restaurarTTY(s.stdinPai, s.stdinPaiEstado)
		}
	})
}

func (s *SinkProcesso) pararPonteSondagem() {
	s.fecharWakeMu.Do(func() {
		if s.wakeW != nil {
			_ = s.wakeW.Close()
		}
	})
	s.bridgeWG.Wait()
	s.restaurarTTYPai()
}

// SincronizarTamanhoPTY propaga o tamanho atual da janela do TTY pai para o PTY interno
// (ex.: ao receber SIGWINCH no receptor).
func (s *SinkProcesso) SincronizarTamanhoPTY() {
	s.descMu.Lock()
	defer s.descMu.Unlock()
	if s.usaPTY && s.stdinPai != nil && s.ptyMaster != nil {
		_ = copiarTamanhoPTY(s.stdinPai, s.ptyMaster)
	}
}

// PID devolve o PID real do processo filho.
func (s *SinkProcesso) PID() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// BaselineHC devolve a identidade física do terminal capturada pelo observador hc no arranque
// do receptor (core_id, address, pid e created_ms do terminal), para prova ativa na sonda e entrega.
func (s *SinkProcesso) BaselineHC() (coreID, addr string, pid, createdMs int64, ok bool) {
	if s == nil || !s.obsAtivo {
		return "", "", 0, 0, false
	}
	return s.coreIDHC, s.enderecoHC, s.baselineHC.PID, s.baselineHC.CreatedMs, true
}

func (s *SinkProcesso) encerradoAgora() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.encerrad, s.errFim
}

func (s *SinkProcesso) seqSaida() uint64 {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	return s.outSeq
}

// drenarSaidaPreEnvio observa uma janela mínima antes da escrita e descarta/estabiliza toda a
// saída anterior; em seguida liga a coleta pós-escrita (marca d'água). Saída emitida antes da
// escrita nunca confirma uma operação futura (B4).
func (s *SinkProcesso) drenarSaidaPreEnvio(ctx context.Context) {
	const (
		janelaMin = 120 * time.Millisecond
		quiet     = 50 * time.Millisecond
		maxDreno  = 800 * time.Millisecond
	)
	inicio := time.Now()
	ultima := inicio
	for {
		seqAntes := s.seqSaida()
		t := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			goto fim
		case <-s.saidaCh:
			t.Stop()
		case <-t.C:
		}
		agora := time.Now()
		if s.seqSaida() != seqAntes {
			ultima = agora
		}
		if agora.Sub(inicio) >= maxDreno {
			break
		}
		if agora.Sub(inicio) >= janelaMin && agora.Sub(ultima) >= quiet {
			break
		}
	}
fim:
	s.novaEpoca()
}

// drenarAckPreEnvio descarta qualquer ACK já emitido antes da escrita (incluindo saída emitida
// imediatamente ao iniciar o filho), com janela mínima e período de silêncio (B4).
func (s *SinkProcesso) drenarAckPreEnvio(ctx context.Context) {
	const (
		janelaMin = 120 * time.Millisecond
		quiet     = 50 * time.Millisecond
		maxDreno  = 800 * time.Millisecond
	)
	inicio := time.Now()
	ultima := inicio
	for {
		t := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case _, ok := <-s.ackCh:
			t.Stop()
			if !ok {
				return
			}
			ultima = time.Now()
			continue
		case <-t.C:
		}
		agora := time.Now()
		if agora.Sub(inicio) >= maxDreno {
			return
		}
		if agora.Sub(inicio) >= janelaMin && agora.Sub(ultima) >= quiet {
			return
		}
	}
}

// observarHC consulta o terminal exato do observador (core_id + address + pid + created_ms).
// Divergência de identidade resulta em erro (ErrPreEnvio na checagem prévia).
func (s *SinkProcesso) observarHC(ctx context.Context) (TerminalInfo, bool, error) {
	if !s.obsAtivo || s.obs == nil {
		return TerminalInfo{}, false, nil
	}
	info, err := s.obs.CoreInfo(ctx)
	if err != nil {
		return TerminalInfo{}, false, nil
	}
	if s.coreIDHC != "" && strings.TrimSpace(info.CoreID) != "" && strings.TrimSpace(info.CoreID) != s.coreIDHC {
		return TerminalInfo{}, false, fmt.Errorf("%w: core_id do observador divergiu (esperado %s, atual %s)", ErrPreEnvio, s.coreIDHC, info.CoreID)
	}
	cur, err := s.obs.ObterTerminal(ctx, s.enderecoHC)
	if err != nil {
		return TerminalInfo{}, false, nil
	}
	if cur.PID != s.baselineHC.PID || cur.CreatedMs != s.baselineHC.CreatedMs {
		return cur, false, fmt.Errorf("%w: identidade do terminal %s divergiu (pid/created_ms mudaram)", ErrPreEnvio, s.enderecoHC)
	}
	return cur, true, nil
}

func (s *SinkProcesso) evidencia(instanciaID, chaveOperacao, prova string) string {
	return fmt.Sprintf("pid=%d:inst=%s:chave=%s:prova=%s", s.PID(), instanciaID, chaveOperacao, prova)
}

// provaDireta verifica consumo pós-escrita no processo filho: exige que a mensagem tenha sido
// efetivamente lida (FIONREAD/TIOCINQ == 0) e que haja saída efetiva posterior à escrita
// (ignorando eco puro do PTY, quando presente). Com observador hc ativo nunca confirma: a prova
// atribuível vem do observador (B4 R5).
func (s *SinkProcesso) provaDireta(linhaEnviada []byte) string {
	if s.usaAck || s.obsAtivo {
		return ""
	}
	s.outMu.Lock()
	if !s.coletando || len(s.outPos) == 0 {
		s.outMu.Unlock()
		return ""
	}
	conteudo := append([]byte(nil), s.outPos...)
	s.outMu.Unlock()
	if s.ecoPTY {
		conteudo = removerEco(conteudo, linhaEnviada)
	}
	if len(bytes.TrimSpace(conteudo)) == 0 {
		return ""
	}
	n, err := s.bytesNaoLidos()
	if err != nil || n != 0 {
		return ""
	}
	return "consumo_pos_escrita"
}

func removerEco(conteudo, linhaEnviada []byte) []byte {
	semNL := bytes.TrimRight(linhaEnviada, "\r\n")
	if len(semNL) == 0 {
		return conteudo
	}
	saida := append([]byte(nil), conteudo...)
	for {
		i := bytes.Index(saida, semNL)
		if i < 0 {
			break
		}
		saida = append(saida[:i], saida[i+len(semNL):]...)
	}
	return saida
}

const (
	bracketedPasteInicio = "\x1b[200~"
	bracketedPasteFim    = "\x1b[201~"
)

// ehComandoCodex identifica de forma estrita quando o processo filho direto é o binário `codex`
// (nunca `agy`, `claude` ou shells intermediários), para habilitar bracketed paste em PTY raw (C8 R14).
func ehComandoCodex(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	base := filepath.Base(strings.TrimSpace(argv[0]))
	return strings.EqualFold(base, "codex")
}

// formatarEntradaBracketedPasteCodex prepara o texto para entrega segura ao Codex em PTY raw:
//   - remove delimitadores de bracketed paste embutidos (\x1b[200~ / \x1b[201~) impedindo escape da colagem;
//   - normaliza CRLF/CR internos para LF (\n) e preserva texto multilinha sem quebras finais extras;
//   - remove ESC e caracteres de controle C0/DEL/C1 (preservando apenas \n e \t);
//   - encapsula o corpo em ESC[200~ … ESC[201~ seguido de um único CR (\r) externo na mesma escrita (sem sleep).
func formatarEntradaBracketedPasteCodex(texto string) string {
	s := strings.ReplaceAll(texto, bracketedPasteInicio, "")
	s = strings.ReplaceAll(s, bracketedPasteFim, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	corpo := strings.TrimRight(b.String(), "\n")
	return bracketedPasteInicio + corpo + bracketedPasteFim + "\r"
}

func (s *SinkProcesso) escreverLinha(texto string) ([]byte, error) {
	linha := texto
	terminador := "\n"
	usouBracketedPaste := false
	if s.usaPTY && s.ptySlave != nil {
		s.descMu.Lock()
		canon, errC := modoCanonicoPTY(s.ptySlave)
		s.descMu.Unlock()
		if errC == nil && !canon {
			if s.usarBracketedPasteCodex {
				// No Codex em PTY raw, texto+CR juntos ficam presos no editor como colagem;
				// ESC[200~ … ESC[201~ + CR externo na mesma escrita aciona o envio sem sleep (C8 R14).
				linha = formatarEntradaBracketedPasteCodex(texto)
				usouBracketedPaste = true
			} else {
				// Em modo raw (TUIs como agy), Enter é CR (\r).
				linha = strings.TrimRight(linha, "\r\n")
				terminador = "\r"
			}
		}
	}
	if !usouBracketedPaste && !strings.HasSuffix(linha, terminador) {
		linha += terminador
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var w io.Writer = s.stdin
	if s.usaPTY && s.ptyMaster != nil {
		w = s.ptyMaster
	}
	if w == nil {
		return nil, errors.New("entrada do processo filho indisponível")
	}
	if _, err := io.WriteString(w, linha); err != nil {
		return nil, err
	}
	return []byte(linha), nil
}

// EntregarAoAgente escreve a instrução ao processo filho vivo e retorna evidência atribuível
// ao PID e à instância final somente após prova pós-escrita (B4).
func (s *SinkProcesso) EntregarAoAgente(ctx context.Context, chaveOperacao, instanciaID, texto string) (string, error) {
	defer s.encerrarEpoca()
	if instanciaID != s.instancia {
		return "", fmt.Errorf("%w: instância divergente no sink (%s != %s)", ErrPreEnvio, instanciaID, s.instancia)
	}
	if encerrado, errF := s.encerradoAgora(); encerrado {
		return "", fmt.Errorf("%w: processo filho encerrado antes da escrita (%v)", ErrPreEnvio, errF)
	}

	// Observador hc opcional: valida identidade exata (e ociosidade comprovada em workers) ANTES da escrita.
	validarHCPreEnvio := func() (TerminalInfo, error) {
		cur, ativo, err := s.observarHC(ctx)
		if err != nil {
			return TerminalInfo{}, err
		}
		if s.obsAtivo && s.exigirOciosoHC {
			if !ativo {
				return TerminalInfo{}, fmt.Errorf("%w: %w: observador hc indisponível para comprovar ociosidade de %s antes da escrita", ErrPreEnvio, ErrOcupado, s.enderecoHC)
			}
			if cur.State != "live" || !cur.OciosoComprovado() {
				return TerminalInfo{}, fmt.Errorf("%w: %w: terminal %s não está vivo e comprovadamente ocioso antes da escrita (state=%s status=%q reported=%v)", ErrPreEnvio, ErrOcupado, s.enderecoHC, cur.State, cur.Status, cur.Reported)
			}
			return cur, nil
		}
		if ativo {
			return cur, nil
		}
		if s.obsAtivo {
			return s.baselineHC, nil
		}
		return TerminalInfo{}, nil
	}
	hcPre, err := validarHCPreEnvio()
	if err != nil {
		return "", err
	}

	if s.usaAck {
		s.drenarAckPreEnvio(ctx)
		if encerrado, errF := s.encerradoAgora(); encerrado {
			return "", fmt.Errorf("%w: processo filho encerrado antes da escrita (%v)", ErrPreEnvio, errF)
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("%w: %v", ErrEntregaIncerta, ctx.Err())
		}
		epocaAck := s.novaEpoca()
		if _, err := s.escreverLinha(texto); err != nil {
			if encerrado, _ := s.encerradoAgora(); encerrado {
				return "", fmt.Errorf("%w: falha ao escrever após encerramento do processo filho: %v", ErrPreEnvio, err)
			}
			return "", fmt.Errorf("%w: falha ao escrever no processo filho: %v", ErrEntregaIncerta, err)
		}
		timer := time.NewTimer(s.timeoutAck)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return "", fmt.Errorf("%w: %v", ErrEntregaIncerta, ctx.Err())
			case <-timer.C:
				return "", fmt.Errorf("%w: timeout aguardando confirmação exata do processo filho para %s", ErrEntregaIncerta, chaveOperacao)
			case ev, ok := <-s.ackCh:
				if !ok {
					return "", fmt.Errorf("%w: processo filho encerrou stdout sem confirmar %s", ErrEntregaIncerta, chaveOperacao)
				}
				if ev.epoca != epocaAck {
					continue // emitido antes da escrita (época anterior)
				}
				// B4: exige igualdade estrita com a chave da operação; rejeita vazio, "ok"
				// genérico, substring e qualquer linha emitida antes da escrita (drenada).
				if ev.valor != "" && ev.valor == chaveOperacao {
					return s.evidencia(instanciaID, chaveOperacao, "ack"), nil
				}
			}
		}
	}

	// Modo agente real / padrão: drena saída prévia, marca d'água e só confirma com prova
	// observada estritamente após a escrita.
	s.drenarSaidaPreEnvio(ctx)
	if encerrado, errF := s.encerradoAgora(); encerrado {
		return "", fmt.Errorf("%w: processo filho encerrado antes da escrita (%v)", ErrPreEnvio, errF)
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("%w: %v", ErrEntregaIncerta, ctx.Err())
	}
	// Revalida estado vivo e ociosidade comprovada imediatamente antes da escrita (após dreno),
	// fechando corrida entre a leitura inicial e o write efetivo no PTY (C5 R9).
	if s.obsAtivo && s.exigirOciosoHC {
		curPre, errPre := validarHCPreEnvio()
		if errPre != nil {
			return "", errPre
		}
		hcPre = curPre
	}
	linhaEnviada, err := s.escreverLinha(texto)
	if err != nil {
		if encerrado, _ := s.encerradoAgora(); encerrado {
			return "", fmt.Errorf("%w: falha ao escrever após encerramento do processo filho: %v", ErrPreEnvio, err)
		}
		return "", fmt.Errorf("%w: falha ao escrever no processo filho: %v", ErrEntregaIncerta, err)
	}
	timer := time.NewTimer(s.timeoutAck)
	defer timer.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	conferirProva := func() string {
		if s.obsAtivo {
			// Prioridade absoluta do observador hc: saída bruta isolada nunca confirma.
			cur, _, errObs := s.observarHC(ctx)
			if errObs != nil {
				return ""
			}
			// (a) observador hc: transição para working reportada ou incremento de turn
			// estritamente posteriores à escrita, no mesmo terminal exato.
			prova := ""
			if cur.Reported && cur.Status == "working" && !(hcPre.Reported && hcPre.Status == "working") {
				prova = "hc_working"
			} else if cur.Turn > hcPre.Turn {
				prova = "hc_turn"
			}
			if prova == "" {
				return ""
			}
			// Exige também fila de entrada drenada quando inspecionável.
			if n, err := s.bytesNaoLidos(); err != nil || n != 0 {
				return ""
			}
			return prova
		}
		return s.provaDireta(linhaEnviada)
	}

	for {
		if prova := conferirProva(); prova != "" {
			return s.evidencia(instanciaID, chaveOperacao, prova), nil
		}
		// Divergência de identidade observada após a escrita é sempre incerta (nunca
		// reenvio automático).
		if s.obsAtivo {
			if _, _, errObs := s.observarHC(ctx); errObs != nil {
				return "", fmt.Errorf("%w: %v", ErrEntregaIncerta, errObs)
			}
		}
		if encerrado, _ := s.encerradoAgora(); encerrado {
			s.outMu.Lock()
			eof := s.saidaEOF
			s.outMu.Unlock()
			if eof {
				// R6/B4: ptySlave já foi fechado no término do filho; avalia a prova final
				// (inclusive observador hc com snapshot final de FIONREAD) e conclui sem
				// esperar o restante do timeoutAck.
				if prova := conferirProva(); prova != "" {
					return s.evidencia(instanciaID, chaveOperacao, prova), nil
				}
				return "", fmt.Errorf("%w: processo filho encerrou sem prova atribuível para %s", ErrEntregaIncerta, chaveOperacao)
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: %v", ErrEntregaIncerta, ctx.Err())
		case <-timer.C:
			return "", fmt.Errorf("%w: timeout aguardando prova pós-escrita de consumo para %s", ErrEntregaIncerta, chaveOperacao)
		case <-s.saidaCh:
		case <-ticker.C:
		}
	}
}

// Fechar encerra a entrada do processo filho (stdin ou mestre/escravo do PTY),
// para a ponte de sondagens sem bloqueio e restaura o termios do TTY pai.
func (s *SinkProcesso) Fechar() error {
	s.pararPonteSondagem()
	if s.usaPTY && s.ptyMaster != nil {
		s.descMu.Lock()
		defer s.descMu.Unlock()
		s.fecharSlaveMu.Do(func() {
			if s.ptySlave != nil {
				_ = s.ptySlave.Close()
			}
		})
		var err error
		s.fecharMasterMu.Do(func() {
			s.writeMu.Lock()
			err = s.ptyMaster.Close()
			s.ptyMaster = nil
			s.writeMu.Unlock()
		})
		return err
	}
	if s.stdin != nil {
		s.descMu.Lock()
		defer s.descMu.Unlock()
		return s.stdin.Close()
	}
	return nil
}

// Aguardar espera o término do processo filho.
func (s *SinkProcesso) Aguardar() error {
	for {
		s.mu.Lock()
		done := s.encerrad
		err := s.errFim
		s.mu.Unlock()
		if done {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
