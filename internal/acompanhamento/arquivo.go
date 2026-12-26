package acompanhamento

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const limiteRelatorio = 2 << 20

// Abre cada componente relativo ao descritor anterior. Um rename concorrente
// não permite trocar o diretório já aberto por um link.
func lerSeguro(nome string) ([]byte, os.FileInfo, error) {
	caminho, err := filepath.Abs(nome)
	if err != nil {
		return nil, nil, err
	}
	fd, err := unix.Open("/", unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, nil, err
	}
	partes := strings.Split(strings.TrimPrefix(caminho, "/"), "/")
	for i, parte := range partes {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(partes)-1 {
			flags |= unix.O_DIRECTORY
		}
		prox, err := unix.Openat(fd, parte, flags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, nil, err
		}
		fd = prox
	}
	f := os.NewFile(uintptr(fd), caminho)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limiteRelatorio {
		return nil, nil, errors.New("relatório não regular ou maior que 2 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, limiteRelatorio+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(b)) != info.Size() {
		return nil, nil, errors.New("tamanho do relatório mudou durante a leitura")
	}
	return b, info, nil
}

var reSHARel = regexp.MustCompile(`(?i)\b[0-9a-f]{40}\b`)

func identidadeRelatorio(r PedidoValidacaoRelatorio, texto string) bool {
	rod := reRodadaRel.FindAllStringSubmatch(texto, -1)
	if len(rod) != 1 || rod[0][1] != strconv.Itoa(r.Rodada) || r.Ref < 1 || r.Projeto == "" {
		return false
	}
	papel := map[string]string{"implementacao": "implementa[cç][aã]o|executor", "revisao": "revis[aã]o|revisor", "planejamento": "planejamento|planejador"}[r.Papel]
	if papel == "" {
		return false
	}
	us := fmt.Sprintf(`(?i)\b%s(?:\s*#|/|\s+TG-)%d\b`, regexp.QuoteMeta(r.Projeto), r.Ref)
	return regexp.MustCompile(us).MatchString(texto) && regexp.MustCompile(`(?i)\b(?:`+papel+`)\b`).MatchString(texto)
}
