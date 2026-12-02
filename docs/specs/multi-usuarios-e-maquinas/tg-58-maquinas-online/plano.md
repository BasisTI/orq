# Plano — TG-58

Spec: [spec.md](spec.md). Decisões: [decisoes.md](decisoes.md). Começa depois do merge da TG-57.

## Passos

1. **Migration Postgres:** tabela de máquina (usuário, nome único por usuário, `hostname`, criada em, último *heartbeat*); coluna de máquina na onda; vínculo do token de máquina e da credencial do `orq login` à máquina.
2. **Store/API:** registro na primeira autenticação; `RenomearMaquina`; *heartbeat* (fora do diário, como o cache); estado online derivado do último *heartbeat* e dos tempos configurados (`ORQ_HEARTBEAT`, `ORQ_OFFLINE_APOS`, padrões 15 s e 1 min).
3. **Daemon:** envio do *heartbeat* pela conexão de saída; ao reconectar, recebe as ações guardadas.
4. **Fila de ações:** ações por máquina com id e confirmação de entrega, para não duplicar; revogação do token fecha a conexão.
5. **`vencido`:** o snapshot e a web marcam como `vencido` todo dado cuja máquina de origem está offline (agentes, panes, MRs, Taiga, specs), além da regra de idade de hoje.
6. **CLI:** `orq onda criar` grava a máquina; `orq maquina listar|renomear`.
7. **Web (`internal/web`, `tmpl/`):** selo de máquina na onda; lista de máquinas no cabeçalho (agrupada por usuário para o Gerente); renomear máquina; nada de pane nem workspace.
8. **Snapshot:** máquinas e máquina da onda; `docs/snapshot.md` e `versao` se algum campo mudar de sentido.
9. **CSS e contraste** se necessário; **docs:** README e `docs/central-web-v2.md`.

## Testes

- Registro com o `hostname`; nome repetido do mesmo usuário recusado; renomear.
- Relógio controlado: online antes de 1 min, offline depois; tempos configuráveis.
- Máquina offline: tudo o que veio dela sai `vencido` no snapshot e na web.
- Ação para máquina offline entregue uma vez só na reconexão (inclusive com reconexão no meio da entrega).
- Revogar o token encerra a conexão e a máquina fica offline.
- Varredura do HTML e do diário sem nome de pane nem workspace.
