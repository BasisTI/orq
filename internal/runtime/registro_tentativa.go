package runtime

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// RegistroTentativaReceptor é a âncora durável local (0600) que vincula de forma exclusiva
// e imutável um lançamento lógico (tentativa_id aleatório) ao receptor autorizado e à
// identidade física do terminal no herdr-core (US #180 P2).
type RegistroTentativaReceptor struct {
	Versao              int    `json:"versao"`
	TentativaID         string `json:"tentativa_id"`
	InstanciaReceptorID string `json:"instancia_receptor_id"`
	CoreID              string `json:"core_id"`
	OndaID              string `json:"onda_id,omitempty"`
	US                  string `json:"us,omitempty"`
	Papel               string `json:"papel,omitempty"`
	Rodada              string `json:"rodada,omitempty"`
	Agente              string `json:"agente"`
	Harness             string `json:"harness"`
	WorktreeDir         string `json:"worktree_dir,omitempty"`
	LancamentoIniciado  bool   `json:"lancamento_iniciado"`
	// Identidade física do terminal: preenchida uma única vez (write-once) sob trava.
	PaneID       string `json:"pane_id,omitempty"`
	PID          int64  `json:"pid,omitempty"`
	CreatedMs    int64  `json:"created_ms,omitempty"`
	CriadoEm     string `json:"criado_em"`
	AtualizadoEm string `json:"atualizado_em"`
}

// GerarTentativaUnicaID gera um identificador aleatório estável por lançamento lógico,
// evitando colisão mesmo entre duas Centrais descartáveis com os mesmos IDs numéricos.
func GerarTentativaUnicaID(despachoID int64, rodada, tentativa int) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("desp-%d-r%d-t%d-%s", despachoID, rodada, tentativa, hex.EncodeToString(b[:]))
}

func caminhoBaseTentativa(dirEstado, tentativaID string) (dir, arq, lock string, err error) {
	if strings.TrimSpace(dirEstado) == "" {
		return "", "", "", errors.New("dir_estado obrigatório para registro de tentativa")
	}
	tent := strings.TrimSpace(tentativaID)
	if tent == "" {
		return "", "", "", errors.New("tentativa_id obrigatório para registro de tentativa")
	}
	dir = filepath.Join(dirEstado, "receptores", "tentativas")
	sum := sha256.Sum256([]byte(tent))
	nome := hex.EncodeToString(sum[:16])
	return dir, filepath.Join(dir, nome+".json"), filepath.Join(dir, nome+".lock"), nil
}

