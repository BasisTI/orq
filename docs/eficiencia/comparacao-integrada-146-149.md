# Validação integrada das metas de eficiência operacional (#146–#149)

Este documento registra a medição executada em `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` (`internal/acompanhamento/medicao_t14_test.go`) e o estado honesto de comprovação das metas conjuntas da onda (**-50% em caracteres operacionais retornados** e **-30% em chamadas de ferramentas do coordenador**) frente à linha de base da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`).

## 1. Estado das metas conjuntas (Critério 4)

**Situação atual: `inconclusiva` (metas conjuntas ainda não comprovadas de ponta a ponta).**

Motivos objetivos registrados sem relaxamento de `central.CompararConsumo`:
1. **Base histórica da #146 pendente:** as entradas históricas em `docs/eficiencia/linha-de-base-v1.json` (`onda-434-inicial`, `onda-435-inicial`, `onda-436-despacho-inicial`) permanecem com `revalidacao_pendente = true` e `cobertura_minima_ok = false`, resultando obrigatoriamente em comparação `inconclusiva` (`variacao_pct = null`).
2. **Ausência de revisão independente real por agentes LLM no teste automatizado:** o cenário automatizado executa binários e servidores HTTP reais (`orq-v15` vs `orq-v19`) em bancos PostgreSQL descartáveis isolados, mas não executa agentes LLM reais realizando implementação, despacho/transição completos em git/forja reais e revisão independente de código por famílias distintas. Sem preencher qualidade sintética a priori, `QualidadeCompletaVerificav` permanece `false` e `central.CompararConsumo` classifica a comparação como **`inconclusiva`**.
3. **Tokens não mensurados sem LLM:** em execução CLI pura sem turno de modelo, `tokens_entrada` e `tokens_saida` permanecem `null` (`inconclusiva`).

## 2. Preservação da linha de base histórica da #146

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) permanecem validados sem alteração em `internal/consumo/cenarios_test.go`.

## 3. Medição automatizada controlada com binários distintos (`orq-v15` vs `orq-v19`)

Execução com `ORQ_TEST_BIN_V15` apontando para o binário real da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`) contra `orq-v19` em servidores HTTP e bancos PostgreSQL isolados, sobre carga assíncrona real de 3 US (`orq/201`, `orq/202` independentes e `orq/203` dependente de `orq/201`):

| Indicador (roteiro controlado CLI+HTTP) | Referência (`orq-v15` real) | Candidato (`orq-v19` real) | Variação aritmética observada | Veredito oficial (`CompararConsumo`) |
|---|---:|---:|---:|---|
| `invocacoes_coordenador` | 142 | 4 | -97,18% | **`inconclusiva`** (sem revisão independente real) |
| `chars_resposta_total` | 278.492 | 15.185 | -94,55% | **`inconclusiva`** (sem revisão independente real) |
| `tempo_ocupado_ms` (relógio real) | 2.631 ms | 1.241 ms | -52,83% | **`inconclusiva`** |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | — | **`inconclusiva`** (CLI sem LLM) |
| `qualidade_completa_verificavel` | `false` | `false` | — | **`inconclusiva`** (não preenchida a priori) |

- **Auditoria de entrega e confirmação:** 3/3 ocorrências injetadas entregues com `evento_uid` conferido, `cursor_confirmado = 3/3` e `0` eventos pendentes na releitura pós-confirmação (`eventos_perdidos = 0`).
- **Custos internos e latência:** `chamadas_herdr = 1`, amostras individuais de latência de entrega `[72 ms, 930 ms, 772 ms]`.

## 4. O que falta para comprovar as metas conjuntas

Executar uma onda real equivalente (ou par de sessões reais com agentes LLM distintos em implementação e revisão, despacho e transição da #148 e acompanhamento da #149) capturando transcripts reais pelo extrator da #146 (`orq consumo importar`) com `cobertura_minima_ok = true`, `qualidade_completa_verificavel = true` e `tokens` reais.
