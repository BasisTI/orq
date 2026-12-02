# Decisões — TG-57

As falas respondem às perguntas da conversa de planejamento; a decisão de cada seção diz qual opção foi escolhida. As decisões gerais do épico estão em [../decisoes.md](../decisoes.md).

## D1 — Papéis Gerente e Desenvolvedor
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o Gerente vê as ondas de todos os usuários; o Desenvolvedor vê só as que ele mesmo criou.
- **Fala:** "opção a"

## D2 — O que o Gerente pode fazer nas ondas dos outros
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o Gerente responde pendências e envia mensagens ao coordenador de qualquer onda. Nas ondas dos outros não cria, não adiciona US, não muda status e não encerra; as próprias ondas ele opera como um Desenvolvedor.
- **Fala:** "O Gerente pode responder às pendências, mas não abra onda, não atualiza status" e, esclarecendo, "opção a / Sim, o Gerente pode mandar uma mensagem ao coordenador. É mais um papel de comunicação."

## D3 — O papel de Gerente vem do Keycloak
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** um *client role* no client do `orq` no Keycloak define o Gerente; quem não o tem é Desenvolvedor.
- **Fala:** "Pergunta 7: opção a"

## D4 — Selo e filtro de usuário
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** selo de usuário na onda e filtro por usuário em Todos e Pendências, guardado no endereço.
- **Fala:** "opção a"

## D5 — Critérios de aceite
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** os sete critérios de aceite da [spec](spec.md#critérios-de-aceite), incluindo o 404 (e não 403) para a onda alheia do Desenvolvedor e o 403 com código próprio para o Gerente.
- **Fala:** "Aprovado"

## D6 — Aprovação da spec
- **Data:** 2026-12-02
- **Origem:** TG-57#P1, respondida em 2026-12-02
- **Decisão:** spec aprovada para merge.
- **Fala:** "Aprovar"
- **SHA aprovado:** 05920fa4c591caf6a9037a197913b0bef298635d
