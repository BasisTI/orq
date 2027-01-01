# Plano — TG-195

Spec: [spec.md](spec.md). Decisões: [decisoes.md](decisoes.md). Base `main` (inclui US #192 / schema 38 / API v29).

## Passos

1. **Migration Postgres (`internal/central/migrations/0039_observabilidade_metricas.sql`):** criar de forma estritamente aditiva (`-- orq:leitor-minimo 17`, `-- orq:escritor-minimo 37`) as tabelas `worker_envio_evento`, `daemon_instancia` e `daemon_telemetria`, com índices para leitura agregada por período, projeto/onda, dono e máquina.
2. **Store — ingestão e consultas agregadas (`internal/central/observabilidade.go`, `internal/central/estatisticas.go`):**
   - Implementar `RegistrarEnvioWorker` e `ReportarTelemetriaDaemon` (fora do diário, idempotentes por `(instancia_uid, seq)`, validando tamanhos/enums e nunca armazenando texto de prompt ou segredo).
   - Implementar `ColetarMetricasPrometheus` (consulta global de baixa cardinalidade, respeitando estritamente a política de labels de D4: sem `us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`/`dono_id`, `maquina` nem `classe_causa` livre; `orq_execucao_duracao_segundos` sem `projeto`) cobrindo os 4 blocos.
   - Implementar `ConsultarEstatisticasConsolidadas` (filtros `projeto`, `onda`, `de`, `ate`, padrão `30d`), aplicando `condicaoDono` (Desenvolvedor vs Gerente), calculando percentis P50/P90, amostras e lacunas explícitas.
3. **API `v30` (`internal/api/api.go`, `internal/api/metodos.go`, `internal/api/servidor.go`, `internal/api/compat.go`):** subir `api.Versao` para `30`, preservar a janela móvel de compatibilidade, registrar os métodos `RegistrarEnvioWorker`, `ReportarTelemetriaDaemon` e `ConsultarEstatisticasConsolidadas`, e expor `GET /api/v1/estatisticas` em `internal/web/unificado.go`.
4. **Pacote de métricas e expositor OpenMetrics/Prometheus (`internal/metricas/`):**
   - Implementar serializador texto compatível com Prometheus (`0.0.4`) e OpenMetrics (`1.0.0`) com ordenação determinística, escaping de labels e histogramas com buckets explícitos (sem novas dependências externas no `go.mod`).
   - Implementar coletor em processo para requisições HTTP/RPC do `orq servidor`, chamadas/latências do enriquecedor HTTP (`internal/enriquecer/servidor.go`), `uptime`, `info` e estatísticas do próprio scrape.
   - Implementar cache curto com coalescing (`singleflight`), TTL configurável (`ORQ_METRICAS_CACHE_TTL`, padrão `15s`) e timeout dedicado (`5s`) para o snapshot agregado do Postgres.
   - Implementar handler dedicado (`GET`/`HEAD /metrics`, `404` nas demais rotas, `405` noutros métodos) com verificação opcional em tempo constante de `ORQ_METRICAS_TOKEN` (`Authorization: Bearer`).
5. **Listener dedicado no `orq servidor` (`internal/cli/servidor.go`, `internal/web/web.go`, `internal/web/unificado.go`, `internal/enriquecer/servidor.go`):**
   - Adicionar `--escuta-metricas` / `ORQ_METRICAS_ESCUTA` (desligado por padrão), `ORQ_METRICAS_TOKEN` e `ORQ_METRICAS_CACHE_TTL`, subindo o segundo `http.Server` com encerramento coordenado no `ctx.Done()`.
   - Instrumentar middleware HTTP em `internal/web/web.go` (usando padrão de rota do mux, nunca URL crua) e o cliente HTTP do enriquecedor em `internal/enriquecer/servidor.go` (`gitlab`, `github`, `taiga`).
6. **Instrumentação *best-effort* em `orq worker` e `orq daemon`:**
   - Em `internal/worker/servico.go` (e `internal/worker/resolver.go` / `contrato.go` se necessário): reportar `RegistrarEnvioWorker` em sucesso e em falhas (`nao_confirmado`, `recusado_bloqueado`, `sumiu`, `erro_backend`, etc.) com timeout curto e sem afetar exit code nem caminho quente offline.
   - Em `internal/enriquecer/daemon.go`, `internal/enriquecer/enriquecedor.go` e `internal/enriquecer/fontes.go`: gerar `instancia_uid` no boot do daemon, contabilizar erros por subsistema e durações de consultas locais (`herdr`, `hc`, `gitlab`, `github`, `taiga`) e enviar deltas idempotentes via `ReportarTelemetriaDaemon` com degradação silenciosa frente a servidores antigos ou indisponíveis.
7. **CLI (`internal/cli/revisao.go` ou `internal/cli/estatisticas.go`):** adicionar `orq metricas resumo` (`--projeto`, `--onda`, `--de`, `--ate`) consumindo `ConsultarEstatisticasConsolidadas`, com saída JSON fora de tty e tabela legível no terminal, mantendo os subcomandos existentes intactos.
8. **Central Web (`internal/web/estatisticas.go`, `internal/web/tmpl/estatisticas.html`, `internal/web/tmpl/base.html`, `internal/web/web.go`, `internal/web/fonte.go`, CSS se necessário):**
   - Registrar `GET /estatisticas` e adicionar o link **Estatísticas** no cabeçalho/menu da conta em `base.html` ao lado de `Máquinas` e `Tokens de máquina` (sem alterar a faixa de abas).
   - Renderizar server-side os 4 blocos com filtros GET (`periodo`, `de`, `ate`, `projeto`, `onda`), respeitando CSP (zero `<script>`/`style=` inline) e papéis (Desenvolvedor vs Gerente), sem nome de pane nem workspace.
   - Se editar `internal/web/frontend/input.css`, rodar `scripts/build-frontend.sh` e `npm run contraste` e commitar `internal/web/estatico/`.
9. **Documentação no `BasisTI/orq` (`docs/observabilidade.md`, `README.md`, `AGENTS.md` se pertinente):** documentar variáveis, catálogo `orq_*`, política de cardinalidade, `orq metricas resumo`, `/estatisticas`, exemplos prontos de `VMPodScrape`/`VMServiceScrape`, `scrape_configs` (Prometheus/vmagent) e consultas PromQL/MetricsQL.
10. **Pós-implementação — US e MR no `argocd-apps` (D6):** ao concluir a implementação no `BasisTI/orq`, abrir a US correspondente no projeto `argocd-apps` no Taiga e preparar a MR pronta em `argocd-apps` (`manifests/orq/`) abrindo a porta interna de métricas e criando o objeto de scrape do VictoriaMetrics (vinculada à US criada e à imagem publicada de `BasisTI/orq`).

## Testes

- **Formato e catálogo `/metrics`:** validar parser/sintaxe Prometheus `0.0.4` e OpenMetrics `1.0.0`, ordenação determinística, escaping de labels, presença das famílias `orq_*` dos 4 blocos e monotonicidade dos contadores/histogramas derivados do Postgres após reinício simulado do servidor.
- **Cardinalidade e privacidade:** varredura automatizada em todas as séries de `/metrics` confirmando ausência de labels proibidos (`us`, `onda_id`, `pane`, `workspace`, `sessao`, `pr_url`, `usuario`, `dono_id`, `maquina`, `classe_causa`), ausência de `projeto` em `orq_execucao_duracao_segundos`, e varredura no HTML de `/estatisticas`, JSON da API e logs confirmando ausência de nomes de pane/workspace, prompts e `ORQ_METRICAS_TOKEN`.
- **Segurança do listener dedicado:** `/metrics` desligado por padrão (não responde na porta principal `8377`), listener dedicado responde `200` em `GET`/`HEAD /metrics`, `404` em outras rotas, `405` em `POST`, e com `ORQ_METRICAS_TOKEN` exige Bearer válido (`401` sem ou com token errado).
- **Cache e concorrência no scrape:** múltiplas requisições concorrentes em `/metrics` dentro do TTL executam apenas uma leitura no Postgres (`singleflight`) e respeitam atualização após expirar o TTL.
- **Instrumentação *best-effort* e compatibilidade:** `orq worker enviar` registra sucessos e falhas (`nao_confirmado`, `recusado_bloqueado`, `sumiu`) sem mudar exit code nem falhar com Central offline; `orq daemon` reporta `instancia_uid` (reinícios) e deltas idempotentes sem duplicar em retries e sem falhar contra servidor antigo; testes de compatibilidade da janela móvel da API `v30` e migration `0039`.
- **CLI, API e Web (`/estatisticas`):** testes com papéis Desenvolvedor (isolamento de dono e ocultação de agregados globais do servidor) vs Gerente (visão global), filtros por período/projeto/onda, lacunas explícitas e conformidade CSP.
- **Verificação da suíte:** `go build ./cmd/orq`, `go vet ./...`, `go test -race ./...`, `gofmt -l .` (vazio) e, se houver edição de CSS, `scripts/build-frontend.sh` + `npm run contraste`.
