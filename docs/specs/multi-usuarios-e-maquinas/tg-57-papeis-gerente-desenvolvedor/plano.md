# Plano — TG-57

Spec: [spec.md](spec.md). Decisões: [decisoes.md](decisoes.md). Começa depois do merge da TG-56.

## Passos

1. **Migration Postgres:** coluna de dono (usuário) na onda, obrigatória para as novas; as existentes recebem o dono na importação (US de importação) ou o primeiro usuário em instalação nova.
2. **Papel:** ler o *client role* `orq-gerente` das *claims* do token (ID token na web, access token na API) a cada requisição/renovação; nunca persistir o papel.
3. **Autorização na store/API:** um ponto único que recebe (usuário, papel, onda, ação) e devolve permitido, 404 ou 403 conforme a matriz da spec; toda consulta de listagem filtra pelo dono para o Desenvolvedor. Códigos de erro: `onda_nao_encontrada` (404) e `somente_comunicacao` (403, Gerente em onda alheia).
4. **CLI:** `orq onda criar` grava o dono; os comandos de escrita passam pela autorização da API; `orq snapshot` devolve só o visível.
5. **Web (`internal/web`, `tmpl/`):** selo de usuário na onda; filtro `usuario=` em Todos e Pendências, só para o Gerente, com normalização como os filtros de hoje; página da onda alheia → 404 para o Desenvolvedor.
6. **TUI:** lê só o que a API devolve; mostra o dono quando houver mais de um.
7. **Snapshot:** campo do dono da onda; `docs/snapshot.md` atualizado e `versao` só se algum campo mudar de sentido.
8. **CSS:** `internal/web/frontend/input.css` e `scripts/build-frontend.sh` se o selo/filtro precisar; contraste medido (`npm run contraste`).
9. **Docs:** README (papéis, `orq-gerente` no Keycloak) e `docs/central-web-v2.md`.

## Testes

- Tabela da matriz inteira: cada ação × papel × própria/alheia → resultado esperado (200, 404, 403 e código).
- Listagens (web, API, snapshot, TUI) do Desenvolvedor sem nenhuma onda alheia; do Gerente com todas.
- Resposta do Gerente em onda alheia grava o `respondida_por` dele e o aviso chega ao coordenador do dono.
- Papel trocado no provedor OIDC falso vale na renovação seguinte.
- Filtro por usuário: endereço guarda o filtro, combinação impossível normalizada, filtro ausente para o Desenvolvedor.
