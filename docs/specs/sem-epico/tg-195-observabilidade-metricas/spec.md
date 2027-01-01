# TG-195 — Expor métricas de observabilidade do orq (Prometheus/VictoriaMetrics e estatísticas)

**Épico:** sem épico
**US:** [orq #195](https://agile.basis.com.br/project/orq/us/195)
**Depende de:** base de metadados de workers da US [#192](https://agile.basis.com.br/project/orq/us/192) (já mesclada na `main`, tabela `worker_sessao` / API v29)
**Status da spec:** em validação (rodada r1)

## O que muda

O `orq` passa a oferecer observabilidade operacional e analítica completa em três superfícies complementares (D1):

1. **Endpoint `/metrics` (Prometheus / VictoriaMetrics)** no `orq servidor`, em listener HTTP dedicado opcional, voltado a dashboards (Grafana) e alertas de série temporal (D2, D4, D7).
2. **Estatísticas consolidadas via CLI e API** (`orq metricas resumo`, `GET /api/v1/estatisticas` e RPC `ConsultarEstatisticasConsolidadas`), complementando os comandos existentes (`orq metricas`, `orq metricas consumo`, `orq metricas acompanhamento`, `orq ci metricas`) sem quebrar compatibilidade (D1, D5, D8).
3. **Página `GET /estatisticas` na Central Web**, acessível pelo cabeçalho/menu da conta (ao lado de `Máquinas` e `Tokens de máquina`, preservando a faixa de abas atual), renderizada no servidor e aderente à CSP e ao modelo de papéis (D1, D5, D8).

Para fechar as lacunas atuais de instrumentação, `orq worker enviar` e `orq daemon` passam a reportar telemetria operacional de forma estritamente *best-effort* para a Central, além da instrumentação em processo do próprio `orq servidor` (D3, D8).

## Endpoint `/metrics`: exposição e segurança

- **Habilitação explícita em porta/listener dedicado (D2):** o endpoint `/metrics` fica **desligado por padrão**. Só é ativado quando `--escuta-metricas` ou `ORQ_METRICAS_ESCUTA` (ex.: `0.0.0.0:9090` em Kubernetes ou `127.0.0.1:9100` em host) estiver definido.
- **Isolamento do tráfego público:** o listener de métricas sobe num `http.Server` separado do listener principal (`8377`), fora do Ingress público, e responde exclusivamente a `GET` e `HEAD` em `/metrics` (`404` nas demais rotas; `405` para outros métodos). Não aplica validação de `Host` do Ingress, permitindo scraping direto por IP do pod ou Service do cluster.
- **Autenticação opcional por token dedicado:** quando `ORQ_METRICAS_TOKEN` estiver definido, o listener exige `Authorization: Bearer <token>` comparado em tempo constante (`crypto/subtle.ConstantTimeCompare`), devolvendo `401 Unauthorized` com `WWW-Authenticate: Bearer` quando ausente ou inválido. O valor do token nunca vai a logs, erros ou respostas.
- **Formato e negociação de conteúdo (D7):** expositor próprio em Go (`internal/metricas`, sem novas dependências externas no `go.mod`), emitindo formato texto compatível com Prometheus (`text/plain; version=0.0.4; charset=utf-8`) e OpenMetrics 1.0 (`application/openmetrics-text; version=1.0.0; charset=utf-8`) conforme cabeçalho `Accept`, com ordenação determinística de famílias/séries e escaping estrito de valores de label.
- **Proteção do Postgres no scrape e monotonicidade (D7):**
  - Métricas de processo do `orq servidor` (requisições HTTP/RPC, enriquecedor HTTP de GitLab/GitHub/Taiga, duração/erros de scrape, uptime e `orq_servidor_info`) são atualizadas em memória em tempo real.
  - A coleta agregada no PostgreSQL usa cache curto em memória com coalescing (`singleflight`), TTL configurável por `ORQ_METRICAS_CACHE_TTL` (padrão `15s`, mínimo `1s`) e timeout dedicado (`5s`), evitando que scrapes paralelos ou frequentes pressionem o banco.
  - Contadores e histogramas derivados do Postgres são calculados sobre o acumulado histórico total (monotônicos entre reinícios do `orq servidor`), preservando a semântica de `rate()`/`increase()` em PromQL e MetricsQL. Gauges refletem o estado instantâneo atual.

## Política de cardinalidade e privacidade

- **Labels estritamente proibidos em `/metrics` (D4):** `us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`, `dono_id`, `maquina` e `classe_causa` livre.
- **Labels permitidos:** apenas dimensões de baixa cardinalidade e enums fechados (`projeto`, `autorizacao_ate`, `papel`, `harness`, `modelo`, `esforco`, `forja`, `backend`, `estado`, `status`, `tipo`, `fase`, `categoria`, `severidade`, `natureza`, `estagio`, `resultado`, `causa_retorno`, `faixa`, `sinal`, `subsistema`, `origem`, `integracao`, `rota`, `classe_status`).
- **Controle de explosão em histogramas (D4):** `orq_execucao_duracao_segundos` usa `(papel, harness, modelo, esforco)` **sem** multiplicar por `projeto`.
- **Saúde de máquinas e daemons sem identificador de host (D4):** contadores e gauges de máquinas e daemons são agregados para a instalação, sem label `maquina` nem `usuario`.
- **Privacidade transversal:** texto de prompt, saídas de worker, tokens, nomes de pane e nomes de workspace do Herdr nunca são gravados nas novas tabelas de telemetria nem expostos em `/metrics`, `/estatisticas`, na API de estatísticas ou nos logs.

## Catálogo mínimo de métricas `/metrics`

Prefixo único `orq_` (D7):

### 1. Tempos de execução e latências
- `orq_onda_duracao_segundos` (histograma) — labels: `projeto`, `autorizacao_ate`. Duração total de ondas encerradas (`criada_em` → `encerrada_em`).
- `orq_us_ciclo_duracao_segundos` (histograma) — labels: `projeto`. Duração total de ciclos completos de US (início → conclusão comprovada).
- `orq_execucao_duracao_segundos` (histograma) — labels: `papel`, `harness`, `modelo`, `esforco` (sem `projeto`). Duração de execuções/rodadas por papel (`planejamento`, `implementacao`, `revisao`) a partir de `telemetria_evento` e `worker_sessao`.
- `orq_ci_duracao_segundos` (histograma) — labels: `projeto`, `forja`, `resultado`. Duração de pipelines observadas em `ci_observacao`.

### 2. Ociosidade e esperas
- `orq_pendencias_abertas` (gauge) — labels: `projeto`, `tipo`, `estado` (`aberta`, `respondida`). Contagem atual de pendências não resolvidas.
- `orq_pendencia_aberta_idade_max_segundos` (gauge) — labels: `projeto`, `tipo`. Maior idade atual entre pendências abertas sem resolução.
- `orq_pendencia_espera_segundos` (histograma) — labels: `projeto`, `tipo`, `fase` (`ate_resposta`, `ate_resolucao`, `resposta_ate_resolucao`). Tempos de espera humana medidos em `pendencia`.
- `orq_workers_ocioso_max_segundos` (gauge) — labels: `backend`, `harness`. Maior duração de ociosidade atual entre workers ativos em `idle`/`parado` (`worker_sessao.ocioso_desde` / `acompanhamento_observacao_estado.parado_desde`).
- `orq_us_em_espera` (gauge) — labels: `projeto`, `categoria` (`pendencia`, `ci`, `tecnica`, `revisao`, `merge`, `outro`). US atualmente em espera em ondas abertas.
- `orq_espera_tecnica_abertas` (gauge) — labels: `projeto`. Esperas técnicas vigentes (`espera_tecnica` sem `encerrada_em`).

### 3. Qualidade e rodadas
- `orq_revisoes_rodadas_total` (counter) — labels: `projeto`, `resultado`, `causa_retorno` (enum fechado ou `nenhuma`). Rodadas de revisão registradas em `revisao_rodada`.
- `orq_revisoes_achados_total` (counter) — labels: `projeto`, `severidade` (`bloqueante`, `serio`, `menor`). Achados acumulados em `revisao_achado` / `revisao_rodada`.
- `orq_revisoes_recorrencias_total` (counter) — labels: `projeto`, `natureza` (`tecnica`, `decisao_humana`), `estagio`. Episódios de recorrência em `revisao_classe_decisao`.
- `orq_revisoes_trocas_executor_total` (counter) — labels: `projeto`. Escaladas com troca de executor (`estagio = 'troca_executor'` ou `escalada_tecnica_json`).
- `orq_us_aprovacoes_total` (counter) — labels: `projeto`, `faixa` (`primeira_rodada`, `multiplas_rodadas`). Ciclos aprovados na 1ª rodada vs múltiplas rodadas (permite derivar a taxa exata via PromQL/MetricsQL).
- `orq_us_rodadas_ate_aprovacao` (histograma) — labels: `projeto`. Distribuição de rodadas até aprovação por ciclo.

### 4. Saúde operacional dos runtimes, daemon e servidor
- `orq_ondas_ativas` (gauge) — labels: `projeto`. Ondas atualmente abertas.
- `orq_us_total` (gauge) — labels: `projeto`, `status` (`wait`, `plan`, `exec`, `rev`, `done`). US em ondas abertas por status.
- `orq_workers_ativos` (gauge) — labels: `backend` (`herdr`, `hc`), `harness`, `estado` (`working`, `idle`, `blocked`, `done`, `error`, `desconhecido`). Workers ativos em `worker_sessao`.
- `orq_worker_envios_total` (counter) — labels: `backend`, `sinal` (`entregue`, `entregue_timeout`, `nao_confirmado`, `recusado_bloqueado`, `sumiu`, `erro_backend`, `uso`, `nao_suportado`). Tentativas de `orq worker enviar` registradas em `worker_envio_evento`.
- `orq_maquinas_total` (gauge) — labels: `estado` (`online`, `offline`). Máquinas registradas derivadas de `ultimo_heartbeat` e `ORQ_OFFLINE_APOS`.
- `orq_daemon_reinicios_total` (counter) — sem labels. Total acumulado de instâncias distintas de `orq daemon` iniciadas (`daemon_instancia`).
- `orq_daemon_erros_total` (counter) — labels: `subsistema` (`herdr`, `pendencias`, `ci`, `limpeza`, `specs`, `acompanhamento`, `wakeup`, `canal`, `heartbeat`). Erros acumulados reportados pelos daemons.
- `orq_integracao_chamadas_total` (counter) e `orq_integracao_duracao_segundos` (histograma) — labels: `origem` (`servidor`, `daemon`), `integracao` (`gitlab`, `github`, `taiga`, `herdr`, `hc`), `resultado` (`ok`, `erro`). Chamadas e latências de integrações externas medidas no servidor (memória) e reportadas pelos daemons (banco).
- `orq_servidor_http_requisicoes_total` (counter) e `orq_servidor_http_duracao_segundos` (histograma) — labels: `rota` (padrão do mux, nunca URL crua), `classe_status` (`2xx`, `3xx`, `4xx`, `5xx`).
- `orq_servidor_uptime_segundos` (gauge), `orq_servidor_info` (gauge=1 com `versao`, `schema`, `api`), `orq_metricas_scrape_duracao_segundos` (histograma) e `orq_metricas_scrape_erros_total` (counter).

## Persistência aditiva e instrumentação de `orq worker` e `orq daemon`

- **Migration `0039_observabilidade_metricas.sql` (D8):** estritamente aditiva (`-- orq:leitor-minimo 17`, `-- orq:escritor-minimo 37`):
  - `worker_envio_evento`: grava tentativas de `orq worker enviar` (sucessos e falhas) sem texto de prompt nem saída, fora do diário da onda.
  - `daemon_instancia`: registra cada processo `orq daemon` por `instancia_uid` único (`UNIQUE`), `dono_id`, `maquina_id`, `versao`, `iniciado_em`, `ultimo_reporte_em` (idempotente em retentativas).
  - `daemon_telemetria`: armazena deltas idempotentes por `(instancia_uid, seq)` com erros por `subsistema` e contadores + buckets fixos de latência por `(integracao, resultado)`, fora do diário da onda.
- **Reporte *best-effort* em `orq worker enviar` (D3, D8):** registra `RegistrarEnvioWorker` com timeout curto tanto em sucesso quanto em falhas (`nao_confirmado`, `recusado_bloqueado`, `sumiu`, `erro_backend`), nunca alterando exit codes, nunca bloqueando o caminho quente quando `Store == nil`, servidor offline ou versão anterior da API.
- **Reporte *best-effort* em `orq daemon` (D3, D8):** acumula em memória erros por subsistema e histograma/contagens de chamadas locais (Herdr, `hc`, `glab`, `gh`, `taiga`) e envia deltas periodicamente via `ReportarTelemetriaDaemon`, mantendo compatibilidade retroativa com servidores/daemons antigos.
- **API `v30` (D8):** sobe `api.Versao` de `29` para `30`, preservando a janela móvel em `internal/api/compat.go`. Novos métodos na interface `api.Central`: `RegistrarEnvioWorker`, `ReportarTelemetriaDaemon` e `ConsultarEstatisticasConsolidadas`, além da rota REST `GET /api/v1/estatisticas` (Bearer OIDC ou token de máquina).

## Estatísticas consolidadas: CLI, API e Central Web

- **Consulta única na Store (`ConsultarEstatisticasConsolidadas`):** aceita filtros `projeto`, `onda`, `de` e `ate` (padrão últimos `30d` quando `de`/`ate`/`onda` são omitidos), devolvendo os 4 blocos consolidados (Tempos P50/P90, Ociosidade e Espera Humana, Qualidade e Rodadas, Saúde Operacional) com contagem de amostras e lacunas explícitas (sem inventar zeros onde não há amostra).
- **Papéis (D5, D8):**
  - **Desenvolvedor:** vê apenas o recorte das próprias ondas, US, pendências, workers e máquinas/daemons (sem métricas globais do processo do servidor).
  - **Gerente:** vê toda a operação, podendo filtrar por projeto, onda e período, incluindo saúde global do servidor e das integrações.
- **CLI (`orq metricas resumo`):** novo subcomando sob `orq metricas` com `--projeto`, `--onda`, `--de` e `--ate`, saída JSON fora de terminal e resumo legível em terminal. Todos os comandos atuais (`orq metricas`, `orq metricas consumo`, `orq metricas acompanhamento`, `orq ci metricas`) permanecem compatíveis.
- **Central Web (`GET /estatisticas`) (D5, D8):**
  - Link **Estatísticas** no cabeçalho/menu da conta em `internal/web/tmpl/base.html`, ao lado de `Máquinas` e `Tokens de máquina` (`Ativa == "estatisticas"`, `aria-current="page"`). A faixa de abas principal (`Todos`, projetos, `Ondas`, `Pendências`) não muda.
  - Renderização 100% server-side em `html/template`, conforme a CSP (nenhum `<script>` nem `style=` inline).
  - Filtros GET por período rápido (`7d`, `30d`, `90d`) ou intervalo `de`/`ate`, `projeto` e `onda`, exibindo cartões de resumo e tabelas para os 4 blocos. Nome de pane e workspace do Herdr nunca aparecem na página.

## Documentação e implantação do scrape (VictoriaMetrics / Prometheus)

- **Documentação no `BasisTI/orq` (D6):** criar `docs/observabilidade.md` e atualizar `README.md` documentando as variáveis (`ORQ_METRICAS_ESCUTA`, `ORQ_METRICAS_TOKEN`, `ORQ_METRICAS_CACHE_TTL`), o catálogo `orq_*`, política de cardinalidade, exemplos prontos de `VMPodScrape` / `VMServiceScrape` (VictoriaMetrics Operator), `scrape_configs` (Prometheus / vmagent) e consultas PromQL/MetricsQL recomendadas.
- **Implantação em `argocd-apps` ao final da implementação (D6):** concluída a implementação no `BasisTI/orq`, abrir a User Story correspondente no projeto `argocd-apps` no Taiga e preparar a MR pronta em `argocd-apps` (`manifests/orq/`) abrindo a porta interna de métricas e criando o objeto de scrape do VictoriaMetrics vinculada à US recém-aberta e à imagem publicada do `orq`.

## Critérios de aceite

1. **Exposição e segurança do `/metrics` (D2):** o `orq servidor` só abre `/metrics` quando `--escuta-metricas` / `ORQ_METRICAS_ESCUTA` está definido (desligado por padrão), em listener HTTP dedicado separado da porta principal (`8377`), atendendo somente `GET`/`HEAD /metrics` (`404` nas demais rotas, `405` noutros métodos); quando `ORQ_METRICAS_TOKEN` está definido, exige `Authorization: Bearer <token>` comparado em tempo constante (`401` sem repetir o segredo em resposta ou log).
2. **Formato OpenMetrics/Prometheus e catálogo mínimo `orq_*` (D1, D4, D7):** `/metrics` responde em formato texto Prometheus (`text/plain; version=0.0.4; charset=utf-8`) e OpenMetrics 1.0 (conforme `Accept`), com ordenação determinística, escaping rigoroso e cobertura dos 4 grupos: tempos/latências (ondas, US/ciclos, execução por papel/harness/modelo/esforço, CI), ociosidade/esperas (pendências abertas/idade/espera humana, ociosidade de workers, US em espera, esperas técnicas), qualidade/rodadas (rodadas, achados por severidade, recorrências `tecnica` vs `decisao_humana`, trocas de executor, aprovação 1ª rodada vs múltiplas) e saúde operacional (ondas, US, workers ativos por `backend`/`harness`/`estado`, envios/falhas de worker, máquinas online/offline, reinícios/erros de daemon, chamadas/latência de integrações e HTTP do servidor).
3. **Cardinalidade e privacidade (D4):** testes automatizados comprovam que nenhuma série em `/metrics` contém labels proibidos (`us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`, `dono_id`, `maquina`, `classe_causa`), que `orq_execucao_duracao_segundos` não multiplica por `projeto`, e que nenhum texto de prompt, segredo ou nome de pane/workspace aparece em `/metrics`, `/estatisticas`, na API de estatísticas ou nos logs.
4. **Proteção do banco e monotonicidade no scrape (D7):** a leitura agregada do Postgres em `/metrics` usa cache em memória com coalescing (`singleflight`), TTL configurável via `ORQ_METRICAS_CACHE_TTL` (padrão `15s`) e timeout dedicado; contadores e histogramas derivados do banco são monotônicos entre reinícios do servidor; métricas em processo (HTTP e enriquecedor HTTP do servidor) refletem requisições em tempo real.
5. **Persistência aditiva, instrumentação best-effort e compatibilidade (D3, D8):** migration `0039_observabilidade_metricas.sql` (`-- orq:leitor-minimo 17`, `-- orq:escritor-minimo 37`) cria `worker_envio_evento`, `daemon_instancia` e `daemon_telemetria`; `orq worker enviar` reporta sucessos e falhas (`nao_confirmado`, `recusado_bloqueado`, `sumiu`, `erro_backend`) em best-effort sem alterar exit codes nem bloquear quando a Central está offline; `orq daemon` reporta reinícios (`instancia_uid`), erros por subsistema e latências locais de integrações de forma idempotente e best-effort; `api.Versao` sobe para `30` preservando a janela móvel de compatibilidade.
6. **Estatísticas consolidadas via CLI e API (D1, D5, D8):** `orq metricas resumo` (`--projeto`, `--onda`, `--de`, `--ate`) e `GET /api/v1/estatisticas` (além do RPC `ConsultarEstatisticasConsolidadas`) devolvem os 4 blocos consolidados com P50/P90, amostras e lacunas explícitas, respeitando papéis (Desenvolvedor vê apenas o recorte próprio; Gerente vê toda a operação) e mantendo compatíveis os comandos existentes (`orq metricas`, `orq metricas consumo`, `orq metricas acompanhamento`, `orq ci metricas`).
7. **Página `/estatisticas` na Central Web (D1, D5, D8):** link **Estatísticas** no cabeçalho/menu da conta (ao lado de `Máquinas` e `Tokens de máquina`, preservando a faixa de abas), renderizada server-side em conformidade com a CSP (zero `<script>`/`style=` inline), com filtros GET por período, projeto e onda, respeitando papéis Desenvolvedor/Gerente, sem nome de pane nem workspace, e com CSS/contraste validados (`scripts/build-frontend.sh` e `npm run contraste` se houver alteração de estilos).
8. **Testes e documentação de scrape (D6, D7):** testes cobrindo cálculo de métricas, formato OpenMetrics/Prometheus, cardinalidade, proteção do listener de métricas, reporte best-effort de worker e daemon, papéis na CLI/API/Web e ausência de vazamento; `go build ./cmd/orq`, `go vet ./...`, `go test -race ./...` e `gofmt -l .` verdes; documentação (`docs/observabilidade.md` e `README.md`) com exemplos prontos de `VMPodScrape`/`VMServiceScrape`, `scrape_configs` (Prometheus/vmagent), env vars e consultas PromQL/MetricsQL.
9. **Implantação no `argocd-apps` ao fim da implementação (D6):** ao concluir a implementação no `BasisTI/orq`, abrir a US correspondente no projeto `argocd-apps` no Taiga e preparar a MR pronta em `argocd-apps` (`manifests/orq/`) habilitando a porta interna de métricas e o objeto de scrape do VictoriaMetrics.

## Decisões

[decisoes.md](decisoes.md).
