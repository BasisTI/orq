# Decisões — TG-195

As falas respondem às perguntas da conversa de planejamento; a decisão de cada seção diz o que foi escolhido para a US #195.

## D1 — Escopo de superfícies da US #195
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** incluir as três superfícies na US #195 (Opção B): endpoint `/metrics` (Prometheus/VictoriaMetrics) no `orq servidor`, ampliação das estatísticas consolidadas na CLI/API e nova página consolidada na Central Web respeitando papéis Desenvolvedor/Gerente.
- **Fala:** "Pergunta 1 - Opção B"

## D2 — Exposição e segurança do endpoint `/metrics`
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** expor `/metrics` em porta/listener dedicado opcional (`--escuta-metricas` / `ORQ_METRICAS_ESCUTA`), desligado por padrão, servindo apenas `GET`/`HEAD /metrics` fora do Ingress principal, com suporte opcional a `ORQ_METRICAS_TOKEN` (`Authorization: Bearer`) (Opção A).
- **Fala:** "Pergunta 2 — Opção A"

## D3 — Preenchimento das lacunas de instrumentação (`orq worker` e `orq daemon`)
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** instrumentação completa (Opção A): além dos dados já persistidos no Postgres e da instrumentação interna do `orq servidor` (HTTP/RPC e enriquecedor GitLab/GitHub/Taiga), reportar para a Central em modo *best-effort* as falhas de entrega de prompt em `orq worker enviar` e os reinícios, erros por subsistema e latências locais de integrações do `orq daemon`, preservando compatibilidade com clientes e daemons anteriores.
- **Fala:** "Pergunta 3 — Opção A"

## D4 — Política de cardinalidade e labels em `/metrics`
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** cardinalidade mínima e sem `maquina` (Opção C): proibir `us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`/`dono_id`, `maquina` e `classe_causa` livre em `/metrics`; manter histogramas de execução/rodada/worker por `(papel, harness, modelo, esforco)` sem multiplicar por `projeto`; expor saúde de máquinas e daemons agregada sem label de host.
- **Fala:** "Pergunta 4 — Opção C"

## D5 — Organização das estatísticas consolidadas na CLI/API e na Central Web
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** disponibilizar a página `/estatisticas` na Central Web por um link no cabeçalho/menu da conta (ao lado de `Máquinas` e `Tokens de máquina`), sem adicionar nova aba à faixa principal (Opção B), compartilhando a consulta consolidada dos 4 blocos e o recorte de papéis (Desenvolvedor vê seu recorte; Gerente vê toda a operação) com a API e o novo subcomando `orq metricas resumo`.
- **Fala:** "Pergunta 5 — Opção B"

## D6 — Escopo de repositórios, documentação de scrape e implantação no `argocd-apps`
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** implementar as funcionalidades e a documentação pronta de scrape (VictoriaMetrics/Prometheus) no repositório `BasisTI/orq`, e ao final da implementação abrir uma US correspondente no projeto `argocd-apps` no Taiga e já deixar a US e a MR prontas para a implantação em `manifests/orq/`.
- **Fala:** "Opção A, com abertura de uma US no argocd-apps para implantação, já deixar a US + MR pronto no final da implementação"

## D7 — Catálogo mínimo `orq_*`, cache curto de scrape e expositor em Go
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1, fechamento)
- **Decisão:** adotar a Proposta P1: expositor OpenMetrics/Prometheus próprio em `internal/metricas` sem novas dependências no `go.mod`, cache curto em memória com `singleflight` (`ORQ_METRICAS_CACHE_TTL`, padrão `15s`) e timeout dedicado para a consulta agregada no Postgres, contadores/histogramas monotônicos derivados do banco e catálogo mínimo `orq_*` cobrindo os 4 blocos.
- **Fala:** "Proposta P1 aprovada como está"

## D8 — Persistência aditiva (`0039`), API `v30`, `orq metricas resumo` e página `/estatisticas`
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1, fechamento)
- **Decisão:** adotar a Proposta P2: migration aditiva `0039_observabilidade_metricas.sql` (`-- orq:leitor-minimo 17`, `-- orq:escritor-minimo 37`) com `worker_envio_evento`, `daemon_instancia` e `daemon_telemetria`; reporte *best-effort* em `orq worker enviar` e `orq daemon`; subida de `api.Versao` para `30` com janela móvel preservada e `GET /api/v1/estatisticas`; subcomando `orq metricas resumo` e página server-side `/estatisticas` aderente à CSP.
- **Fala:** "Proposta P2 aprovada"

## D9 — Critérios de aceite finais
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1, fechamento)
- **Decisão:** aprovar os nove critérios de aceite da [spec](spec.md#critérios-de-aceite) e autorizar a gravação da spec e emissão do retorno de planejamento.
- **Fala:** "Proposta P3 aprovada"

## D10 — Aprovação da spec
- **Data:** 2027-01-01
- **Origem:** TG-195#P1, respondida em 2027-01-01
- **Decisão:** spec aprovada para merge.
- **Fala:** "Aprovar"
- **SHA aprovado:** 29b4d916fec5af70712d53a2cf69e638f5785ec5
