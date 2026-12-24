# Validação integrada das metas de eficiência operacional (#146–#149)

Este documento registra a medição executada em `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` (`internal/acompanhamento/medicao_t14_test.go`) e o estado honesto de comprovação das metas conjuntas da onda (**-50% em caracteres operacionais retornados** e **-30% em chamadas de ferramentas do coordenador**) frente à linha de base da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`).

## 1. Estado das metas conjuntas (Critério 4)

**Situação atual: `inconclusiva` (metas conjuntas ainda não comprovadas de ponta a ponta).**

Motivos objetivos registrados sem relaxamento de `central.CompararConsumo`:
1. **Base histórica da #146 pendente:** as entradas históricas em `docs/eficiencia/linha-de-base-v1.json` (`onda-434-inicial`, `onda-435-inicial`, `onda-436-despacho-inicial`) permanecem com `revalidacao_pendente = true` e `cobertura_minima_ok = false`, resultando obrigatoriamente em comparação `inconclusiva` (`variacao_pct = null`).
2. **Ausência de agentes LLM reais no cenário automatizado:** embora o teste automatizado execute binários e servidores HTTP reais (`orq-v15` vs `orq-v19`) em bancos PostgreSQL descartáveis isolados com ambiente mínimo explícito (B8), com sucesso verificado de 3/3 respostas e execução real do ciclo de despacho/transição da #148 (3 despachos de implementação, 3 transições para revisão independente por outra família e 3 pareceres independentes validados por PR/SHA com 3 controles negativos sob adaptadores simulados instrumentados), ele não executa agentes LLM reais operando código e revisão em sessão real. Sem forjar cobertura/qualidade de LLM a priori, `QualidadeCompletaVerificav` permanece `false` no comparador e `central.CompararConsumo` classifica a comparação conjunta como **`inconclusiva`**.
3. **Tokens não mensurados sem LLM:** em execução CLI pura sem turno de modelo, `tokens_entrada` e `tokens_saida` permanecem `null` (`inconclusiva`).

## 2. Preservação da linha de base histórica da #146

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) permanecem validados sem alteração em `internal/consumo/cenarios_test.go`.

## 3. Medição automatizada controlada com binários distintos (`orq-v15` vs `orq-v19`)

Execução isolada (ambiente mínimo explícito, sem variáveis herdadas) com `ORQ_TEST_BIN_V15` apontando para o binário real da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`) contra `orq-v19` em servidores HTTP e bancos PostgreSQL isolados, sobre a mesma onda de 3 US (`orq/201`, `orq/202` independentes e `orq/203` dependente de `orq/201`, autorização `mr-pronta`, 3/3 respostas verificadas por ID com saída 0 em todos os passos):

| Indicador (roteiro controlado CLI+HTTP) | Referência (`orq-v15` real, corrigida) | Candidato (`orq-v19` real) | Variação aritmética observada | Veredito oficial (`CompararConsumo`) |
|---|---:|---:|---:|---|
| `invocacoes_coordenador` | 18 | 4 | -77,78% | **`inconclusiva`** (sem agentes LLM reais) |
| `chars_resposta_total` | 106.085 | 15.185 | -85,69% | **`inconclusiva`** (sem agentes LLM reais) |
| `tempo_ocupado_ms` (relógio real, inclui espera de longo prazo na CLI v19) | 451 ms | 1.218 ms | +170,07% | **`inconclusiva`** (espera ativa bloqueante na CLI) |
| `custo_confirmacao_cursor_us` (medição separada) | — | 2.877 µs | — | medido isoladamente + controle negativo sem confirmação |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | — | **`inconclusiva`** (CLI sem LLM) |
| `qualidade_completa_verificavel` | `false` | `false` | — | **`inconclusiva`** (não preenchida a priori) |

- **Nota de correção da referência v15 (B7):** na medição R2, `--texto` inválido e `--us` repetido geravam falhas na referência v15 e inflavam as consultas até o prazo (`142` invocações / `278.492` chars). Em R3, com lista única de US (`orq/201,orq/202,orq/203`), dependência `203:201`, textos posicionais e verificação obrigatória de saída 0 e 3/3 respostas no estado real, a referência v15 executou `18` invocações (`106.085` chars, `451 ms`).
- **Auditoria independente de entrega e confirmação:** 3/3 ocorrências produzidas na Store comparadas por `evento_uid` contra o conjunto confirmado pelo consumidor (`cursor = 3/3`, `0` pendentes na releitura, `eventos_perdidos = 0`). Controle negativo sem confirmação manteve `cursor = 0` com 3 pendentes.
- **Ciclo `#148` instrumentado (adaptadores simulados, sem LLM real):** 3 despachos de implementação (`gemini`), 3 transições para revisão independente (`gpt` ≠ `gemini`), 3 pareceres independentes validados por PR canônica e SHA, e 3 controles negativos aprovados (bloqueio de `orq/203` antes de `orq/201`, recusa `familia_conflitante` e recusa `pr_divergente_do_despacho`/`pr_divergente_da_mr` para PR alheia com mesmo SHA).
- **Custos internos e latência medidos:** contadores independentes dos adaptadores e métricas na Store conciliados (`chamadas_herdr = 60`, `chamadas_forja_github = 4`, `git = 15`, `validador = 4`); amostras individuais de latência de entrega `[34 ms, 908 ms, 750 ms]`.

## 4. O que falta para comprovar as metas conjuntas

Executar uma onda real equivalente com agentes LLM distintos em implementação e revisão, despacho e transição da #148 e acompanhamento da #149, capturando transcripts reais pelo extrator da #146 (`orq consumo importar`) com `cobertura_minima_ok = true`, `qualidade_completa_verificavel = true` e `tokens` reais.
