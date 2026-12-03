package limpeza

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/enriquecer"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/refs"
)

// O que a limpeza removeu não volta, e o recursos.json que faria o daemon olhar a US de novo some
// junto. Por isso os eventos são gravados na máquina antes de irem ao servidor e só saem de lá
// quando ele confirma. Cada lote leva um identificador, e o servidor grava um lote uma vez só: a
// resposta perdida se resolve repetindo.

// pastaEventos, na raiz de trabalho, guarda os lotes ainda sem confirmação. Fica fora das pastas
// que a limpeza apaga.
const pastaEventos = ".eventos-pendentes"

// lote são os eventos de um registro: de uma US ou de uma onda.
type lote struct {
	Coord   *central.Coordenador    `json:"coord,omitempty"`
	US      *refs.US                `json:"us,omitempty"`
	Onda    int64                   `json:"onda,omitempty"`
	Eventos []central.EventoExterno `json:"eventos"`
}

func (l *Limpador) dirEventos() string { return filepath.Join(l.Raizes.Trabalho, pastaEventos) }

// prepararEntrega confere, antes de remover qualquer coisa, que há onde guardar os eventos.
func (l *Limpador) prepararEntrega() error {
	err := os.MkdirAll(l.dirEventos(), 0o700)
	if err == nil {
		var f *os.File
		if f, err = os.CreateTemp(l.dirEventos(), ".prova-*"); err == nil {
			_ = f.Close()
			err = os.Remove(f.Name())
		}
	}
	if err != nil {
		return erroLimpeza("eventos_sem_destino", fmt.Sprintf("não consigo gravar em %s, onde os eventos da limpeza esperam a confirmação do servidor: %v", l.dirEventos(), err),
			"corrija a permissão ou o espaço em ORQ_TRABALHO_DIR; nada foi removido", output.ExitUnexpected)
	}
	return nil
}

// entregarAntes é o começo de toda limpeza que age: há onde guardar os eventos, e o que uma
// anterior removeu e o servidor não confirmou vai primeiro.
func (l *Limpador) entregarAntes(ctx context.Context) error {
	if err := l.prepararEntrega(); err != nil {
		return err
	}
	avisos, err := l.Entregar(ctx)
	for _, v := range avisos {
		if l.Avisar != nil {
			l.Avisar(v)
		}
	}
	return err
}

// registrar guarda o lote e o envia. Se o envio falhar, o lote fica para o Entregar seguinte.
func (l *Limpador) registrar(ctx context.Context, b lote) error {
	if len(b.Eventos) == 0 {
		return nil
	}
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return err
	}
	id := hex.EncodeToString(r[:])
	for i := range b.Eventos {
		b.Eventos[i].Lote = id
	}
	// O nome começa pela hora: a entrega segue a ordem em que as coisas aconteceram.
	caminho := filepath.Join(l.dirEventos(), fmt.Sprintf("%020d-%s.json", time.Now().UnixNano(), id))
	guardado := guardarLote(caminho, b)
	if err := l.enviar(ctx, b); err != nil {
		if guardado != nil {
			return errors.Join(err, fmt.Errorf("e não guardei os eventos para repetir: %w", guardado))
		}
		e := *output.AsError(err)
		e.Recovery = "os eventos ficaram guardados em " + caminho + " e o daemon, ou o próximo orq limpar, os envia sem duplicar; " + e.Recovery
		return &e
	}
	if guardado == nil {
		return removerLote(caminho)
	}
	return nil
}

func (l *Limpador) enviar(ctx context.Context, b lote) error {
	if b.US != nil {
		return l.St.RegistrarExternos(ctx, b.Coord, *b.US, b.Eventos)
	}
	return l.St.RegistrarExternosOnda(ctx, b.Onda, b.Eventos)
}

// Entregar envia os lotes que ficaram sem confirmação. Com o servidor fora do alcance ou por
// atualizar, para e devolve o erro. Um lote que o servidor recusa de vez (a US ou a onda não
// existe nele) é posto de lado, com a extensão .recusado, e os demais seguem; avisos diz o que não
// foi entregue.
func (l *Limpador) Entregar(ctx context.Context) (avisos []string, err error) {
	entradas, err := os.ReadDir(l.dirEventos())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var nomes []string
	for _, e := range entradas {
		if n := e.Name(); !strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".json") {
			nomes = append(nomes, n)
		}
	}
	sort.Strings(nomes)
	for _, n := range nomes {
		caminho := filepath.Join(l.dirEventos(), n)
		dados, err := os.ReadFile(caminho)
		if errors.Is(err, fs.ErrNotExist) {
			continue // outro processo entregou
		}
		if err != nil {
			return avisos, err
		}
		var b lote
		if err := json.Unmarshal(dados, &b); err != nil || len(b.Eventos) == 0 {
			avisos = append(avisos, fmt.Sprintf("%s ilegível, posto de lado", caminho))
			_ = os.Rename(caminho, caminho+".recusado")
			continue
		}
		err = l.enviar(ctx, b)
		switch {
		case err == nil:
			if err := removerLote(caminho); err != nil {
				return avisos, err
			}
		case ctx.Err() != nil:
			return avisos, ctx.Err()
		case enriquecer.Passageiro(err) || output.AsError(err).Code == "cliente_desatualizado":
			return avisos, err
		case output.AsError(err).Exit == output.ExitUsage || output.AsError(err).Exit == output.ExitNotFound || output.AsError(err).Code == central.CodigoSomenteComunicacao:
			avisos = append(avisos, fmt.Sprintf("o servidor recusou os eventos de %s, postos de lado: %v", caminho, err))
			_ = os.Rename(caminho, caminho+".recusado")
		default:
			avisos = append(avisos, fmt.Sprintf("eventos de %s ainda sem registro: %v", caminho, err))
		}
	}
	return avisos, nil
}

// guardarLote grava o arquivo de uma vez (temporário, sync e rename).
func guardarLote(caminho string, b lote) error {
	dados, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(caminho), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(caminho), ".lote-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(dados)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), caminho)
}

func removerLote(caminho string) error {
	if err := os.Remove(caminho); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
