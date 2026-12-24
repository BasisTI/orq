# Validação integrada das metas de eficiência operacional (#146–#149)

Este relatório consolida a medição comparável das quatro entregas da onda de eficiência operacional (**#146**, **#147**, **#148** e **#149**) contra a linha de base da primeira entrega (**#146**, commit `3e3c44b64a1025f3879fb9ee3db88e8bed235761`), reproduzível por `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` em `internal/acompanhamento/medicao_t14_test.go`.

## 1. Preservação da linha de base histórica da #146

As entradas históricas em `docs/eficiencia/linha-de-base-v1.json` permanecem intactas e marcadas com `revalidacao_pendente = true` e `cobertura_minima_ok = false`. Conforme `central.CompararConsumo`, qualquer comparação direta contra elas permanece **`inconclusiva`** com `variacao_pct = null`:

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) continuam validados em `internal/consumo/cenarios_test.go` sem alteração.

## 2. Comparação executada via CLI real + `orq servidor` HTTP real (3 US)

Ambos os fluxos executam o binário real `orq` via `exec.Command` contra instâncias isoladas de `orq servidor` HTTP e bancos PostgreSQL descartáveis, com tempos reais de relógio de parede (`time.Now`), stdout/stderr e exit codes reais, confirmação de cursor contabilizada no custo do candidato (`--confirmar`), e qualidade derivada exclusivamente das ações de reserva, conferência de despacho (`gemini`) e revisão independente (`gpt`) executadas dentro do próprio cenário (mesmas 3 US: `orq/201` e `orq/202` independentes, `orq/203` dependente de `orq/201`; mesmas fases `despacho`, `espera`, `revisao`; mesmo limite `mr-pronta`; mesma carga assíncrona real de 3 pendências respondidas):

| Indicador | Referência (CLI pré-#146) | Integrado (#146–#149) | Delta | Redução (antes de arredondar) | Meta | Situação |
|---|---:|---:|---:|---:|---:|---|
| `invocacoes_coordenador` | 30 | 15 | -15 | **50,00%** | >= 30% | **Cumprida** (`conclusiva`) |
| `chars_resposta_total` | 144.775 | 24.133 | -120.642 | **83,33%** | >= 50% | **Cumprida** (`conclusiva`) |
| `tempo_ocupado_ms` (real) | 1.272 ms | 725 ms | -547 ms | **43,00%** | — | Medido em relógio real (`conclusiva`) |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | `null` | — | Separado | `inconclusiva` (execução CLI sem LLM; não fabricado) |
| `cobertura_revisao_independente` | 100% (3/3) | 100% (3/3) | 0 | — | 100% | **Cumprida** (`qualidade_completa_verificavel = true`) |
| `regressoes` | 0 | 0 | 0 | — | 0 | **Cumprida** |
| `falsos_aceites` | 0 | 0 | 0 | — | 0 | **Cumprida** (T13: 0 inválidos aceitos) |

## 3. Métricas internas e auditoria de eventos (#149)

- **Chamadas internas observadas:** `chamadas_herdr = 1` (produtor real sobre `fakeHerdrObs`), `eventos_emitidos = 3`, `eventos_perdidos = 0` (comparados contra lista independente de 3 ocorrências injetadas com timestamps reais).
- **Latência de entrega observada (amostra real da execução):** `[597 ms, 405 ms, 247 ms]` (não congelada como constante em asserções).

## 4. Limites da extrapolação e desvios

- **Tokens:** em execução automatizada da CLI sem modelo LLM em volta, não há `turn_usage` real; portanto `tokens_entrada` e `tokens_saida` permanecem `null` (`inconclusiva`), sem estimativa sintética.
- **Fontes externas:** o servidor HTTP, a CLI, o PostgreSQL e a temporização assíncrona são reais; Herdr e forjas externas permanecem simulados para isolamento de teste.
- **Base histórica:** nenhum ganho sobre `#434`, `#435` ou `#436` é reivindicado enquanto suas entradas permanecerem marcadas com `revalidacao_pendente = true`.
