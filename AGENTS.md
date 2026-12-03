# orq

CLI e servidor da Central de US do orquestrador multiagente. Go, cobra, PostgreSQL (`github.com/jackc/pgx/v5`, sem cgo). Desenho: projeto `orq` no Taiga (https://agile.basis.com.br/project/orq).

## Build e testes

```bash
go build ./cmd/orq
go vet ./...
go test -race ./...
gofmt -l .        # tem de sair vazio
```

Os testes precisam de Postgres: sem `ORQ_TEST_DATABASE_URL`, o `internal/pgteste` sobe um container temporário (`postgres:17-alpine`, Docker) por binário de teste e o remove no fim; `ORQ_TEST_DOCKER_LABELS="chave=valor,…"` põe rótulos nele. Cada teste ganha um esquema próprio.

O CI (`.github/workflows/ci.yml`) roda os três no job `unit`, com o Postgres como serviço, e não instala Node. O job `frontend` refaz o build do CSS e falha se `internal/web/estatico/` não bate, e roda `npm run contraste`. O teste de concorrência (`internal/cli`) sobe o próprio binário de teste como segundo processo; `go test -short` o pula.

**Node só para quem edita o frontend da web** (`internal/web/tmpl/` ou `internal/web/frontend/input.css`): Node 24 (`internal/web/frontend/.nvmrc`; o determinismo do build só foi provado nele). Rode `scripts/build-frontend.sh` e commite `internal/web/estatico/`. `go build`, `go install` e `scripts/build-plugin.sh` seguem sem Node.

## Layout

- `cmd/orq`: `main`.
- `internal/cli`: comandos cobra e saída em texto.
- `internal/central`: store PostgreSQL, migrations embutidas (`migrations/NNNN_*.sql`, versão em `banco_meta`) e regras (status, onda, próxima US, pendências), mais o cache dos enriquecedores (`cache.go`).
- `internal/pgteste`: o Postgres dos testes (só `_test.go` importam). O pacote que abre banco chama `pgteste.Main` no `TestMain`, e o teste usa `pgteste.Novo(t)` antes de registrar o Cleanup que para um daemon.
- `orq servidor` (`internal/cli/servidor.go`, `internal/web/unificado.go`): a Central, a página pública e a API num endereço só, apenas no loopback até haver login (#56). Só ele abre o banco (`App.banco`); CLI, daemon e TUI usam a API (`App.store`, `ORQ_SERVIDOR_URL`).
- `internal/api`: a interface `api.Central` (o que CLI, daemon, TUI, limpeza e pendências pedem à Central; `*central.Store` e `*api.Cliente` a implementam), o RPC em JSON dela (`servidor.go`, `cliente.go`, `metodos.go`) e a espera longa das ações do daemon (`central/acoes.go`, `enriquecer/canal.go`). Método novo entra na interface, na tabela `metodos` (diga se escreve) e no cliente; argumento e resultado precisam ir e voltar por JSON (há teste que confere). Mudou assinatura ou sentido, inclusive campo novo num tipo que cruza a API (o servidor recusa campo desconhecido): suba `api.Versao`. Regra nova fica na store, nunca no cliente.
- `internal/apiteste`: um `orq servidor` dentro do processo de teste (só `_test.go` importam). Chame-o antes de registrar o Cleanup que para um daemon.
- `internal/enriquecer`: consultas ao Herdr, às forjas e ao Taiga (com as credenciais da máquina), tokens de sidebar, cliente do socket do Herdr e o laço do `orq daemon`, que envia o resultado pela API e não abre o banco.
- `internal/tui`: o `orq tui` (bubbletea v2 + lipgloss v2, de `charm.land`). Não volte ao bubbletea v1: o `init` dele consulta o fundo do terminal (OSC 11) em todo processo, e qualquer comando `orq` num tty que não responde esperava 5 s. `tela.go` desenha a partir do snapshot, sem terminal, e é o que os testes conferem (texto, estilos, OSC 8); `modelo.go` é o laço, o teclado e o mouse.
- `internal/limpeza`: `recursos.json` da US, `orq limpar` (panes, worktree, branches, pastas, Docker por rótulo) e a limpeza automática do daemon (`auto.go`). Plano e execução usam os mesmos itens: o `--dry-run` é o plano sem executar.
- `internal/pendencias`: o arquivo de pendência (`arquivo.go`), a importação do daemon e de `orq pend importar` (`importar.go`) e o `Avisador` que avisa o coordenador (`avisador.go`, com a implementação do Herdr e a nula). O daemon o chama pelo campo `Pendencias`, como a limpeza, para `enriquecer` não importá-lo.
- Spec na Central (US #60): `internal/central/spec_cache.go` (cache por (spec, SHA) e a leitura que a web usa), `spec_links.go` (resolução dos links relativos, compartilhada pelo daemon e pela web), `internal/enriquecer/spec_leitura.go` (leitura pela API da forja: allowlist, limites, blobs) e `specs_leitura.go` (o ciclo do daemon), `internal/web/spec.go` e `tmpl/spec.html` (página e abas; `RenderizarSpec` em `render.go`).
- Specs (US #59): `internal/central/spec.go` (registro, estado derivado, conferência em cache, `AbrirValidacao`), `internal/enriquecer/spec.go` (árvore da pasta e compare pela forja, `ConferirSpec`) e `specs.go` (o ciclo do daemon), `internal/cli/spec.go`. Estrutura de documentação: cada US tem `docs/specs/<épico>/tg-<ref>-<nome-curto>/` com `spec.md`, `plano.md` e `decisoes.md` (uma seção por entrada: Data, Origem, Decisão, Fala; a aprovação traz o SHA aprovado); o planejador grava nessa pasta, a MR é só da spec, o coordenador a registra (`orq spec registrar`) e abre a pendência `validacao`, e só mescla com `orq spec conferir` dizendo "pode mesclar". A conferência compara o conteúdo da pasta registrada (nunca o compare de três pontos da forja) e só aceita mudança em `<pasta>/decisoes.md`; arquivo de fora da pasta é outro sinal. Skills de spec e do orquestrador gravam nessa pasta; o `AGENTS.md` dos outros projetos muda na reorganização de cada um.
- Link público da spec (US #61): `internal/central/spec_link.go` (código, hash, `GerarLink`/`RevogarLink`/`ListarLinks`, `SpecPorHash`, `MarcarAcesso`, `SpecPublica`, `EstadoPublico`), `internal/web/publico.go` e `tmpl/publico.html` (o servidor do socket `--web-publico`, que só conhece `web.FontePublica`), `internal/cli/spec.go` (`orq spec link`). O código do link é segredo: só o hash vai ao banco, e nunca ao diário nem ao log.
- `internal/web`: a web do `orq servidor` (pendências, Central, specs): socket Unix ou loopback, `html/template`, markdown pelo goldmark sem `WithUnsafe`. Escreve só pela `Store` (`ResponderPendencia`). `estatico/` (CSS, htmx, fontes, imagens) é gerado por `scripts/build-frontend.sh` a partir de `frontend/` e embutido por `//go:embed estatico`; a CSP não aceita `<script>` nem `style=` inline. Spec em `docs/central-web-v2.md`.
- `internal/herdrcfg`: edição do `config.toml` do Herdr para `orq plugin configurar|desconfigurar` (lexer que preserva o texto, backup, `herdr config check` e restauração).
- `herdr-plugin.toml` e `scripts/build-plugin.sh`: o plugin do Herdr e o build dele.
- `internal/hora`: a formatação de data e hora para quem lê (`DD/MM/YYYY HH:MM`, fuso `America/Sao_Paulo` explícito, `time/tzdata` embutido). Web, TUI e CLI em texto passam por ele; o estado e o JSON seguem em RFC 3339 UTC.
- `internal/herdrfalso`: herdr falso dos testes de `orq central abrir` (árvore de splits em JSON, regras do Herdr 0.9.3) e dos avisos (`agent get`/`agent prompt`, com o status do agente em cada pane). Os testes o compilam uma vez (`go build`; `falsotest` monta um por teste); não entra no binário `orq`.
- `internal/upgrade`: o `orq upgrade` (go install, plugin, reinício do daemon e conferência de versões). Não abre o banco; o `version` de cada binário traz o commit e o `schema`.
- `internal/semdaemon`: rede de segurança dos testes (só `_test.go` importam). O `TestMain` de pacote que sobe daemon chama `semdaemon.Main(m)`: raiz de `TMPDIR` própria e, no fim, falha a suíte (nomeando o teste) e encerra qualquer `orq daemon` vivo sob ela. Teste que sobe daemon, direta ou indiretamente, o para no `t.Cleanup`.
- `internal/refs`: parse de `projeto/312`, `TG-312`, `TG-312#P2` e URL de MR.
- `internal/output`: envelope de erro `{"error":{"code","cause","recovery"}}` e códigos de saída.
- `docs/snapshot.md`: contrato do `orq snapshot`.

## Convenções

- Mensagens, docs e códigos de erro em português; saída JSON fora de terminal, texto num terminal (`--output` força).
- Toda escrita no banco é uma transação curta (`Store.escrever`: toma o advisory lock de escrita do esquema, `lock_timeout` de 15 s) e grava o seu evento no diário na mesma transação; toda leitura é uma transação `REPEATABLE READ` só de leitura (`Store.ler`). As consultas usam `?`, que o pacote converte para `$n`. A exceção é o que não é estado da Central: cache, suspensão, tokens publicados e a conferência das specs (`spec_conferencia`) dos enriquecedores. A mudança de estado de uma MR é estado e gera `mr.estado`.
- Ferramenta externa (`herdr`, `glab`, `gh`, `taiga`, `git`, `docker`) é chamada por caminho absoluto (`enriquecer.Ferramentas`), nunca pelo PATH, e só para ler — as exceções são o `orq central abrir` (workspace e panes da Central), o foco de pane (`herdr agent focus`), o `orq limpar` e a limpeza do daemon (fechar pane, `git worktree remove`, `branch -D`, `push --delete`, `docker rm|rmi|network rm|volume rm` por id listado e rotulado; nunca `prune`) e o daemon, que escreve no Herdr apenas os tokens `orq` (pane) e `orq_mrs` (workspace), com `--source orq`, e o aviso de pendência (`herdr agent prompt` ao pane do coordenador, só com ele `idle` ou `done`). Também escrevem no Herdr, só no pane do coordenador registrado em `orq coord`, o `orq onda criar|adicionar|encerrar` e a conferência do daemon (`internal/enriquecer/nomepane.go`): `herdr pane rename` e `herdr agent rename` com o nome da onda aberta mais recente. No Herdr o token é por nome, não por fonte: registre em `token_publicado` só depois de um `report-metadata` bem-sucedido, e limpe só se o Herdr ainda mostra o último valor do orq. Valor de outro produtor (ex. `mrs_prontas` da skill manual) não é adotado, sobrescrito nem limpo. Falha de subprocesso vira `Erro` no cache; não derruba o processo.
- As migrations rodam numa transação só, sob a mesma trava de escrita. Quem confere se uma tabela existe depois de esperar a trava consulta `pg_catalog` (o `to_regclass` responde pelo cache do backend).
- Texto no Postgres: as colunas usam `COLLATE "C"` (a ordem é a dos bytes) e não aceitam NUL nem UTF-8 inválido; o que vem de ferramenta externa ou da forja passa por `textoGuardavel`. Erro e saída nunca repetem a senha da URL (`central.Descrever`).
- O TUI não pode cair por falha de subprocesso ou de leitura: erro vai para a linha de status. Texto de agente passa por `limpar` antes de chegar ao terminal.
- O plugin roda com o ambiente do servidor do Herdr (PATH mínimo): comandos do manifesto chamam `$HERDR_PLUGIN_ROOT/bin/orq` e `$HERDR_BIN_PATH`; `ORQ_*` para eles vem de `orq.env` no config-dir do plugin.
- Teste que sobe o daemon (direta ou indiretamente) o para no `t.Cleanup` e usa `ORQ_STATE_DIR` e `ORQ_TRABALHO_DIR` temporários: o daemon varre a pasta de trabalho e escreve `.erro.txt` nela. Socket Unix de teste fica num diretório curto (`os.MkdirTemp`), por causa do limite do caminho.
- Teste da limpeza usa repositório git temporário, Herdr e Docker falsos e raízes (`ORQ_TRABALHO_DIR`, `ORQ_TMP_DIR`) temporárias: nunca rode `orq limpar` nem o daemon contra recursos reais para testar.
- Não edite o `~/.config/herdr/config.toml` real em teste: use `--config` numa cópia.
- Migration nova é arquivo novo; nunca edite uma já publicada. Toda migration declara no cabeçalho `-- orq:leitor-minimo N` e `-- orq:escritor-minimo N` (menor `schema` que ainda lê/escreve o banco migrado; sem diretiva vale o número dela): só aditiva e compatível com a escrita dos binários anteriores pode declarar um número menor que o seu. Veja o README, "Versão mínima de leitor".
- Mudança que remove ou muda o sentido de um campo do snapshot sobe `versao` e atualiza `docs/snapshot.md`.
- Commit: verbo no infinitivo e `orq #N` no final (ex.: `Criar o esqueleto da CLI orq orq #3`). Um PR por US, base `main`.
