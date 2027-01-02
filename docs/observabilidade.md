# Observabilidade e métricas do `orq`

O `orq` expõe observabilidade operacional e analítica em três superfícies complementares:

1. **Endpoint `/metrics` (Prometheus / VictoriaMetrics)** no `orq servidor`, em listener HTTP dedicado opcional.
2. **Estatísticas consolidadas via CLI e API** (`orq metricas resumo`, `GET /api/v1/estatisticas` e RPC `ConsultarEstatisticasConsolidadas`).
3. **Página `GET /estatisticas` na Central Web**, acessível pelo menu da conta (ao lado de `Máquinas` e `Tokens de máquina`), renderizada server-side em conformidade com a CSP e o modelo de papéis (`Desenvolvedor` vs `Gerente`).

---

## Endpoint `/metrics`

### Configuração e segurança

O endpoint `/metrics` fica **desligado por padrão** e nunca é exposto na porta principal (`8377`) nem no Ingress público. Para habilitá-lo, defina um listener separado:

| Variável / Flag | Padrão | Descrição |
| --- | --- | --- |
| `--escuta-metricas` / `ORQ_METRICAS_ESCUTA` | *(vazio — desligado)* | Endereço dedicado `<host>:<porta>` ou `unix:<caminho>` (ex.: `0.0.0.0:9090` em Kubernetes ou `127.0.0.1:9100` em host). |
| `ORQ_METRICAS_TOKEN` | *(vazio — sem auth)* | Token Bearer opcional exigido em `Authorization: Bearer <token>` (comparado em tempo constante; `401 Unauthorized` sem repetir o segredo em resposta ou log). |
| `ORQ_METRICAS_CACHE_TTL` | `15s` (mínimo `1s`) | TTL do cache curto em memória com `singleflight` que protege o PostgreSQL contra scrapes paralelos ou frequentes (timeout de coleta no banco: `5s`). |

Regras do listener dedicado:
- Responde apenas `GET /metrics` e `HEAD /metrics`.
- Qualquer outra rota devolve `404 Not Found`.
- Outros métodos HTTP devolvem `405 Method Not Allowed`.
- Negocia `application/openmetrics-text; version=1.0.0; charset=utf-8` quando o cabeçalho `Accept` solicita OpenMetrics, e `text/plain; version=0.0.4; charset=utf-8` por padrão.
- Contadores e histogramas derivados do PostgreSQL são calculados sobre o acumulado histórico total (monotônicos entre reinícios do `orq servidor`), preservando `rate()` e `increase()`.

---

## Política de cardinalidade e privacidade

Para evitar explosão de séries temporais e vazamento de dados operacionais:

- **Labels estritamente proibidos em `/metrics`:** `us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`, `dono_id`, `maquina` e `classe_causa` livre.
- **`orq_execucao_duracao_segundos` não multiplica por `projeto`:** usa exclusivamente `(papel, harness, modelo, esforco)`.
- **Saúde de máquinas e daemons agregada:** sem identificador de host ou usuário.
- **Zero vazamento:** texto de prompt, saídas de worker, tokens, nomes de pane e nomes de workspace do Herdr nunca são gravados em `worker_envio_evento` / `daemon_telemetria` nem expostos em `/metrics`, `/estatisticas`, na API ou nos logs.

---

## Catálogo mínimo `orq_*`

### 1. Tempos de execução e latências
- `orq_onda_duracao_segundos` *(histograma)* — labels: `projeto`, `autorizacao_ate`
- `orq_us_ciclo_duracao_segundos` *(histograma)* — labels: `projeto`
- `orq_execucao_duracao_segundos` *(histograma)* — labels: `papel`, `harness`, `modelo`, `esforco`
- `orq_ci_duracao_segundos` *(histograma)* — labels: `projeto`, `forja`, `resultado`

### 2. Ociosidade e esperas
- `orq_pendencias_abertas` *(gauge)* — labels: `projeto`, `tipo`, `estado` (`aberta`, `respondida`)
- `orq_pendencia_aberta_idade_max_segundos` *(gauge)* — labels: `projeto`, `tipo`
- `orq_pendencia_espera_segundos` *(histograma)* — labels: `projeto`, `tipo`, `fase` (`ate_resposta`, `ate_resolucao`, `resposta_ate_resolucao`)
- `orq_workers_ocioso_max_segundos` *(gauge)* — labels: `backend`, `harness`
- `orq_us_em_espera` *(gauge)* — labels: `projeto`, `categoria` (`pendencia`, `ci`, `tecnica`, `revisao`, `merge`, `outro`)
- `orq_espera_tecnica_abertas` *(gauge)* — labels: `projeto`

### 3. Qualidade e rodadas
- `orq_revisoes_rodadas_total` *(counter)* — labels: `projeto`, `resultado`, `causa_retorno`
- `orq_revisoes_achados_total` *(counter)* — labels: `projeto`, `severidade` (`bloqueante`, `serio`, `menor`)
- `orq_revisoes_recorrencias_total` *(counter)* — labels: `projeto`, `natureza` (`tecnica`, `decisao_humana`), `estagio`
- `orq_revisoes_trocas_executor_total` *(counter)* — labels: `projeto`
- `orq_us_aprovacoes_total` *(counter)* — labels: `projeto`, `faixa` (`primeira_rodada`, `multiplas_rodadas`)
- `orq_us_rodadas_ate_aprovacao` *(histograma)* — labels: `projeto`

