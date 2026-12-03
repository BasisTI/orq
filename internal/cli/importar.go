package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/credencial"
	"github.com/BasisTI/orq/internal/importar"
	"github.com/spf13/cobra"
)

func (a *App) importarCmd() *cobra.Command {
	var d central.DestinoImportacao
	var arquivoChave string
	cmd := &cobra.Command{
		Use:   "importar <central.db> (--sub <id> [--nome <nome>] | --usuario <id|nome>) --maquina <nome>",
		Short: "Importa o central.db do orq com SQLite para o Postgres de ORQ_DATABASE_URL",
		Long: `Leva coordenadores, ondas, US, dependências, MRs, pendências (com as opções e o histórico de
respostas), mensagens, o diário, specs (com a cópia lida) e links públicos de um central.db de
schema 13 para o PostgreSQL de ORQ_DATABASE_URL, atribuídos a um usuário e a uma máquina. O
central.db é só lido. Rodar de novo não duplica nada, não sobrescreve o que o servidor mudou e não
traz de volta o que ele removeu: só entra o que a origem ganhou desde então. Tudo numa transação:
se algum registro bater com dado criado no servidor por outro caminho (importar_conflito), nada é
gravado. Pare o orq daemon antigo antes, e importe antes de abrir o servidor ao uso.

Quem fica dono: --sub é o identificador do usuário no Keycloak (criado se ainda não entrou, com
--nome); --usuario escolhe um que já entrou na web, pelo identificador ou pelo nome.

--maquina é o nome da máquina em que as ondas rodam. A identidade dela é o maquina.id do diretório
de estado: sem --maquina-id, o de quem roda este comando (ORQ_STATE_DIR; criado se faltar). Rode na
própria máquina, ou aponte o maquina.id dela com --maquina-id.

Roteiro completo: docs/virada-cedagente.md.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(d.Maquina) == "" {
				return usoErr("passe --maquina <nome> da máquina em que as ondas rodam")
			}
			if (strings.TrimSpace(d.Sub) == "") == (strings.TrimSpace(d.Usuario) == "") {
				return usoErr("diga o dono do que se importa com --sub ou com --usuario (um dos dois)")
			}
			// A origem e a identidade vêm antes do banco: um caminho errado não pode deixar uma
			// migration para trás.
			dados, err := importar.Ler(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if arquivoChave != "" {
				if d.Chave, err = credencial.ChaveDoArquivo(arquivoChave); err != nil {
					return err
				}
				d.ChaveDeclarada, d.Hostname = true, d.Maquina
			} else {
				m, err := credencial.Maquina(a.Env)
				if err != nil {
					return err
				}
				d.Chave, d.Hostname = m.Chave, m.Hostname
				if dir, err := central.DirPadrao(a.Env); err == nil {
					arquivoChave = filepath.Join(dir, credencial.ArquivoMaquina)
				}
			}
			st, err := a.banco(cmd.Context())
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			rel, err := st.Importar(cmd.Context(), dados, d)
			if err != nil {
				return err
			}
			if rel.Aviso != "" {
				fmt.Fprintln(a.Err, "aviso: "+rel.Aviso)
			}
			host, _ := os.Hostname()
			return a.emit(rel, func(w io.Writer) error { return textoImportacao(w, rel, arquivoChave, host) })
		},
	}
	f := cmd.Flags()
	f.StringVar(&d.Sub, "sub", "", "identificador (sub) do dono no Keycloak; cria o usuário se ele ainda não entrou")
	f.StringVar(&d.Usuario, "usuario", "", "dono que já entrou na web, pelo identificador ou pelo nome")
	f.StringVar(&d.Nome, "nome", "", "nome legível do usuário criado pelo --sub")
	f.StringVar(&d.Maquina, "maquina", "", "nome da máquina em que as ondas rodam")
	f.StringVar(&arquivoChave, "maquina-id", "", "maquina.id daquela máquina (padrão: o do diretório de estado de quem roda)")
	return cmd
}

func textoImportacao(w io.Writer, rel central.RelatorioImportacao, arquivoChave, host string) error {
	criada := ""
	if rel.Maquina.Criada {
		criada = fmt.Sprintf(", registrada agora com a chave de %s (host %s)", arquivoChave, host)
	}
	if _, err := fmt.Fprintf(w, "dono: %s (%s)\nmáquina: %s%s\n", q(rel.Usuario.Nome), q(rel.Usuario.ID), q(rel.Maquina.Nome), criada); err != nil {
		return err
	}
	if rel.Total() == 0 {
		_, err := fmt.Fprintln(w, "nada novo a importar")
		return err
	}
	for _, t := range central.TabelasImportacao() {
		c := rel.Tabelas[t.Nome]
		if c.Importadas == 0 && c.JaImportadas == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "%-17s %5d importadas, %d já importadas\n", t.Nome, c.Importadas, c.JaImportadas); err != nil {
			return err
		}
	}
	return nil
}
