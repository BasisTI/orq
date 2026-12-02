# TG-56 — Autenticar na Central com OpenID

**Épico:** [Operar o orq com vários usuários e várias máquinas](../README.md)
**Depende de:** US novas "Servidor central em Postgres" e "CLI e daemon falando com o servidor" (ordem 1 e 2 do épico)
**Status da spec:** em validação (rodada r1)

## O que muda

O servidor central (`orq servidor`) passa a autenticar quem o usa, falando OIDC direto com o **Keycloak da Basis** (D4). Até esta US o servidor só aceita loopback; depois dela ele pode ser publicado.

Há três formas de entrar:

| Quem | Como | Credencial |
|---|---|---|
| Pessoa no navegador | Redirect para o Keycloak e callback no `orq` (*authorization code* com PKCE) | Cookie de sessão do `orq` |
| CLI e daemon numa máquina com a pessoa presente | `orq login`: *device flow* do Keycloak — mostra link e código, a pessoa aprova no navegador | Token OIDC guardado na máquina, renovado sozinho (*refresh token*) |
| Daemon num servidor sem interação | Token de máquina gerado na web pelo usuário, colado no `orq.env` | Token opaco do `orq`, revogável na web |

Os dois primeiros identificam o usuário pelo token do Keycloak. O token de máquina pertence a um usuário e a uma máquina com nome; vale como esse usuário.

O proxy da frente (Caddy, ingress) fica só com o TLS. O cabeçalho `X-Orq-User` e a flag `--web-cabecalho` deixam de existir: o usuário vem sempre da sessão ou do token.

## Comportamento

- **Web sem sessão:** qualquer página (menos `/saude` e a página pública das specs, que segue sem login) redireciona para o Keycloak; na volta, o `orq` cria a sessão e mostra o usuário no cabeçalho. **Sair** encerra a sessão no `orq` e no Keycloak.
- **`orq login`:** imprime o link de verificação e o código, espera a aprovação e grava o token no diretório de estado do usuário (arquivo `0600`). `orq logout` apaga o token local. A CLI e o daemon da máquina usam o mesmo token.
- **Token de máquina:** na web, o usuário dá um nome à máquina e gera o token; ele aparece **uma única vez**, e o servidor guarda só o hash. A lista mostra nome, criação, último uso e estado; revogar é definitivo.
- **API sem credencial válida** (ausente, vencida, revogada): 401 com o envelope `{"error":{"code","cause","recovery"}}`; a CLI diz para rodar `orq login` (ou gerar um token de máquina novo).
- **Quem respondeu:** `respondida_por` e o autor das mensagens passam a ser o usuário autenticado (identificador estável do Keycloak, com o nome legível para a tela).
- **Segredos:** token OIDC, *refresh token*, código de *device*, token de máquina e segredo do client nunca vão ao diário nem ao log.

## Configuração

No servidor: emissor OIDC (URL do realm), `client_id`, segredo do client e URL pública do servidor (para o callback). Na máquina: `ORQ_SERVIDOR_URL` e, sem interação, o token de máquina — ambos no `orq.env` ou no ambiente.

## Fora do repositório (operação)

Criar o client do `orq` no Keycloak (com o *client role* `orq-gerente` usado na TG-57, o *device flow* habilitado e a URL de callback), o DNS e o certificado do servidor e o segredo do client no repositório de apps. Feito por quem opera, com autorização.

## Critérios de aceite

1. Acessar a web sem sessão redireciona para o Keycloak. Na volta, a sessão é criada e o usuário aparece no cabeçalho. O logout encerra a sessão.
2. O `orq login` mostra o link e o código do *device flow*. Depois da aprovação no Keycloak, a CLI e o daemon daquela máquina passam a autenticar sem nova interação, e o token é renovado sozinho.
3. Na web, o usuário gera um token de máquina com um nome. O token aparece uma vez só, fica guardado apenas como hash e pode ser revogado. Depois de revogado, a próxima chamada recebe 401.
4. Chamada à API sem credencial, ou com credencial vencida ou revogada, recebe 401 com o envelope de erro `{"error":{"code","cause","recovery"}}`. A CLI orienta a rodar `orq login`.
5. O `respondida_por` passa a ser o usuário do token OIDC. O `X-Orq-User` deixa de ser aceito.
6. Token, código de *device* e segredo do client nunca vão ao diário nem ao log.
7. Os testes usam um provedor OIDC falso. Nenhum teste fala com o Keycloak real.

## Decisões

[decisoes.md](decisoes.md).
