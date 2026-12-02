# Plano — TG-56

Spec: [spec.md](spec.md). Decisões: [decisoes.md](decisoes.md). Começa depois do merge das US novas "Servidor central em Postgres" e "CLI e daemon falando com o servidor"; os caminhos abaixo são os de hoje e podem ter mudado nelas.

## Passos

1. **Biblioteca OIDC:** escolher no início da US (D19) e registrar no PR — descoberta do emissor, validação do ID token (assinatura, `iss`, `aud`, `exp`), *authorization code* com PKCE e *device authorization grant*.
2. **Migration Postgres:** tabelas de usuário (id estável do Keycloak, nome legível, último login), sessão web (id aleatório, hash, validade) e token de máquina (usuário, nome da máquina, hash, criado em, último uso, revogado em).
3. **Store:** criar ou atualizar usuário no login; sessões; `GerarTokenMaquina` (32 bytes de `crypto/rand`, guarda SHA-256, evento sem o token), `RevogarTokenMaquina`, `ListarTokensMaquina`, consulta por hash e marcação de último uso fora do diário.
4. **Servidor (`internal/web` e a API da US 2):** middleware único de autenticação — cookie de sessão (web) ou `Authorization: Bearer` (API, token OIDC ou token de máquina); rotas de login, callback e logout; página de tokens de máquina; remover `X-Orq-User`, `--web-cabecalho` e o `respondida_por = local`; `/saude` e a página pública seguem sem login. Cookie `Secure`, `HttpOnly`, `SameSite=Lax`; manter o `CrossOriginProtection`.
5. **CLI (`internal/cli`):** `orq login` (*device flow*, token em arquivo `0600` no diretório de estado), `orq logout`, renovação transparente pelo *refresh token* no cliente da API; erro `nao_autenticado` com a recuperação "rode `orq login`".
6. **Daemon:** usar o token de máquina (`ORQ_TOKEN_MAQUINA`) se houver, senão o do `orq login`; 401 suspende os envios com mensagem no log e no `orq plugin doctor`.
7. **Diário e log:** garantir que nenhum segredo é gravado (varredura nos testes).
8. **Docs:** README (login, tokens de máquina, configuração do servidor e o que o Keycloak precisa), `docs/central-web-v2.md` (rotas novas e fim do cabeçalho).

## Testes

- Provedor OIDC falso em `httptest` (descoberta, JWKS, token, *device*), nunca o Keycloak real.
- Web: sem sessão → redirect; callback com `state` errado, `nonce` errado, token vencido ou assinatura inválida → recusa; logout encerra.
- *Device flow*: pendente, aprovado, expirado e negado; renovação pelo *refresh token*.
- Token de máquina: aparece uma vez, só hash no banco (varredura da tabela), revogado → 401.
- API sem credencial, vencida e revogada → 401 com o envelope e o código.
- `X-Orq-User` enviado é ignorado; `respondida_por` é o usuário autenticado.
- Varredura do diário e do log sem token, código de *device* nem segredo.
