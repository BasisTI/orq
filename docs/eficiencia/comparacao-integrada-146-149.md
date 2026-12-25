# Validação integrada das metas de eficiência operacional (#146–#149)

Este documento registra a medição equivalente executada em `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` (`internal/acompanhamento/medicao_t14_test.go`) frente à linha de base da #146 (`3e3c44b64a1025f3879fb9ee3db88e8bed235761`) e o estado honesto de comprovação das metas conjuntas (**-50% em caracteres operacionais retornados** e **-30% em chamadas de ferramentas do coordenador**).

## 1. Resumo do veredito oficial (`central.CompararConsumo`) — R6

A execução R6 roda o mesmo cenário das 3 US (`orq/201`, `orq/202`, `orq/203`, com `203 -> 201`), mesma autorização `mr-pronta` e os mesmos 3 ciclos de revisão independente (`gemini` executor x `gpt` revisor) em dois executores reais isolados, cada um numa Central PostgreSQL descartável própria:

- **Referência:** binário real `orq-v15` (base conferida `3e3c44b64a1025f3879fb9ee3db88e8bed235761`) com o roteiro manual equivalente: `mr add`, `reserva criar`, `despacho validar`/`conferir`, execução real dos scripts de ferramenta, `us status`, `us revisao`, `us pr-aprovar`, `reserva liberar` e `us status done`. Na R6 todas as ações de revisão e identidade na referência são **derivadas do parecer canônico validado no arquivo de relatório (`central.ExtrairParecerRevisao`) e do contrato conferido** — nunca por aprovação fixa; parecer inválido (`refcom`) recusa sem gravar revisão/aprovação e devolução (`refdevolve`) grava `devolvida` sem aprovar PR nem concluir. Estado, PRs, revisões e aprovações são verificados no próprio servidor v15 (`onda ver`, `us recorrencia` e `metricas consumo`).
- **Candidato:** binário real `orq-v19` (mesmo checkout, API 19, schema 32) com `onda contexto`, `despacho executar`/`despacho transicao` reais via CLI (identidade derivada dos contratos/sucessor conferido e parecer canônico completo exigido na revisão), produtor passivo #149 observando o relatório com identidade antes/depois e `onda acompanhar --confirmar` real para entrega/confirmação do cursor. A qualidade é derivada dos efeitos e identidades registrados no mesmo servidor candidato, sem recriá-la em outra Store.

**Resultado oficial da R6 (`orq-v15` real vs `orq-v19` real, medido no log da execução):**

- `central.CompararConsumo` retornou **`parcial`** (recorte equivalente e qualidade completas; restam indicadores inconclusivos de tokens e espera líquida):
  - `invocacoes_coordenador`: **`conclusiva`**, `87 → 21` (**-75,86%**; meta de -30% atingida no cenário controlado equivalente).
  - `chars_resposta_total`: **`conclusiva`**, `177.808 → 67.274` (**-62,16%**; meta de -50% atingida no cenário controlado equivalente).
  - `tempo_ocupado_ms`: **`conclusiva`**, `2.475 ms → 10.064 ms` (**+306,63%**). O candidato executa mais subprocessos reais por comando consolidado (`herdr-workers` + Herdr, Git, validador; diário `30 → 139` chamadas internas) e o relógio real de `despacho executar`/`transicao` é maior; o desvio de tempo ocupado é registrado explicitamente sem atenuação.
  - `tempo_espera_liquido_ms` / `tokens_entrada` / `tokens_saida`: **`inconclusiva`** (`null`/sem turno LLM real).
- **Qualidade (derivada em cada servidor pela Store a partir dos pareceres reais aplicados):** `3/3/3` revisões exigidas/realizadas/independentes em ambos os lados, `qualidade_completa_verificavel = true`.
- **Confirmação dentro da CLI e auditoria de IDs recebidos:** 6 confirmações HTTP observadas no proxy de instrumentação durante os 6 `onda acompanhar --confirmar` (uma por chamada), soma `42.016 µs`, máximo `8.314 µs`; por fase, `espera = 20.948 µs` e `revisao = 21.068 µs`. Nenhuma confirmação foi feita fora do fluxo da CLI. Na R6, `auditarEventosRecebidosT14` confronta **os 7 `EventoUID` efetivamente recebidos na saída JSON da CLI** contra a fonte independente na Store, o cursor confirmado e as expectativas independentes: **7/7 eventos, 0 perdidos, 0 duplicados** (3 `pendencia_respondida`, 3 `relatorio_entregue`, 1 `dependencia_satisfeita`).
- **Latências de reação (amostras reais da execução registrada em log, não congeladas como constante):**
  - Referência: `[45, 45, 46] ms` (injeção → poll de `pend list --respondidas`), P50 `45 ms`, máximo `46 ms`.
  - Candidato: `[70, 40, 41, 41, 41, 43] ms` (injeção → retorno de `onda acompanhar --confirmar`), P50 `41 ms`, máximo `70 ms`.
  - Evento `OcorridoEm` → fim da confirmação HTTP da CLI no candidato (cobrindo todos os 7 eventos): `[174, 783, 1495, 495, 294, 1036, 786] ms`, P50 `783 ms`, máximo `1495 ms` (inclui long-poll/CLI).
