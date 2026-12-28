# Virada da Central do `cedagente` para o `orq servidor`

Roteiro de operação (US #125): a Central sai do `central.db` (SQLite) e do proxy do `cedagente` e
passa ao `orq servidor` no cluster `production`, em `https://orq.basis.com.br`, com o PostgreSQL do
operador Zalando. Os manifestos estão em `manifests/orq/` do `argocd-apps`.

Quem executa precisa de: administração do client no Keycloak (realm `basis`), login no OpenBao para
cifrar com SOPS, `kubectl` no cluster `production`, e o shell do `cedagente` com o usuário dono da
Central.

| Etapa | O que muda | Dá para voltar? |
|---|---|---|
| 1 e 2 | Keycloak e cluster; o `cedagente` não muda | sim |
| 3 a 6 | a Central antiga para; os dados são copiados | sim, sem perda ([Voltar atrás](#voltar-atrás)) |
| 7 em diante | a Central nova passa a ser usada | só perdendo o que foi gravado nela |

Reserve uma janela sem coordenadores trabalhando: do passo 3 ao 8 não há Central.

## 1. Pré-requisitos no Keycloak

No realm `basis` (`https://sso.apps.basis.com.br/realms/basis`):

- [ ] client `orq`, **confidencial** (*client authentication* ligado);
- [ ] *standard flow* e *OAuth 2.0 device authorization grant* ligados;
- [ ] escopo `offline_access` permitido;
- [ ] *redirect URI* `https://orq.basis.com.br/auth/callback`;
- [ ] *post logout redirect URI* `https://orq.basis.com.br/auth/saiu`;
- [ ] *client role* `orq-gerente`, atribuído a quem for Gerente;
- [ ] *mapper* dos client roles levando o `resource_access` ao token de acesso **e ao ID token**
      (*Add to ID token*, desligado por padrão).

## 2. Imagem, segredo e deploy

- [ ] PR do `orq` mesclado e o workflow `imagem` verde no `main`; anote a tag
      `production-AAAA.MM.DD.N` publicada.
- [ ] Pacote `ghcr.io/basisti/orq` **público** (GitHub → BasisTI → Packages → orq → *Package
      settings*). Sem isso o cluster fica em `ImagePullBackOff`.
- [ ] Na MR do `argocd-apps`: o Secret `orq-oidc` cifrado com SOPS, o `generators:` descomentado e a
      tag no `newTag` (passo a passo em `manifests/orq/README.md`). Então o merge.
- [ ] Conferir o log de acesso do Traefik: o código do link público vai no caminho `/s/<código>`.

Conferência:

```bash
kubectl -n orq get postgresql orq-db                 # STATUS Running
kubectl -n orq rollout status deployment/orq
curl -sS https://orq.basis.com.br/saude              # ok
```

- [ ] Entre na web (`https://orq.basis.com.br`) com o usuário que será o dono das ondas. Isso cria o
      usuário no banco. **Não** gere token de máquina, não rode `orq login` e não crie nada ainda:
      um registro feito antes da importação pode conflitar com ela (`importar_conflito`).

## 3. Congelar a Central antiga

No `cedagente`, ainda com o `orq` antigo. As três primeiras linhas definem `CONFIG` e `ESTADO`:
**repita-as em todo terminal novo** em que um passo (ou a volta) use essas variáveis.

```bash
CONFIG="$(herdr plugin config-dir orq)"
ESTADO="${ORQ_STATE_DIR:-$(sed -n 's/^ORQ_STATE_DIR=//p' "$CONFIG/orq.env" 2>/dev/null | tail -n 1)}"
ESTADO="${ESTADO:-${XDG_STATE_HOME:-$HOME/.local/state}/orq}"
echo "$ESTADO"; ls "$ESTADO"/central.db              # confira que é o banco em uso
mkdir -p -m 700 ~/orq-virada
orq snapshot --incluir-encerradas > ~/orq-virada/antes.json
cp -p "$CONFIG/orq.env" ~/orq-virada/orq.env.antes
cat "$ESTADO/daemon.lock"                            # o pid do daemon
```

Confira que o pid é o do daemon e pare-o (a web antiga para junto):

```bash
ps -o pid,user,args -p <pid>                         # tem de ser "orq daemon …"
kill <pid>
ps -p <pid>                                          # sem saída: parou
```

Até o fim da virada, não reinicie o servidor do Herdr (o *startup* do plugin sobe um daemon) nem
rode comandos `orq` que escrevem.

Copie o banco, já parado. O `-wal` e o `-shm`, se existirem, vão junto:

```bash
cp -p "$ESTADO"/central.db* ~/orq-virada/
```

O original não é movido nem apagado: o importador só o lê, e ele é a volta.

## 4. Atualizar o `orq`

**Não use `orq upgrade` aqui**: o do binário antigo sobe o daemon novo mesmo sem nenhum rodando,
ele sai por falta de `ORQ_SERVIDOR_URL` e o comando termina em `upgrade_incompleto`, sugerindo a
volta. Atualize os binários direto, com o daemon parado:

```bash
go install github.com/BasisTI/orq/cmd/orq@main       # se há um orq do go install
herdr plugin install BasisTI/orq --ref main --yes
orq version                                          # schema 18 ou mais; o commit é o do merge
"$(herdr plugin list --json | jq -r '.result.plugins[] | select(.plugin_id=="orq") | .plugin_root')/bin/orq" version
```

Os dois `version` têm de mostrar o mesmo commit. Se o `go install` trouxer um anterior (cache do
proxy de módulos), repita com o SHA do merge no lugar de `main`, nos dois comandos.

## 5. Importar o `central.db`

Rode **no próprio `cedagente`**: a identidade da máquina é o `maquina.id` do diretório de estado
dele, e é ela que liga as ondas importadas ao daemon que vai subir.

Num terminal, a ponte para o banco:

```bash
kubectl -n orq port-forward pod/orq-db-0 15432:5432
```

Noutro, sem pôr a senha em arquivo nem no histórico:

```bash
CONFIG="$(herdr plugin config-dir orq)"
ESTADO="${ORQ_STATE_DIR:-$(sed -n 's/^ORQ_STATE_DIR=//p' "$CONFIG/orq.env" 2>/dev/null | tail -n 1)}"
ESTADO="${ESTADO:-${XDG_STATE_HOME:-$HOME/.local/state}/orq}"
SEGREDO=orq.orq-db.credentials.postgresql.acid.zalan.do
export PGUSER="$(kubectl -n orq get secret $SEGREDO -o jsonpath='{.data.username}' | base64 -d)"
export PGPASSWORD="$(kubectl -n orq get secret $SEGREDO -o jsonpath='{.data.password}' | base64 -d)"
ORQ_DATABASE_URL='postgres://127.0.0.1:15432/orq?sslmode=require' \
  orq servidor importar "$ESTADO/central.db" --usuario '<nome ou sub de quem entrou na web>' --maquina cedagente
```

A saída diz o dono, a máquina e quantos registros entraram por tabela. Rode **o mesmo comando outra
vez**: tem de responder `nada novo a importar`. Depois, `unset PGUSER PGPASSWORD` e encerre o
`port-forward`.

- A importação é uma transação só: com erro, nada foi gravado.
- Rodar de novo não duplica, não sobrescreve o que o servidor mudou e não traz de volta o que ele
  removeu. Uma mudança feita no `central.db` num registro **já importado** também não passa.
- `importar_conflito`: já há no servidor um registro com a mesma identidade, criado por outro
  caminho. Veja [Refazer a virada](#refazer-a-virada).
- Não vão: o cache do Herdr e as suspensões de ferramenta (o daemon os recompõe). Os ids de ondas,
  MRs, pendências, mensagens e links se mantêm; os ids do diário mudam.

## 6. Apontar o `cedagente` para o servidor

Edite o `orq.env` (`$CONFIG/orq.env`):

```bash
ORQ_SERVIDOR_URL=https://orq.basis.com.br
ORQ_WEB_URL=https://orq.basis.com.br
ORQ_WEB_PUBLICO_URL=https://orq.basis.com.br
```

Apague as linhas `ORQ_WEB`, `ORQ_WEB_PUBLICO` e `ORQ_WEB_CABECALHO` (o daemon não serve mais web) e
mantenha as demais (ferramentas, pastas, limpeza). Se algum shell, unidade do systemd ou script
exporta essas variáveis, ajuste lá também: o ambiente vence o arquivo.

```bash
orq login                                            # abra o endereço, confira o código, aprove
orq daemon --detach
orq plugin doctor
orq maquina listar                                   # cedagente, "(esta máquina)", online
```

Máquina sem alguém para aprovar usa um token de máquina (web → **Tokens de máquina**) em
`ORQ_TOKEN_MAQUINA` no `orq.env`, com permissão `600`. O token não leva o papel de Gerente.

Em outras máquinas da mesma pessoa, suba o daemon **depois** do `cedagente`.

## 7. Trocar o proxy antigo

Os endereços antigos continuam em avisos, `registrada.json` e links públicos já entregues. No proxy
do `cedagente`, troque o `reverse_proxy` para o socket antigo por um redirecionamento, nos dois
hosts (a Central, `cedagente-orq.basisti.com.br`, e o público, o de `ORQ_WEB_PUBLICO_URL` no
`orq.env.antes`):

Enquanto a [volta](#voltar-atrás) estiver prevista, o redirecionamento é **temporário** (`307`) e
sem cache. Um `308` aqui ficaria guardado no navegador de quem seguiu um link antigo, que
continuaria indo à Central nova mesmo com o proxy antigo restaurado.

```caddyfile
cedagente-orq.basisti.com.br {
	header Cache-Control no-store
	redir https://orq.basis.com.br{uri} 307
}
```

Guarde uma cópia da configuração anterior do proxy: a volta a restaura. Só depois de encerrada a
janela de volta (veja o fim do passo 8) troque por `redir https://orq.basis.com.br{uri} 308`, sem o
`header Cache-Control`.

- O caminho se mantém: `/p/<projeto>/<ref>/<n>` e `/s/<código>` valem no endereço novo.
- No host público, o log de acesso continua **sem o caminho** e agora também **sem o cabeçalho
  `Location`**, que traz o código.
- Se o proxy antigo só existia para o `orq`, a autenticação dele (`basic_auth` ou o cabeçalho
  `X-Orq-User`) sai junto: quem autentica é o `orq servidor`.
- Para desativar em vez de redirecionar, remova os dois hosts; os links antigos deixam de abrir.

## 8. Validação final

- [ ] `orq snapshot --incluir-encerradas > ~/orq-virada/depois.json` e compare com o `antes.json`:
      mesmas ondas, US, status, MRs (com o estado) e pendências. Uma MR que mudou na forja depois do
      `antes.json` aparece como diferença no estado; confira-a lá:

      ```bash
      for f in antes depois; do
        jq -S '[.coordenadores[] | .nome as $c | .ondas[] | {c: $c, id,
          us: [.us[] | {chave, status, mrs: [.mrs[] | {url, estado}], pend: [.pendencias[] | {chave, estado}]}]}] | sort_by(.id)' \
          ~/orq-virada/$f.json > ~/orq-virada/$f.us.json
      done
      diff ~/orq-virada/antes.us.json ~/orq-virada/depois.us.json && echo iguais
      ```

- [ ] Web: ondas, **Pendências**, o histórico de uma pendência respondida, a spec de uma US e o
      diário.
- [ ] `orq spec link listar <ref>`: os links aparecem; um link antigo abre sem login (pelo endereço
      antigo, redirecionado) e um revogado dá 404.
- [ ] Sem login, a web leva ao Keycloak e `GET /api/v1/snapshot` dá 401.
- [ ] `orq coord list`: cada coordenador com o pane certo. Se mudou, `orq coord registrar <nome> --modelo <id>` no pane.
- [ ] Uma pendência de teste: abre, avisa o coordenador, é respondida pela web e o aviso volta.
- [ ] `orq tui` e a sidebar do Herdr mostram as ondas.
- [ ] Quem entra com um usuário sem `orq-gerente` não vê as ondas alheias.

Guarde `~/orq-virada/` e o `central.db` até a Central nova estar em uso há alguns dias. Quando
decidir que não há mais volta, a janela está encerrada: troque então o redirecionamento do passo 7
para `308`.

## Voltar atrás

Vale enquanto nada que importe tiver sido gravado na Central nova: o que foi gravado nela **não
volta** para o `central.db`. Num terminal novo, defina antes `CONFIG` e `ESTADO` (passo 3).

1. Pare o daemon novo (`cat "$ESTADO/daemon.lock"`, confira com `ps` e `kill`).
2. Restaure o `orq.env`: `cp -p ~/orq-virada/orq.env.antes "$CONFIG/orq.env"`.
3. Volte os binários ao último commit com SQLite:

   ```bash
   SQLITE=87ed6245d86223fc2e5b243a76fec280bd6e3e98
   go install github.com/BasisTI/orq/cmd/orq@$SQLITE
   herdr plugin install BasisTI/orq --ref $SQLITE --yes
   orq version
   ```

4. Suba o daemon antigo com as mesmas opções de antes (`orq daemon --detach`, que lê o `orq.env`).
5. Restaure o proxy antigo. Como o redirecionamento da janela é `307` sem cache, os links antigos
   voltam a chegar nele no mesmo navegador.
6. `orq snapshot --incluir-encerradas` tem de bater com o `antes.json`.

O `central.db` não foi alterado pela importação. Se precisar da cópia, restaure os três arquivos
`central.db*` juntos, com o daemon parado.

## Refazer a virada

Como a segunda importação não sobrescreve nada, refazer a virada depois de ter voltado ao SQLite (ou
resolver um `importar_conflito`) pede um **banco vazio**. Isto apaga tudo o que está na Central nova,
sem volta: confirme com quem usa e, se houver algo a guardar, tire um `pg_dump` antes.

Com o `port-forward` e `PGUSER`/`PGPASSWORD` do passo 5:

```bash
psql 'host=127.0.0.1 port=15432 dbname=orq sslmode=require' \
  -c 'DROP SCHEMA public CASCADE' -c 'CREATE SCHEMA public'
kubectl -n orq delete pod -l app.kubernetes.io/name=orq      # o servidor recria o esquema ao subir
```

Depois, entre de novo na web (fim do passo 2) e continue:

- **depois de um `importar_conflito`, sem ter voltado ao SQLite**: siga do passo 5. Não refaça o
  passo 3: o `orq` novo não tira o `snapshot` antigo, e o redirecionamento apagaria o `antes.json`;
- **depois de ter voltado ao SQLite**: refaça os passos 3 em diante, com um `antes.json` novo.