### 4. Saúde operacional
- `orq_ondas_ativas` *(gauge)* — labels: `projeto`
- `orq_us_total` *(gauge)* — labels: `projeto`, `status`
- `orq_workers_ativos` *(gauge)* — labels: `backend`, `harness`, `estado`
- `orq_worker_envios_total` *(counter)* — labels: `backend`, `sinal`
- `orq_maquinas_total` *(gauge)* — labels: `estado` (`online`, `offline`)
- `orq_daemon_reinicios_total` *(counter)* — sem labels
- `orq_daemon_erros_total` *(counter)* — labels: `subsistema`
- `orq_integracao_chamadas_total` *(counter)* e `orq_integracao_duracao_segundos` *(histograma)* — labels: `origem` (`servidor`, `daemon`), `integracao` (`gitlab`, `github`, `taiga`, `herdr`, `hc`), `resultado` (`ok`, `erro`)
- `orq_servidor_http_requisicoes_total` *(counter)* e `orq_servidor_http_duracao_segundos` *(histograma)* — labels: `rota`, `classe_status`
- `orq_servidor_uptime_segundos` *(gauge)*, `orq_servidor_info` *(gauge=1)*, `orq_metricas_scrape_duracao_segundos` *(histograma)* e `orq_metricas_scrape_erros_total` *(counter)*

---

## Exemplos prontos de scrape

### VictoriaMetrics Operator — `VMPodScrape`

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMPodScrape
metadata:
  name: orq-servidor
  namespace: orq
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: orq
  podMetricsEndpoints:
    - port: metrics
      path: /metrics
      interval: 30s
      scrapeTimeout: 10s
```

### VictoriaMetrics Operator — `VMServiceScrape` (com token Bearer opcional)

```yaml
apiVersion: operator.victoriametrics.com/v1beta1
kind: VMServiceScrape
metadata:
  name: orq-servidor
  namespace: orq
spec:
  selector:
    matchLabels:
      app.kubernetes.io/name: orq
  endpoints:
    - port: metrics
      path: /metrics
      interval: 30s
      scrapeTimeout: 10s
      authorization:
        type: Bearer
        credentials:
          name: orq-metricas-secret
          key: token
```

### Prometheus / `vmagent` — `scrape_configs`

```yaml
scrape_configs:
  - job_name: orq-servidor
    scrape_interval: 30s
    scrape_timeout: 10s
    metrics_path: /metrics
    static_configs:
      - targets: ["127.0.0.1:9100"]
    # Opcional, quando ORQ_METRICAS_TOKEN estiver definido:
    # authorization:
    #   type: Bearer
    #   credentials_file: /etc/orq/metricas.token
```

---

## Consultas PromQL / MetricsQL recomendadas

```promql
# Taxa de aprovação na 1ª rodada por projeto (últimos 7 dias)
sum by (projeto) (increase(orq_us_aprovacoes_total{faixa="primeira_rodada"}[7d]))
/
clamp_min(sum by (projeto) (increase(orq_us_aprovacoes_total[7d])), 1)

# P90 da duração de execução por papel e modelo (últimas 24h)
histogram_quantile(0.90, sum by (papel, modelo, le) (increase(orq_execucao_duracao_segundos_bucket[24h])))

# Maior idade atual de pendências abertas
max by (projeto, tipo) (orq_pendencia_aberta_idade_max_segundos)

# Taxa de falha de envios de worker por backend (última 1h)
sum by (backend) (increase(orq_worker_envios_total{sinal!="entregue",sinal!="entregue_timeout"}[1h]))
/
clamp_min(sum by (backend) (increase(orq_worker_envios_total[1h])), 1)

# Taxa de erro HTTP 5xx do servidor
sum(rate(orq_servidor_http_requisicoes_total{classe_status="5xx"}[5m]))
/
clamp_min(sum(rate(orq_servidor_http_requisicoes_total[5m])), 1e-9)
```

---

## Estatísticas consolidadas (CLI, API e Central Web)

- **CLI:** `orq metricas resumo [--projeto <slug>] [--onda <id>] [--de YYYY-MM-DD] [--ate YYYY-MM-DD]` (JSON fora de terminal, resumo legível em terminal; padrão últimos 30 dias quando sem filtro de período/onda).
- **API REST:** `GET /api/v1/estatisticas?projeto=&onda=&de=&ate=` (autenticação Bearer OIDC ou token de máquina).
- **Central Web:** `GET /estatisticas` (link **Estatísticas** no cabeçalho/menu da conta), com filtros por período (`7d`, `30d`, `90d` ou `de`/`ate`), projeto e onda.
- **Papéis:** Desenvolvedor vê apenas o próprio recorte; Gerente vê toda a operação.