- **Custo por fase (invocações/chars/tempo ocupado):**
  - Referência: `despacho 42/98.829/1.209 ms`; `espera 6/50.085/122 ms`; `revisao 39/28.894/1.100 ms`.
  - Candidato: `despacho 5/18.663/3.415 ms`; `espera 3/4.903/151 ms`; `revisao 13/43.708/6.490 ms`.
- **Subprocessos reais (diário externo independente, zero falhas):**
  - Referência (`orq-v15`): `herdr=12`, `forja=3`, `git=3`, `seletor=6`, `validador=6`.
  - Candidato (`orq-v19`): `herdr=84`, `forja=13`, `git=24`, `seletor=7`, `validador=11`.
  - Na R6, o auditor do diário confere não apenas mínimos por serviço e US, mas também **operações/comandos obrigatórios por US** (`herdr agent start >= 2`, `herdr agent prompt >= 2`, `forja pr view >= 1`, `seletor --papel implementacao/revisao >= 1`, `validador --arquivo >= 2`, `git >= 1`), rejeitando qualquer `exit != 0` ou omissão de comando (ex.: remoção de `agent prompt`).
- **Controles negativos comprovados:** bloqueio de `orq/203` antes de `orq/201` concluir, recusa de família conflitante na transição real, recusa de falso aceite (`Veredito: com` e `Resultado: aprovada parcialmente` com e sem flag explícita, zero crédito), recusa de PR alheia (`pull/999` com mesmo SHA), recusa de `refdevolve`/`refcom` na referência (`TestRegressaoR6_B7_ReferenciaDerivaDoParecerRefDevolveERefCom`), recusa de omissão de `agent prompt` no diário (`TestRegressaoR6_B7_DiarioRecusaOmissaoDePromptMesmoComOutrasChamadasHerdr`), recusa de troca/perda/duplicação de `EventoUID` na saída da CLI (`TestRegressaoR6_B7_EventosRecebidosRecusaTrocaUIDPerdaEDuplicacao`) e normalização de versão omitida/1 sem despacho (`TestRegressaoR6_B6_VersaoOmitidaEUmMesmaIdentidadeSemDespacho`).

**Limites honestos desta prova:** os agentes, Herdr, Git e forja são simulados por executáveis instrumentados com dados sintéticos (o ambiente automatizado não tem LLM real nem credenciais externas); portanto tokens e tempo de espera líquido seguem inconclusivos, o tempo ocupado do candidato aumentou (+306,63%) pelo maior número de subprocessos internos (30 → 139), e a extrapolação para uma onda real com agentes LLM não é afirmada. Os números acima valem para o cenário controlado equivalente e estão sujeitos à variabilidade de tempos observados.

## 2. Preservação da linha de base histórica da #146

