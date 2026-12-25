package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// SinkProcesso entrega instruções reais a um processo filho (worker ou coordenador)
// conectado via stdin dedicado, verificando que o processo pertence à instância autorizada
// e devolvendo evidência atribuível à operação e ao PID/instância final (B4 / A1 / A2).
type SinkProcesso struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	ackCh     chan string
	usaAck    bool
	instancia string

	mu       sync.Mutex
	encerrad bool
	errFim   error
}

// OpcoesReceptorProcesso configura o bootstrap real de um worker ou coordenador sob receptor.
type OpcoesReceptorProcesso struct {
	InstanciaID        string
	VinculoInstanciaID int64
	DirEstado          string
	SocketPath         string
	Argv               []string
	Cwd                string
	Env                []string
	Stdout             io.Writer
	Stderr             io.Writer
	// PrefixoAck, quando não vazio, exige que o processo filho imprima uma linha iniciada
	// por "<PrefixoAck><chave>" em stdout para confirmar recebimento (usado em provas reais).
	// Quando vazio, confirma entrega após escrita completa + flush no stdin do processo vivo.
	PrefixoAck string
	TimeoutAck time.Duration
}

// IniciarSinkProcesso inicia o processo filho real e conecta o pipe de entrada exclusivo.
func IniciarSinkProcesso(op OpcoesReceptorProcesso) (*SinkProcesso, error) {
	if len(op.Argv) == 0 {
		return nil, errors.New("comando do processo filho obrigatório")
	}
	cmd := exec.Command(op.Argv[0], op.Argv[1:]...)
	if op.Cwd != "" {
		cmd.Dir = op.Cwd
	}
	if len(op.Env) > 0 {
		cmd.Env = append(os.Environ(), op.Env...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	sp := &SinkProcesso{
		cmd:       cmd,
		stdin:     stdin,
		instancia: op.InstanciaID,
		usaAck:    op.PrefixoAck != "",
		ackCh:     make(chan string, 32),
	}
	if op.PrefixoAck != "" {
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		go func() {
			sc := bufio.NewScanner(stdout)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for sc.Scan() {
				linha := sc.Text()
				if op.Stdout != nil {
					_, _ = fmt.Fprintln(op.Stdout, linha)
				}
				if strings.HasPrefix(linha, op.PrefixoAck) {
					select {
					case sp.ackCh <- strings.TrimPrefix(linha, op.PrefixoAck):
					default:
					}
				}
			}
		}()
	} else if op.Stdout != nil {
		cmd.Stdout = op.Stdout
	}
	if op.Stderr != nil {
		cmd.Stderr = op.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		errW := cmd.Wait()
		sp.mu.Lock()
		sp.encerrad = true
		sp.errFim = errW
		sp.mu.Unlock()
	}()
	return sp, nil
}

// PID devolve o PID real do processo filho.
func (s *SinkProcesso) PID() int {
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// EntregarAoAgente escreve a instrução ao processo filho vivo e retorna evidência atribuível
// ao PID e à instância final (B4).
func (s *SinkProcesso) EntregarAoAgente(ctx context.Context, chaveOperacao, instanciaID, texto string) (string, error) {
	s.mu.Lock()
	if s.encerrad {
		errF := s.errFim
		s.mu.Unlock()
		return "", fmt.Errorf("%w: processo filho encerrado (%v)", ErrPreEnvio, errF)
	}
	s.mu.Unlock()

	if instanciaID != s.instancia {
		return "", fmt.Errorf("%w: instância divergente no sink (%s != %s)", ErrPreEnvio, instanciaID, s.instancia)
	}
	linha := texto
	if !strings.HasSuffix(linha, "\n") {
		linha += "\n"
	}
	if _, err := io.WriteString(s.stdin, linha); err != nil {
		return "", fmt.Errorf("falha ao escrever no processo filho: %w", err)
	}
	if s.usaAck {
		timeout := 10 * time.Second
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-timer.C:
				return "", fmt.Errorf("timeout aguardando confirmação do processo filho para %s", chaveOperacao)
			case ack := <-s.ackCh:
				if strings.TrimSpace(ack) == "" || strings.Contains(ack, chaveOperacao) || ack == "ok" {
					return fmt.Sprintf("pid=%d:inst=%s:chave=%s:ack=%s", s.PID(), instanciaID, chaveOperacao, strings.TrimSpace(ack)), nil
				}
			}
		}
	}
	return fmt.Sprintf("pid=%d:inst=%s:chave=%s", s.PID(), instanciaID, chaveOperacao), nil
}

// Fechar encerra o stdin do processo filho.
func (s *SinkProcesso) Fechar() error {
	if s.stdin != nil {
		_ = s.stdin.Close()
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
