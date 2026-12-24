# Validação integrada das metas de eficiência operacional (#146–#149)

Este documento registra a medição equivalente executada em `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` (`internal/acompanhamento/medicao_t14_test.go`) frente à linha de base da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`) e o estado honesto de comprovação das metas conjuntas (**-50% em caracteres operacionais retornados** e **-30% em chamadas de ferramentas do coordenador**).

## 1. Resumo do veredito oficial (`central.CompararConsumo`) — R5

A execução R5 roda o mesmo cenário das 3 US (`orq/201`, `orq/202`, `orq/203`, com `203 -> 201`), mesma autorização `mr-pronta` e os mesmos 3 ciclos de revisão independente (`gemini` executor x `gpt` revisor) em dois executores reais isolados, cada um numa Central PostgreSQL descartável própria:

- **Referência:** binário real `orq-v15` (base conferida `3e3c44b64a1025f3879fb9ee3db88e8bed235761`) com o roteiro manual equivalente: `mr add`, `reserva criar`, `despacho validar`/`conferir`, execução real dos scripts de ferramenta, `us status`, `us revisao`, `us pr-aprovar`, `reserva liberar` e `us status done`, com estado, PRs, revisões e aprovações **aplicados e verificados no próprio servidor v15** (`onda ver`, `us recorrencia` e `metricas consumo` no mesmo servidor).
- **Candidato:** binário real `orq-v19` (mesmo checkout, API 19, schema 32) com `onda contexto`, `despacho executar`/`despacho transicao` reais via CLI, produtor passivo #149 observando o relatório com identidade antes/depois e `onda acompanhar --confirmar` real para entrega/confirmação do cursor. A qualidade é derivada dos efeitos e identidades registrados no mesmo servidor candidato, sem recriá-la em outra Store.

**Resultado oficial da R5 (`orq-v15` real vs `orq-v19` real, medido no log da execução):**

- `central.CompararConsumo` retornou **`parcial`** (recorte equivalente e qualidade completas; restam indicadores inconclusivos de tokens e espera líquida):
  - `invocacoes_coordenador`: **`conclusiva`**, `87 → 21` (**-75,86%**; meta de -30% atingida no recorte controlado).
  - `chars_resposta_total`: **`conclusiva`**, `177.808 → 67.154` (**-62,23%**; meta de -50% atingida no recorte controlado).
  - `tempo_ocupado_ms`: **`conclusiva`**, `2.469 ms → 9.341 ms` (**+278,33%**). O candidato executa mais subprocessos reais por comando consolidado (`herdr-workers` + Herdr, Git, validador) e o relógio real de `despacho executar`/`transicao` e das confirmações CLI é maior; o indicador é registrado sem arredondar para aprovar metas não previstas.
  - `tempo_espera_liquido_ms` / `tokens_entrada` / `tokens_saida`: **`inconclusiva`** (`null`/sem turno LLM real).
- **Qualidade (derivada em cada servidor pela Store, não em outra Store):** `3/3/3` revisões exigidas/realizadas/independentes em ambos os lados, `qualidade_completa_verificavel = true` (`revisoes_com_achados = 3`, sem lacuna de prova independente).
- **Confirmação dentro da CLI:** 6 confirmações HTTP observadas no proxy de instrumentação durante os 6 `onda acompanhar --confirmar` (uma por chamada), soma `26.584 µs`, máximo `5.326 µs`; por fase, `espera = 12.662 µs` e `revisao = 13.921 µs`. Nenhuma confirmação foi feita fora do fluxo da CLI. Os eventos produzidos e confirmados foram auditados por multiconjunto independente: **7/7 eventos, 0 perdidos** (3 `pendencia_respondida`, 3 `relatorio_entregue`, 1 `dependencia_satisfeita`).
- **Latências de reação (amostras reais da execução registrada em log, não congeladas como constante):**
  - Referência: `[43, 40, 40] ms` (injeção → poll de `pend list --respondidas`), P50 `40 ms`, máximo `43 ms`.
  - Candidato: `[48, 32, 31, 31, 32, 41] ms` (injeção → retorno de `onda acompanhar --confirmar`), P50 `32 ms`, máximo `48 ms`.
  - Evento `OcorridoEm` → confirmação HTTP da CLI no candidato: `[1218, 531, 824] ms`, P50 `824 ms`, máximo `1218 ms` (inclui a chamada long-poll/CLI).
- **Custo por fase (invocações/chars/tempo ocupado):**
  - Referência: `despacho 42/98.829/1.209 ms`; `espera 6/50.085/121 ms`; `revisao 39/28.894/1.100 ms`.
  - Candidato: `despacho 5/18.663/3.210 ms`; `espera 3/4.903/110 ms`; `revisao 13/43.588/6.009 ms`.
- **Subprocessos reais (diário externo independente, zero falhas):**
  - Referência (`orq-v15`): `herdr=12`, `forja=3`, `git=3`, `seletor=6`, `validador=6`.
  - Candidato (`orq-v19`): `herdr=84`, `forja=13`, `git=24`, `seletor=7`, `validador=11`.
  - O auditor confere mínimo independente por serviço e por US, rejeita qualquer `exit != 0` e confere a lista independente de eventos esperados; execuções com ferramentas simuladas falhando (antes creditavam erro no R4) agora **falham** a medição, e há regressão permanente para falha, omissão de chamadas/eventos e parecer inválido.
- **Controles negativos comprovados (4/4 no cenário):** bloqueio de `orq/203` antes de `orq/201` concluir (no v15 `onda proxima` e no candidato `despacho plano`), recusa de família conflitante na transição real, recusa de falso aceite (`Veredito: com` truncado no validador e na Store, zero crédito) e recusa de PR alheia (`pull/999` com mesmo SHA). Além disso, o teste permanente `TestRegressaoR5_B7_FalhasEOmissaoDeChamadasNaoCreditam` exercita falha do validador e da forja sem crédito, omissão de evento/serviço/US no auditador e `TestRegressaoR5_B6_ResultadoVigentePorTentativaSubstituicaoEReplay` exercita troca de parecer com interrupção sem crédito.

**Limites honestos desta prova:** os agentes e as forjas/Herdr/Git são simulados por executáveis instrumentados com dados sintéticos (o ambiente automatizado não tem LLM real nem credenciais externas); portanto tokens seguem inconclusivos e a extrapolação para uma onda real com agentes LLM não é afirmada. Os números acima são do cenário controlado equivalente e do log e estão sujeitos à variabilidade de tempos observados.

## 2. Preservação da linha de base histórica da #146

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) permanecem preservados sem alteração em `internal/consumo/cenarios_test.go`. Os valores R4 abaixo são históricos e não substituem a medição R5.

## 3. Medição equivalente em R5 (detalhes de efeitos)

O teste `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` registra:

| Indicador (roteiro equivalente R5) | Referência (`orq-v15` real) | Candidato (`orq-v19` real) | Variação (`CompararConsumo`) | Status |
|---|---:|---:|---:|---|
| `invocacoes_coordenador` | 87 | 21 | -75,86% | **`conclusiva`** |
| `chars_resposta_total` | 177.808 | 67.154 | -62,23% | **`conclusiva`** |
| `tempo_ocupado_ms` (relógio real) | 2.469 ms | 9.341 ms | +278,33% | **`conclusiva`** |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | — | **`inconclusiva`** |
| `revisoes` (exigidas / realizadas / independentes) | 3 / 3 / 3 | 3 / 3 / 3 | 100% | `qualidade_completa_verificavel = true` em cada servidor |
| confirmação HTTP dentro da CLI | — | 6 chamadas, soma 26.584 µs (máx. 5.326 µs; espera 12.662 µs, revisão 13.921 µs) | — | medida no fluxo por proxy |
| eventos auditados (produzidos / confirmados / perdidos) | — | 7 / 7 / 0 | — | multiconjunto independente |

- A referência não abre outra Store para fabricar qualidade: `us revisao`, `us pr-aprovar`, `us status done`, os contratos/conferências de implementação e revisão e as reservas são aplicados no servidor v15 real; o estado final é relido no próprio servidor (`onda ver`, `us recorrencia`, `metricas consumo`).
- O candidato dispara as ações pelo CLI real (sem serializar retornos internos de chamadas Go como comandos do coordenador); o produtor passivo #149 persiste o `relatorio_entregue` com identidade observada antes/depois, e `onda acompanhar --confirmar` confirma dentro da CLI.
- O diário externo de cada lado é lido por auditor independente com mínimo por serviço/US e zero falha; a execução com falhas de ferramentas não emite crédito de qualidade nem passa no auditor.

### Correção das afirmações da R4

A R4 publicava `-47,83%` de chamadas e `-58,48%` de caracteres com qualidade `3/3/3` atribuída à referência sem aplicar os pareceres no servidor v15 e com falhas de ferramentas simuladas creditadas (12/12 e 3/3 na referência; 66/66 e 13/13 no candidato) e resposta JSON construída no teste. Na R5 o roteiro executa os efeitos reais nos dois servidores, mede o custo da confirmação dentro da CLI, rejeita falhas/omissões e deriva a qualidade dos registros de cada servidor; os valores R5 acima são os únicos usados para o critério 4. O tempo ocupado piorou (+278,33%) e permanece registrado sem maquiagem; tokens continuam inconclusivos.

## 4. Histórico das medições anteriores (preservado para rastreabilidade)

- **R4 (`ce9f7443`):** recorte `orq-v15` vs `orq-v19` com `23 → 12` chamadas e `98.795 → 41.020` caracteres; **inválido como prova de qualidade/meta** pelos motivos documentados acima (qualidade da referência recriada em outra Store, respostas sintéticas, falhas creditadas e confirmação medida fora do fluxo). Mantido apenas como histórico.
- **R2 (`fae5452`):** `orq-v15` `142` invocações / `278.492` chars (inflado por erro de `--texto` e `--us` repetido no v15) vs `orq-v19` `4` / `15.185` (`inconclusiva`).
- **R3 (`4c2007e`):** `orq-v15` corrigida `18` invocações / `106.085` chars / `451 ms` vs `orq-v19` `4` / `15.185` / `1.218 ms` (recortes assimétricos sem ciclo `#148` capturado no transcript nem aplicação real do parecer de saída; `inconclusiva`).

## 5. Errata C9 (`TestMedicaoComparavelAntesDepois147C9`)

Na R3, `TestMedicaoComparavelAntesDepois147C9` foi reportado incorretamente como aprovado quando na verdade pulou (`SKIP`, `0.00s`) sem `ORQ_TEST_BIN_V15` (classificação correta: `nao_alcancou_etapa_alvo`) e falha com saída `4` (`cliente_desatualizado`: API 15 contra servidor API 19 com janela `17..19`) quando executado com `ORQ_TEST_BIN_V15` da base `3e3c44b6`. O piso da API 17..19 permanece inalterado; o comportamento de C9 com e sem `ORQ_TEST_BIN_V15` está documentado nos logs da R4/R5.