| ID histórico (#146) | Escopo | Invocações | Caracteres | Situação na comparação |
|---|---|---:|---:|---|
| `onda-434-inicial` | `onda` | 210 | 302.110 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-435-inicial` | `onda` | 201 | 320.269 | `inconclusiva` (`revalidacao_pendente = true`, cobertura incompleta) |
| `onda-436-despacho-inicial` | `despacho` | 34 | 196.260 | `inconclusiva` (escopo exclusivo `despacho`, `revalidacao_pendente = true`) |

Os três cenários sintéticos de controle da #146 (`cenario-despacho-v1`: 3/400, `cenario-revisao-v1`: 4/240, `cenario-espera-v1`: 4/80) permanecem preservados sem alteração em `internal/consumo/cenarios_test.go`.

## 3. Medição equivalente em R6 (detalhes de efeitos)

O teste `TestAcompanhamentoT14_ComparacaoIntegradaQuatroUS` registra:

| Indicador (roteiro equivalente R6) | Referência (`orq-v15` real) | Candidato (`orq-v19` real) | Variação (`CompararConsumo`) | Status |
|---|---:|---:|---:|---|
| `invocacoes_coordenador` | 87 | 21 | -75,86% | **`conclusiva`** |
| `chars_resposta_total` | 177.808 | 67.274 | -62,16% | **`conclusiva`** |
| `tempo_ocupado_ms` (relógio real) | 2.475 ms | 10.064 ms | +306,63% | **`conclusiva`** |
| `tokens_entrada` / `tokens_saida` | `null` | `null` | — | **`inconclusiva`** |
| `revisoes` (exigidas / realizadas / independentes) | 3 / 3 / 3 | 3 / 3 / 3 | 100% | `qualidade_completa_verificavel = true` em cada servidor |
| confirmação HTTP dentro da CLI | — | 6 chamadas, soma 42.016 µs (máx. 8.314 µs; espera 20.948 µs, revisão 21.068 µs) | — | medida no fluxo por proxy |
| eventos auditados (recebidos CLI / produzidos / perdidos) | — | 7 / 7 / 0 | — | IDs efetivamente recebidos na CLI vs Store |

- A referência deriva revisão, contagens, aprovação e conclusão diretamente do parecer canônico validado no arquivo e do contrato conferido no servidor v15 real (sem aprovação fixa).
- O candidato dispara as ações pelo CLI real com identidade derivada dos contratos/sucessor conferido; o produtor passivo #149 persiste o `relatorio_entregue` com identidade observada antes/depois, e `onda acompanhar --confirmar` entrega e confirma dentro da CLI com auditoria de todos os `EventoUID` efetivamente recebidos.
- O diário externo de cada lado é lido por auditor independente com mínimo por serviço, operação/comando e US, e zero falhas.

### Correção das afirmações da R4 e R5

Na R5 (revisão independente), B7 demonstrou que o roteiro de referência v15 ainda aplicava aprovação fixa sem derivar do parecer (`refdevolve`/`refcom`), que o auditor de diário aceitava omissão de `agent prompt` quando havia outras chamadas Herdr (`omitir`) e que a auditoria de eventos derivava os confirmados da própria fonte em vez dos `EventoUID` recebidos na saída da CLI (`uid`). Na R6 essas três lacunas foram corrigidas com regressões permanentes e a comparação foi repetida em condições equivalentes; os valores R6 acima são os únicos usados para o critério 4. O tempo ocupado piorou (+306,63%) e permanece registrado sem maquiagem; tokens continuam inconclusivos.

## 4. Histórico das medições anteriores (preservado para rastreabilidade)

- **R5 (`0796cc6c`):** recorte `orq-v15` vs `orq-v19` com `87 → 21` chamadas e `177.808 → 67.154` caracteres; **invalidado por B7** (aprovação fixa na referência, auditor de diário sem checagem por operação/prompt e auditor de eventos sem checagem dos `EventoUID` recebidos na saída da CLI). Mantido apenas como histórico.
- **R4 (`ce9f7443`):** recorte `orq-v15` vs `orq-v19` com `23 → 12` chamadas e `98.795 → 41.020` caracteres; **inválido como prova de qualidade/meta** (qualidade da referência recriada em outra Store, respostas sintéticas, falhas creditadas e confirmação medida fora do fluxo). Mantido apenas como histórico.
- **R2 (`fae5452`):** `orq-v15` `142` invocações / `278.492` chars (inflado por erro de `--texto` e `--us` repetido no v15) vs `orq-v19` `4` / `15.185` (`inconclusiva`).
- **R3 (`4c2007e`):** `orq-v15` corrigida `18` invocações / `106.085` chars / `451 ms` vs `orq-v19` `4` / `15.185` / `1.218 ms` (recortes assimétricos sem ciclo `#148` capturado no transcript nem aplicação real do parecer de saída; `inconclusiva`).

## 5. Errata C9 (`TestMedicaoComparavelAntesDepois147C9`)

Na R3, `TestMedicaoComparavelAntesDepois147C9` foi reportado incorretamente como aprovado quando na verdade pulou (`SKIP`, `0.00s`) sem `ORQ_TEST_BIN_V15` (classificação correta: `nao_alcancou_etapa_alvo`) e falha com saída `4` (`cliente_desatualizado`: API 15 contra servidor API 19 com janela `17..19`) quando executado com `ORQ_TEST_BIN_V15` da base `3e3c44b6`. O piso da API 17..19 permanece inalterado; o comportamento de C9 com e sem `ORQ_TEST_BIN_V15` está documentado nos logs da R4/R5.
