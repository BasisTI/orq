package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
	"github.com/BasisTI/orq/internal/upgrade"
	"github.com/spf13/cobra"
)

func (a *App) upgradeCmd() *cobra.Command {
	var ref, canal string
	cmd := &cobra.Command{
		Use:   "upgrade [--ref main] [--canal release|plugin|go]",
		Short: "Atualiza o orq do go install e o do plugin do Herdr, reinicia o daemon e confere as versões",
		Long: `Atualiza de uma vez os binários do orq desta máquina e o daemon:

ATENÇÃO, Central ainda em SQLite (central.db): o main usa PostgreSQL e não lê o central.db. A
passagem é a virada de docs/virada-cedagente.md (US #125), que importa o arquivo com
orq servidor importar. Fora dela, não atualize para o main: fique em
orq upgrade --ref ` + ultimoComSQLite + `.

  1. go install github.com/BasisTI/orq/cmd/orq@<ref>, quando existe um orq do go install que
     não é o mesmo arquivo que o do plugin;
  2. herdr plugin install BasisTI/orq --ref <ref> --yes, que refaz o bin/orq do plugin;
  3. atualiza o link estável do orq (<estado>/bin/orq) e sincroniza o link do PATH (~/.local/bin/orq
     ou links de instalações anteriores do plugin, inclusive layout numerado do Herdr);
  4. reinicia o daemon: pára o antigo (SIGTERM), espera a trava soltar e sobe o novo com os
     mesmos --tick e --intervalo-remoto e o mesmo ambiente. Se nenhum binário novo sobe, volta ao
     daemon anterior; um daemon parado é dito como falha;
  5. remove instalações antigas do plugin (github-installations/<id>/<n>-0) que nenhum processo
     vivo nem o binário do PATH estão usando;
  6. confere que todos os binários encontrados (PATH, go install, plugin) e o daemon em
     execução estão no mesmo commit, e diz qual ficou para trás e se ainda fala a API do orq
     servidor;
  7. lista os panes ` + "`orq tui`" + ` abertos com o binário antigo, que precisam ser fechados e abertos
     de novo (orq central abrir).

Uma falha no go install ou no plugin não interrompe a outra etapa nem deixa o daemon parado: o
comando sai com upgrade_incompleto (exit 4) dizendo o que ficou para trás. Rodar de novo só
repete o que falta. Não abre o banco nem reinicia o orq servidor (ORQ_SERVIDOR_URL): avisa quando
ele não respondeu ou está noutro commit; reinicie-o depois. Se a versão da API mudou, o daemon
novo não sobe contra o servidor antigo: reinicie o servidor e rode orq upgrade de novo. Não mexe no
servidor do Herdr.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := upgrade.ValidarCanal(canal); err != nil {
				return usoDe(err)
			}
			dir, err := central.DirPadrao(a.Env)
			if err != nil {
				return err
			}
			o := upgrade.Opcoes{Ref: ref, Canal: canal}
			if a.mode() == output.Text {
				o.Log = func(format string, args ...any) { fmt.Fprintf(a.Err, "orq upgrade: "+format+"\n", args...) }
			}
			r, err := upgrade.Executar(cmd.Context(), upgrade.Ambiente{Env: a.Env, Dir: dir}, o)
			if r == nil {
				return err
			}
			if eerr := a.emit(r, func(w io.Writer) error { return textoUpgrade(w, r) }); eerr != nil {
				return eerr
			}
			return err
		},
	}
	cmd.Flags().StringVar(&ref, "ref", upgrade.RefPadrao, "branch, tag ou commit do BasisTI/orq a instalar")
	cmd.Flags().StringVar(&canal, "canal", "", "canal explícito de atualização: release, plugin ou go")
	return cmd
}

func textoUpgrade(w io.Writer, r *upgrade.Resultado) error {
	p := func(format string, args ...any) { fmt.Fprintf(w, format+"\n", args...) }
	for _, e := range r.Etapas {
		p("%-6s %-10s %s", e.Estado, e.Nome, q(e.Detalhe))
	}
	if r.Referencia != "" {
		p("versão de referência: %s", r.Referencia)
		for _, b := range r.Depois {
			marca := "ok   "
			if b.Erro != "" || !upgrade.MesmoCommit(b.Commit, r.Referencia) {
				marca = "ATRAS"
			}
			quem := strings.Join(b.Rotulos, " + ")
			if b.PID != "" {
				quem += " pid " + b.PID
			}
			p("%s  %-22s %s  %s", marca, quem, q(b.Versao), q(b.Caminho))
		}
	}
	for _, av := range r.Avisos {
		p("aviso: %s", q(av))
	}
	if len(r.TUIs) > 0 {
		var pids []string
		for _, t := range r.TUIs {
			pids = append(pids, t.PID)
		}
		p("reabra os panes `orq tui` (pids %s): eles seguem com o binário antigo; feche e abra de novo, ou rode orq central abrir", strings.Join(pids, ", "))
	}
	if r.OK {
		p("tudo na mesma versão")
	}
	return nil
}
