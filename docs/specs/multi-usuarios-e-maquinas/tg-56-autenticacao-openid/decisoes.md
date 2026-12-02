# Decisões — TG-56

As falas respondem às perguntas da conversa de planejamento; a decisão de cada seção diz qual opção foi escolhida. As decisões gerais do épico estão em [../decisoes.md](../decisoes.md).

## D1 — Servidor central único, com a CLI falando direto com ele
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** uma Central só num servidor sempre ligado; a CLI usa a API dele e, sem rede, a escrita falha com erro claro. A autenticação vale só no servidor.
- **Fala:** "opção a" (servidor único) e "opção a" (CLI direto no servidor)

## D2 — Login OIDC por device flow e token de máquina
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** `orq login` por *device flow* no uso normal; token de máquina gerado e revogado na web para servidor sem interação.
- **Fala:** "opção c"

## D3 — O orq fala OIDC com o Keycloak da Basis
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o próprio `orq` faz o OIDC na web e na CLI, com o Keycloak já usado nas aplicações da Basis; o proxy da frente fica só com o TLS.
- **Fala:** "opção a / Já temos o keycloak que usamos em todas as aplicações"

## D4 — Nada publicado antes desta US
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** esta US vem depois de "Servidor central em Postgres" e "CLI e daemon falando com o servidor"; até ela o servidor roda só em loopback e em testes.
- **Fala:** "sim, serve"

## D5 — Critérios de aceite
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** os sete critérios de aceite da [spec](spec.md#critérios-de-aceite).
- **Fala:** "Aprovado"

## D6 — Operação fora do repositório e escolhas técnicas no plano
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** client do Keycloak, DNS, certificado e segredo ficam com quem opera; a biblioteca OIDC é escolhida no plano.
- **Fala:** "Aprovado"

## D7 — Aprovação da spec
- **Data:** 2026-12-02
- **Origem:** TG-56#P1, respondida em 2026-12-02
- **Decisão:** spec aprovada para merge.
- **Fala:** "Aprovar"
- **SHA aprovado:** 05920fa4c591caf6a9037a197913b0bef298635d
