# Operar o orq com vários usuários e várias máquinas

**Épico Taiga:** [orq #35](https://agile.basis.com.br/project/orq/epic/35) — "Operar o orq com vários usuários e várias máquinas"
**US com spec nesta pasta:** orq #56, #57, #58
**US novas propostas (a abrir no Taiga; a pasta de cada uma nasce quando houver ref):** Servidor central em Postgres; CLI e daemon falando com o servidor; Importar o `central.db` e publicar no Kubernetes
**Data:** 2026-12-02
**Origem:** conversa de planejamento (r1) com o responsável pelo orq, 2026-12-02

## Por que

Hoje cada máquina é uma ilha: um `central.db` (SQLite), um `orq daemon` que lê o Herdr local, as forjas e o Taiga, e a web servida pelo daemon atrás de um proxy que autentica e manda o usuário num cabeçalho. Um coordenador no laptop e outro no servidor não se enxergam, e a web não tem papéis.

O orq passa a ser usado num projeto com vários desenvolvedores, e um mesmo usuário trabalha em mais de uma máquina (estação de trabalho e servidor sempre ligado). É preciso:

- autenticar as pessoas (OpenID, Keycloak da Basis);
- separar o que cada um vê (papéis Gerente e Desenvolvedor);
- ver quais máquinas estão online e onde cada onda executa.

## Arquitetura

```
 laptop                      cedagente                  Kubernetes da Basis
 ┌──────────────┐            ┌──────────────┐           ┌──────────────────────────┐
 │ Herdr        │            │ Herdr        │           │ orq servidor             │
 │ orq daemon ──┼── HTTPS ──►│ orq daemon ──┼── HTTPS ─►│  API · web · pág. pública│
 │ orq (CLI)  ──┼──────────────────────────────────────►│  OIDC (Keycloak)         │
 └──────────────┘            └──────────────┘           │ PostgreSQL (operador)    │
                                                        └──────────────────────────┘
```

- **Servidor central único** (D1), publicado como imagem no Kubernetes da Basis pelo ArgoCD, com **PostgreSQL** do operador (D8). O mesmo binário `orq`, no modo `orq servidor`, serve a API, a web da Central e a página pública das specs.
- **O SQLite sai** (D9). Só existe o modo servidor; quem usa o orq sozinho sobe um servidor local (Postgres num container). Store e testes usam Postgres.
- **A CLI fala direto com o servidor por API** (D2). Sem rede, a escrita falha com erro claro; não há fila local nem sincronização de banco.
- **O daemon local** continua lendo o Herdr, as forjas e o Taiga **com as credenciais do usuário naquela máquina** e envia o resultado ao servidor, que não guarda credencial de ninguém (D14). Com a máquina offline, o estado das ondas dela aparece `vencido`.
- **Specs sem conta de serviço** (D20): o conteúdo das specs também é lido pelo daemon do dono da onda e enviado ao servidor; a web e a página pública mostram a cópia guardada por SHA. Com a máquina offline, a spec fica na última versão lida, marcada `vencido`.
- **Conexão de saída do daemon** (D15): o daemon mantém uma conexão com o servidor e recebe por ela o que precisa ser feito na máquina dele — avisos ao coordenador (`herdr agent prompt`, mesmas regras de hoje), limpeza depois do merge e nome do pane do coordenador. O servidor nunca abre conexão para as máquinas. Ação para máquina offline fica guardada até o daemon voltar.
- **Autenticação** (D3, D4): o próprio `orq` fala OIDC com o Keycloak da Basis — na web (redirect e callback) e na CLI (`orq login`, *device flow*). Para servidor sem interação, o usuário gera na web um **token de máquina**, revogável. O proxy da frente fica só com o TLS.
- **Papéis** (D5, D6, D7): Gerente e Desenvolvedor, vindos de um *client role* do Keycloak. Ver [TG-57](tg-57-papeis-gerente-desenvolvedor/spec.md).
- **Máquinas** (D11, D12, D13): registradas pelo daemon, online por *heartbeat*. Ver [TG-58](tg-58-maquinas-online/spec.md).
- **Dados atuais** (D10): o `central.db` do `cedagente` é importado inteiro para o Postgres, atribuído ao responsável e à máquina `cedagente`.

## US e ordem (D16)

| Ordem | US | Escopo |
|---|---|---|
| 1 | **nova:** Servidor central em Postgres | store em Postgres, `orq servidor` servindo a web e a página pública, testes em Postgres, SQLite removido |
| 2 | **nova:** CLI e daemon falando com o servidor | API, CLI como cliente, envio do estado pelo daemon, canal de ações (avisos, limpeza, nome do pane) |
| 3 | [#56](tg-56-autenticacao-openid/spec.md) Autenticar na Central com OpenID | Keycloak na web, `orq login` por *device flow*, token de máquina na web |
| 4 | [#57](tg-57-papeis-gerente-desenvolvedor/spec.md) Criar os papéis de Gerente e Desenvolvedor | *client role*, dono da onda, visibilidade e escrita, selo e filtro de usuário |
| 5 | [#58](tg-58-maquinas-online/spec.md) Mostrar máquinas online e onde cada onda executa | registro da máquina, *heartbeat*, `vencido`, selo e lista no cabeçalho |
| 6 | **nova:** Importar o `central.db` e publicar no Kubernetes | importação, imagem, manifestos no ArgoCD, Postgres do operador, virada do `cedagente` |

**Nada é publicado antes da #56:** até lá o servidor roda só em loopback e em testes.

## Critérios de aceite das US novas

### Servidor central em Postgres

1. `orq servidor` sobe a web, a página pública das specs e a API num servidor só, com o Postgres indicado em `ORQ_DATABASE_URL`.
2. A store inteira passa para Postgres, com migrations versionadas e as mesmas regras de transação curta e de evento no diário.
3. O SQLite, o `modernc.org/sqlite` e o `central.db.init.lock` saem do código.
4. Os testes sobem um Postgres temporário (container), e o CI do GitHub roda esse Postgres como serviço.

### CLI e daemon falando com o servidor

1. Todo comando da CLI que hoje lê ou escreve no banco passa a usar a API (`ORQ_SERVIDOR_URL`). Sem rede, a escrita falha com um erro de código próprio e uma recuperação clara.
2. O daemon envia ao servidor o estado do Herdr, das forjas e do Taiga e mantém a conexão de saída, por onde recebe avisos, limpeza e o nome do pane.
3. A TUI e o plugin do Herdr leem pela API.
4. Até a #56 ficar pronta, o servidor só aceita conexões em loopback.

### Importar o `central.db` e publicar no Kubernetes

1. `orq servidor importar <central.db>` leva ondas, US, pendências, diário, specs e links públicos para o Postgres, atribuídos a um usuário e a uma máquina dados por flag. Rodar de novo não duplica nada.
2. A imagem é publicada, e os manifestos com o Postgres do operador e o segredo do client OIDC entram no repositório de apps do ArgoCD.
3. A virada do `cedagente` (importação, daemon apontando para o servidor e proxy trocado) segue um roteiro escrito, com validação no fim.

## Fora do repositório (operação)

Criar o client do `orq` no Keycloak (com o *client role* `orq-gerente`, o *device flow* habilitado e a URL de callback), o DNS e o certificado do servidor e o segredo do client no repositório de apps. Isso é feito por quem opera, com autorização, como hoje acontece com o proxy reverso.

## Decisões técnicas deixadas para o plano de cada US

O protocolo da conexão de saída do daemon (WebSocket, SSE ou *long-poll*), o formato da API (JSON sobre HTTPS) e a biblioteca OIDC são escolhidos no plano de cada US. Só volta ao responsável o que mudar algo que ele vê ou usa.

## Decisões do épico

Cada decisão, com data, origem e fala, está em [decisoes.md](decisoes.md). As de cada US estão repetidas no `decisoes.md` da pasta dela.