func comTravaTentativa(dirEstado, tentativaID string, fn func(dir, arq string) error) error {
	dir, arq, lockPath, err := caminhoBaseTentativa(dirEstado, tentativaID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("abrir trava de tentativa: %w", err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("travar tentativa: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) }()
	return fn(dir, arq)
}

func fsyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	errSync := d.Sync()
	errClose := d.Close()
	if errSync != nil {
		return errSync
	}
	return errClose
}

func lerRegistroArquivo(arq string) (RegistroTentativaReceptor, error) {
	b, err := os.ReadFile(arq)
	if err != nil {
		return RegistroTentativaReceptor{}, err
	}
	var reg RegistroTentativaReceptor
	if err := json.Unmarshal(b, &reg); err != nil {
		return RegistroTentativaReceptor{}, fmt.Errorf("registro de tentativa corrompido: %w", err)
	}
	if reg.TentativaID == "" || reg.InstanciaReceptorID == "" || reg.CoreID == "" {
		return RegistroTentativaReceptor{}, errors.New("registro de tentativa incompleto")
	}
	return reg, nil
}

// ReservarLancamentoTentativa garante um único lançador sob trava estável por tentativa:
//   - Se ainda não existe registro, publica-o atomicamente SEM substituição (temp exclusivo +
//     fsync + os.Link + fsync do diretório) com LancamentoIniciado=true e devolve criadoPorMim=true.
//   - Se já existe registro, valida coerência com os dados imutáveis da tentativa e devolve
//     (existente, criadoPorMim=false, nil); em corrupção ou conflito retorna erro.
func ReservarLancamentoTentativa(dirEstado string, novo RegistroTentativaReceptor) (RegistroTentativaReceptor, bool, error) {
	novo.TentativaID = strings.TrimSpace(novo.TentativaID)
	novo.InstanciaReceptorID = strings.TrimSpace(novo.InstanciaReceptorID)
	novo.CoreID = strings.TrimSpace(novo.CoreID)
	if novo.TentativaID == "" || novo.InstanciaReceptorID == "" || novo.CoreID == "" {
		return RegistroTentativaReceptor{}, false, errors.New("tentativa_id, instancia_receptor_id e core_id são obrigatórios")
	}
	var out RegistroTentativaReceptor
	var criado bool
	err := comTravaTentativa(dirEstado, novo.TentativaID, func(dir, arq string) error {
		if ex, err := lerRegistroArquivo(arq); err == nil {
			if ex.TentativaID != novo.TentativaID || ex.CoreID != novo.CoreID || ex.InstanciaReceptorID != novo.InstanciaReceptorID {
				return fmt.Errorf("%w: registro durável da tentativa %s conflita com os dados informados", ErrInstanciaDiverge, novo.TentativaID)
			}
			out = ex
			criado = false
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		agora := time.Now().UTC().Format(time.RFC3339Nano)
		novo.Versao = 1
		novo.LancamentoIniciado = true
		novo.CriadoEm = agora
		novo.AtualizadoEm = agora
		b, err := json.MarshalIndent(novo, "", "  ")
		if err != nil {
			return err
		}
		tmpF, err := os.CreateTemp(dir, ".tent-*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmpF.Name()
		_ = os.Chmod(tmpPath, 0o600)
		if _, err := tmpF.Write(b); err != nil {
			_ = tmpF.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmpF.Sync(); err != nil {
			_ = tmpF.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmpF.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		// Publicação sem substituição: os.Link falha com EEXIST se já existir vencedor.
		if err := os.Link(tmpPath, arq); err != nil {
			_ = os.Remove(tmpPath)
			if errors.Is(err, os.ErrExist) {
				ex, rerr := lerRegistroArquivo(arq)
				if rerr != nil {
					return rerr
				}
				if ex.TentativaID != novo.TentativaID || ex.CoreID != novo.CoreID || ex.InstanciaReceptorID != novo.InstanciaReceptorID {
					return fmt.Errorf("%w: registro durável concorrente diverge da tentativa %s", ErrInstanciaDiverge, novo.TentativaID)
				}
				out = ex
				criado = false
				return nil
			}
			return err
		}
		_ = os.Remove(tmpPath)
		if err := fsyncDir(dir); err != nil {
			return err
		}
		out = novo
		criado = true
		return nil
	})
	return out, criado, err
}

// CompletarTerminalTentativa grava (write-once sob trava) a identidade física observada do
// terminal (pane_id, pid, created_ms). Repetição idêntica é aceita; qualquer divergência
// frente ao que já foi fixado retorna ErrInstanciaDiverge.
func CompletarTerminalTentativa(dirEstado, tentativaID, instanciaID, coreID, paneID string, pid, createdMs int64) (RegistroTentativaReceptor, error) {
	if strings.TrimSpace(paneID) == "" || pid <= 0 || createdMs <= 0 {
		return RegistroTentativaReceptor{}, errors.New("pane_id, pid e created_ms válidos são obrigatórios para completar registro")
	}
	var out RegistroTentativaReceptor
	err := comTravaTentativa(dirEstado, tentativaID, func(dir, arq string) error {
		ex, err := lerRegistroArquivo(arq)
		if err != nil {
			return err
		}
		if ex.TentativaID != strings.TrimSpace(tentativaID) ||
			ex.InstanciaReceptorID != strings.TrimSpace(instanciaID) ||
			ex.CoreID != strings.TrimSpace(coreID) {
			return fmt.Errorf("%w: tentativa/instância/core divergentes ao completar registro", ErrInstanciaDiverge)
		}
		if ex.PaneID != "" {
			if ex.PaneID != paneID || ex.PID != pid || ex.CreatedMs != createdMs {
				return fmt.Errorf("%w: identidade física do terminal já fixada (%s pid=%d created=%d) diverge de (%s pid=%d created=%d)",
					ErrInstanciaDiverge, ex.PaneID, ex.PID, ex.CreatedMs, paneID, pid, createdMs)
			}
			out = ex
			return nil
		}
		ex.PaneID = paneID
		ex.PID = pid
		ex.CreatedMs = createdMs
		ex.AtualizadoEm = time.Now().UTC().Format(time.RFC3339Nano)
		b, err := json.MarshalIndent(ex, "", "  ")
		if err != nil {
			return err
		}
		tmpF, err := os.CreateTemp(dir, ".tent-upd-*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmpF.Name()
		_ = os.Chmod(tmpPath, 0o600)
		if _, err := tmpF.Write(b); err != nil {
			_ = tmpF.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmpF.Sync(); err != nil {
			_ = tmpF.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmpF.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := os.Rename(tmpPath, arq); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := fsyncDir(dir); err != nil {
			return err
		}
		out = ex
		return nil
	})
	return out, err
}

// LerRegistroTentativa lê o registro durável da tentativa sob trava compartilhada/exclusiva.
// Retorna os.ErrNotExist se ainda não houve lançamento registrado para esta tentativa.
func LerRegistroTentativa(dirEstado, tentativaID string) (RegistroTentativaReceptor, error) {
	var out RegistroTentativaReceptor
	err := comTravaTentativa(dirEstado, tentativaID, func(_, arq string) error {
		var rerr error
		out, rerr = lerRegistroArquivo(arq)
		return rerr
	})
	return out, err
}
