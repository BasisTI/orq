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
func lerSeguro(raiz, nome string) ([]byte, os.FileInfo, error) {
	caminho, err := filepath.Abs(nome)
	if err != nil {
		return nil, nil, err
	}
	if raiz == "" {
		raiz = "/"
	}
	relativa, err := filepath.Rel(raiz, caminho)
	if err != nil || !filepath.IsLocal(relativa) {
		return nil, nil, errors.New("arquivo fora da raiz")
	}
	fd, err := unix.Open(raiz, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return nil, nil, err
	}
	partes := strings.Split(relativa, "/")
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

var (
	reSHARel = regexp.MustCompile(`(?im)^[ \t*-]*sha(?:[ \t]+(?:do[ \t]+)?head)?\**[ \t]*:[ \t]*[*` + "\x60" + `]*([a-f0-9]{40})\b`)
	reSecao  = regexp.MustCompile(`(?m)^#{2,}[ \t]+`)
	rePapel  = regexp.MustCompile(`(?im)^[ \t*-]*papel\**[ \t]*:[ \t*]*([^\s*]+)`)
)

func cabecalhoRelatorio(texto string) string {
	if loc := reSecao.FindStringIndex(texto); loc != nil {
		return texto[:loc[0]]
	}
	return texto
}

func identidadeRelatorio(r PedidoValidacaoRelatorio, texto string) bool {
	texto = cabecalhoRelatorio(texto)
	rod := reRodadaRel.FindAllStringSubmatch(texto, -1)
	if len(rod) != 1 || rod[0][1] != strconv.Itoa(r.Rodada) || r.Ref < 1 || r.Projeto == "" {
		return false
	}
	papel := map[string]string{"implementacao": "implementa[cç][aã]o|executor", "revisao": "revis[aã]o|revisor", "planejamento": "planejamento|planejador"}[r.Papel]
	if papel == "" {
		return false
	}
	proj := regexp.QuoteMeta(r.Projeto)
	us := fmt.Sprintf(`(?i)\b%s(?:\s*#|/|\s+TG-)%d\b`, proj, r.Ref)
	separado := regexp.MustCompile(`(?im)^[ \t*-]*projeto\**[ \t]*:[ \t*]*`+proj+`\b`).MatchString(texto) && regexp.MustCompile(fmt.Sprintf(`(?i)\bTG-%d\b`, r.Ref)).MatchString(texto)
	if !separado && !regexp.MustCompile(us).MatchString(texto) {
		return false
	}
	if m := rePapel.FindStringSubmatch(texto); m != nil {
		texto = m[1]
	}
	return regexp.MustCompile(`(?i)\b(?:` + papel + `)\b`).MatchString(texto)
}
