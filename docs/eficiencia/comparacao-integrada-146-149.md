# Validação integrada das metas de eficiência operacional (#146–#149)

Este documento registra a medição equivalente executada em `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` (`internal/acompanhamento/medicao_t14_test.go`) frente à linha de base da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`) e o estado honesto de comprovação das metas conjuntas (**-50% em caracteres operacionais retornados** e **-30% em chamadas de ferramentas do coordenador**).

## 1. Resumo do veredito oficial (`central.CompararConsumo`)

- **Recorte controlado equivalente com binários reais (`orq-v15` vs `orq-v19`) e ferramentas simuladas executáveis (R4):** `central.CompararConsumo` retornou **`parcial`**:
  - `invocacoes_coordenador`: **`conclusiva`**, `23 → 12` (**-47,83%**, atinge a meta de -30% no recorte controlado).
  - `chars_resposta_total`: **`conclusiva`**, `98.795 → 41.020` (**-58,48%**, atinge a meta de -50% no recorte controlado).
  - `tempo_ocupado_ms`: **`conclusiva`**, `730 ms → 1.499 ms` (**+105,34%**, pois `orq onda acompanhar` mantém a CLI aberta em espera longa enquanto o v15 sai imediatamente em cada polling).
  - `tokens_entrada` / `tokens_saida`: **`inconclusiva`** (`null`, sem turno real de LLM).
- **Onda real com agentes LLM em produção:** ainda **não executada** neste ambiente automatizado (sem tokens reais de modelo); as metas sobre tokens permanecem **`inconclusiva`**.

## 2. Preservação da linha de base histórica da #146

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) permanecem preservados sem alteração em `internal/consumo/cenarios_test.go`.

## 3. Medição equivalente ponta a ponta (`orq-v15` vs `orq-v19`, R4)

Ambos os lados executam em bancos PostgreSQL descartáveis e servidores HTTP isolados com ambiente mínimo explícito (B8), sobre o mesmo conjunto de 3 US (`["orq/201", "orq/202", "orq/203"]`), mesma dependência (`203 -> 201`), mesma autorização (`mr-pronta`), mesmas 3 pendências assíncronas com 3/3 respostas verificadas, e ferramentas simuladas executáveis gravando em diário externo independente (`diario-externo.jsonl`), desde o despacho até a validação e aplicação do parecer de saída de 3 revisões independentes (`gemini` vs `gpt`):

| Indicador (roteiro equivalente R4) | Referência (`orq-v15` real) | Candidato (`orq-v19` real) | Variação (`CompararConsumo`) | Status do indicador |
|---|---:|---:|---:|---|
| `invocacoes_coordenador` | 23 | 12 | -47,83% | **`conclusiva`** |
| `chars_resposta_total` | 98.795 | 41.020 | -58,48% | **`conclusiva`** |
| `tempo_ocupado_ms` (relógio real) | 730 ms | 1.499 ms | +105,34% | **`conclusiva`** |
| `custo_confirmacao_http_us` (medição isolada via `api.Cliente`) | — | 4.674 µs | — | medido via HTTP/RPC + controle negativo sem confirmação |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | — | **`inconclusiva`** (sem LLM real) |
| `revisoes` (exigidas / realizadas / independentes) | 3 / 3 / 3 | 3 / 3 / 3 | 100% | `qualidade_completa_verificavel = true` (derivada pela Store) |

- **Auditoria total de eventos e perda:** 7/7 eventos produzidos na Store (3 `pendencia_respondida`, 3 `relatorio_entregue`, 1 `dependencia_satisfeita`) conferidos por `evento_uid` contra os entregues e confirmados pelo consumidor (`cursor = 7/7`, `0` pendentes, `eventos_perdidos = 0`; latências de pendências `[1726 ms, 1529 ms, 1367 ms]`).
- **Controles negativos comprovados (4/4):** bloqueio de `orq/203` antes de `orq/201`, recusa `familia_conflitante`, recusa de falso aceite (`Veredito: com` truncado rejeitado no validador e na Store com zero crédito) e recusa de PR alheia (`pull/999` com mesmo SHA).
- **Diário externo independente de subprocessos:**
  - Referência (`orq-v15`): `herdr=12`, `forja=3`, `git=3`, `seletor=6`, `validador=6`.
  - Candidato (`orq-v19` + `#148` completo com controles negativos e transição de saída): `herdr=66`, `forja=13`, `git=15`, `seletor=7`, `validador=11`.

## 4. Histórico das medições anteriores (preservado para rastreabilidade)

- **R2 (`fae5452`):** `orq-v15` `142` invocações / `278.492` chars (inflado por erro de `--texto` e `--us` repetido no v15) vs `orq-v19` `4` / `15.185` (`inconclusiva`).
- **R3 (`4c2007e`):** `orq-v15` corrigida `18` invocações / `106.085` chars / `451 ms` vs `orq-v19` `4` / `15.185` / `1.218 ms` (recortes assimétricos sem ciclo `#148` capturado no transcript nem aplicação real do parecer de saída; `inconclusiva`).

## 5. Errata C9 (`TestMedicaoComparavelAntesDepois147C9`)

Na R3, `TestMedicaoComparavelAntesDepois147C9` foi reportado incorretamente como aprovado quando na verdade pulou (`SKIP`, `0.00s`) sem `ORQ_TEST_BIN_V15` (classificação correta: `nao_alcancou_etapa_alvo`) e falha com saída `4` (`cliente_desatualizado`: API 15 contra servidor API 19 com janela `17..19`) quando executado com `ORQ_TEST_BIN_V15` da base `3e3c44b6`. O piso da API 17..19 permanece inalterado; o comportamento de C9 com e sem `ORQ_TEST_BIN_V15` está documentado nos logs da R4.
