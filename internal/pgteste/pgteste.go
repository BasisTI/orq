// Package pgteste dá aos testes um PostgreSQL de verdade. Com ORQ_TEST_DATABASE_URL (o serviço do
// CI, ou um servidor seu), usa o servidor indicado; sem ela, sobe um container temporário na
// primeira vez que um teste pede um banco, uma vez por binário de teste, e o remove no fim.
//
// Cada Novo é um esquema próprio e vazio, apagado no fim do teste: os testes não se enxergam, nem
// disputam a trava de escrita uns dos outros.
//
// Variáveis, lidas antes de qualquer TestMain mexer no ambiente:
//
//	ORQ_TEST_DATABASE_URL   servidor já no ar (o usuário precisa poder criar esquemas)
//	ORQ_TEST_POSTGRES_IMAGE imagem do container (padrão postgres:17-alpine)
//	ORQ_TEST_DOCKER_LABELS  rótulos a mais no container, "chave=valor,chave=valor"
//
// Só os testes importam este pacote.
package pgteste

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// imagemPadrao é a do serviço do CI (.github/workflows/ci.yml).
const imagemPadrao = "postgres:17-alpine"

// vidaMaxima é quanto o container dura mesmo que o processo de teste morra sem removê-lo
// (estouro do -timeout, kill): ele se encerra sozinho e o --rm o apaga.
const vidaMaxima = 30 * time.Minute

var (
	// Capturados no início do processo: o semdaemon troca HOME e tira as ORQ_* antes dos testes,
	// e o cliente do docker precisa do ambiente original.
	ambienteOriginal = os.Environ()
	urlExterna       = os.Getenv("ORQ_TEST_DATABASE_URL")
	imagem           = os.Getenv("ORQ_TEST_POSTGRES_IMAGE")
	rotulos          = os.Getenv("ORQ_TEST_DOCKER_LABELS")

	subir     sync.Once
	base      string
	falha     error
	container string
)

// Main roda a suíte e remove o container que ela tiver subido. Use no TestMain:
//
//	os.Exit(pgteste.Main(m.Run))
func Main(rodar func() int) int {
	defer Encerrar()
	return rodar()
}

// Encerrar remove o container que este processo subiu, se subiu.
func Encerrar() {
	if container == "" {
		return
	}
	if _, err := docker(time.Minute, "rm", "-f", "-v", container); err != nil {
		fmt.Fprintf(os.Stderr, "pgteste: não removi o container %s: %v\n", container, err)
		return
	}
	container = ""
}

// Novo devolve a URL de um esquema novo e vazio, apagado no fim do teste. Chame antes de
// registrar o Cleanup que para um processo que use o banco: os Cleanup rodam do último ao
// primeiro, e o processo tem de parar antes de o esquema sumir.
func Novo(t testing.TB) string {
	t.Helper()
	subir.Do(func() { base, falha = servidor() })
	if falha != nil {
		t.Fatalf("pgteste: sem Postgres para os testes: %v", falha)
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	esquema := "t_" + hex.EncodeToString(b)
	if err := executar(base, "CREATE SCHEMA "+esquema); err != nil {
		t.Fatalf("pgteste: criar o esquema: %v", err)
	}
	t.Cleanup(func() {
		if err := executar(base, "SET lock_timeout = 5000; DROP SCHEMA "+esquema+" CASCADE"); err != nil {
			t.Logf("pgteste: o esquema %s ficou para trás: %v", esquema, err)
		}
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("pgteste: URL do servidor: %v", err)
	}
	q := u.Query()
	q.Set("search_path", esquema)
	u.RawQuery = q.Encode()
	return u.String()
}

func executar(u, sql string) error {
	ctx, cancelar := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelar()
	c, err := pgx.Connect(ctx, u)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	_, err = c.Exec(ctx, sql)
	return err
}

// servidor devolve a URL do Postgres dos testes, subindo o container se preciso.
func servidor() (string, error) {
	if urlExterna != "" {
		if !strings.HasPrefix(urlExterna, "postgres://") && !strings.HasPrefix(urlExterna, "postgresql://") {
			return "", fmt.Errorf("ORQ_TEST_DATABASE_URL precisa ser uma URL postgres://")
		}
		return urlExterna, esperar(urlExterna)
	}
	img := imagem
	if img == "" {
		img = imagemPadrao
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	nome := fmt.Sprintf("orq-teste-pg-%d-%s", os.Getpid(), hex.EncodeToString(b))
	args := []string{"run", "-d", "--rm", "--name", nome, "--label", "orq.teste=postgres"}
	for _, r := range strings.Split(rotulos, ",") {
		if r = strings.TrimSpace(r); r != "" {
			args = append(args, "--label", r)
		}
	}
	args = append(args,
		"-e", "POSTGRES_USER=orq", "-e", "POSTGRES_PASSWORD=orq", "-e", "POSTGRES_DB=orq",
		"-p", "127.0.0.1::5432",
		// tmpfs: nada vai a disco e a imagem não cria volume anônimo.
		"--tmpfs", "/var/lib/postgresql/data",
		"--entrypoint", "timeout", img, fmt.Sprint(int(vidaMaxima.Seconds())),
		"docker-entrypoint.sh", "postgres", "-c", "fsync=off", "-c", "max_connections=300")
	// A primeira execução pode precisar baixar a imagem.
	if _, err := docker(5*time.Minute, args...); err != nil {
		return "", fmt.Errorf("subir o container (instale o docker ou defina ORQ_TEST_DATABASE_URL): %w", err)
	}
	container = nome
	porta, err := docker(30*time.Second, "port", nome, "5432/tcp")
	if err != nil {
		return "", err
	}
	endereco, _, _ := strings.Cut(porta, "\n")
	u := "postgres://orq:orq@" + strings.TrimSpace(endereco) + "/orq?sslmode=disable"
	return u, esperar(u)
}

// esperar tenta conectar até o servidor aceitar. No container, o servidor provisório da
// inicialização só escuta no socket Unix: uma conexão TCP aceita é a do servidor definitivo.
func esperar(u string) error {
	limite := time.Now().Add(90 * time.Second)
	for {
		err := executar(u, "SELECT 1")
		if err == nil {
			return nil
		}
		if time.Now().After(limite) {
			return fmt.Errorf("o Postgres não aceitou conexões em 90 s: %w", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func docker(prazo time.Duration, args ...string) (string, error) {
	ctx, cancelar := context.WithTimeout(context.Background(), prazo)
	defer cancelar()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = ambienteOriginal
	var saida, erro bytes.Buffer
	cmd.Stdout, cmd.Stderr = &saida, &erro
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(erro.String()))
	}
	return strings.TrimSpace(saida.String()), nil
}
