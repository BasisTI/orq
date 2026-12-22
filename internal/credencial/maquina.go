package credencial

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

// ArquivoMaquina guarda no diretório de estado a chave que identifica esta máquina na Central. Não
// é segredo; apagá-la faz o orq registrar uma máquina nova.
const ArquivoMaquina = "maquina.id"

const bytesChave = 16

// Maquina é esta máquina: a chave do diretório de estado, criada na primeira vez, e o hostname.
func Maquina(env func(string) string) (central.MaquinaLocal, error) {
	falha := func(causa string) (central.MaquinaLocal, error) {
		return central.MaquinaLocal{}, &output.Error{Code: "estado_indisponivel", Cause: "sem a identidade desta máquina: " + causa,
			Recovery: "confira o diretório de estado (ORQ_STATE_DIR); apagar o " + ArquivoMaquina + " dele registra uma máquina nova", Exit: output.ExitUnexpected}
	}
	dir, err := central.DirPadrao(env)
	if err != nil {
		return central.MaquinaLocal{}, err
	}
	caminho := filepath.Join(dir, ArquivoMaquina)
	b, err := os.ReadFile(caminho)
	if errors.Is(err, fs.ErrNotExist) {
		if err := criarChave(dir, caminho); err != nil {
			return falha(err.Error())
		}
		b, err = os.ReadFile(caminho)
	}
	if err != nil {
		return falha(err.Error())
	}
	chave, ok := chaveDe(b)
	if !ok {
		return falha(caminho + " não traz uma chave de máquina")
	}
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	return central.MaquinaLocal{Chave: chave, Hostname: host}, nil
}

// MaquinaSomenteLeitura lê a chave da máquina de maquina.id quando ela já existe, sem criar
// diretório nem arquivo. Quando maquina.id não existe, devolve ok=false sem erro.
func MaquinaSomenteLeitura(env func(string) string) (central.MaquinaLocal, bool, error) {
	dir, err := central.DirPadrao(env)
	if err != nil {
		return central.MaquinaLocal{}, false, err
	}
	caminho := filepath.Join(dir, ArquivoMaquina)
	b, err := os.ReadFile(caminho)
	if errors.Is(err, fs.ErrNotExist) {
		return central.MaquinaLocal{}, false, nil
	}
	if err != nil {
		return central.MaquinaLocal{}, false, &output.Error{
			Code: "estado_indisponivel", Cause: "não li " + caminho + ": " + err.Error(),
			Recovery: "confira as permissões de " + caminho, Exit: output.ExitUnexpected,
		}
	}
	chave, ok := chaveDe(b)
	if !ok {
		return central.MaquinaLocal{}, false, &output.Error{
			Code: "estado_indisponivel", Cause: caminho + " não traz uma chave de máquina",
			Recovery: "confira o diretório de estado (ORQ_STATE_DIR)", Exit: output.ExitUnexpected,
		}
	}
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	return central.MaquinaLocal{Chave: chave, Hostname: host}, true, nil
}

func chaveDe(b []byte) (string, bool) {
	chave := strings.TrimSpace(string(b))
	x, err := hex.DecodeString(chave)
	return chave, err == nil && len(x) == bytesChave
}

// ChaveDoArquivo lê a chave de um maquina.id que já existe, sem criá-lo.
func ChaveDoArquivo(caminho string) (string, error) {
	b, err := os.ReadFile(caminho)
	if err != nil {
		return "", &output.Error{Code: "estado_indisponivel", Cause: "não li " + caminho + ": " + err.Error(), Recovery: "aponte o " + ArquivoMaquina + " do diretório de estado da máquina", Exit: output.ExitUsage}
	}
	chave, ok := chaveDe(b)
	if !ok {
		return "", &output.Error{Code: "estado_indisponivel", Cause: caminho + " não traz uma chave de máquina", Recovery: "aponte o " + ArquivoMaquina + " do diretório de estado da máquina", Exit: output.ExitUsage}
	}
	return chave, nil
}

// criarChave grava uma chave nova sem substituir a de outro processo que chegou antes: o link é
// atômico e falha se o arquivo já existe.
func criarChave(dir, caminho string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b := make([]byte, bytesChave)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ArquivoMaquina+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(hex.EncodeToString(b) + "\n")
	if errFechar := f.Close(); err == nil {
		err = errFechar
	}
	if err != nil {
		return err
	}
	if err := os.Link(f.Name(), caminho); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}
