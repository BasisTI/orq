# Decisões — TG-58

As falas respondem às perguntas da conversa de planejamento; a decisão de cada seção diz qual opção foi escolhida. As decisões gerais do épico estão em [../decisoes.md](../decisoes.md).

## D1 — Máquina, online e onde a onda executa
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a máquina é registrada pelo daemon ao se autenticar, com o nome do `hostname`, que pode ser trocado. Fica online enquanto o daemon envia *heartbeat* (a cada 15 s); depois de 1 min sem ele fica offline e o estado vindo dela aparece `vencido`. A onda executa na máquina do coordenador que a criou.
- **Fala:** "sim, bate"

## D2 — Selo de máquina e lista no cabeçalho
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** cada onda mostra a máquina em que roda, com online ou offline; o cabeçalho mostra a lista compacta das máquinas do usuário. As abas não mudam.
- **Fala:** "opção a"

## D3 — Máquinas de todos para o Gerente
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** para o Gerente, a lista de máquinas do cabeçalho mostra as de todos, agrupadas por usuário.
- **Fala:** "opção a"

## D4 — Ações guardadas para máquina offline
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o daemon mantém uma conexão de saída e recebe por ela avisos, limpeza e nome do pane; ação para máquina offline fica guardada até o daemon voltar.
- **Fala:** "sim, bate"

## D5 — Critérios de aceite
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** os oito critérios de aceite da [spec](spec.md#critérios-de-aceite).
- **Fala:** "Aprovado"

## D6 — Aprovação da spec
- **Data:** 2026-12-02
- **Origem:** TG-58#P1, respondida em 2026-12-02
- **Decisão:** spec aprovada para merge.
- **Fala:** "Aprovar"
- **SHA aprovado:** 05920fa4c591caf6a9037a197913b0bef298635d
