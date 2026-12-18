# Linha de base operacional e método de extração (US #146)

Este documento define o método reproduzível de extração, os critérios de privacidade, a linha de base versionada (`linha-de-base-v1.json`) e os cenários executáveis repetíveis para medir o consumo de ferramentas do coordenador antes e depois das mudanças de eficiência operacional.

## 1. Método de extração reproduzível

1. **Coleta explícita local (sem varredura pelo daemon):**
   ```bash
   orq consumo importar --onda <id> --arquivo <sessao.jsonl> [--harness auto|canonico|claude] [--manifesto <manifesto.json>] [--script-log <scripts.jsonl>] [--dry-run]
   ```
2. **Formatos suportados:**
   - `canonico`: formato JSONL agnóstico de harness (`tool_call`, `tool_result`, `turn_usage`, `script_call`).
   - `claude`: formato JSONL comprovado de sessões Claude Code (`assistant` com `tool_use`/`usage`, `user` com `tool_result`).
   - Formatos desconhecidos são recusados explicitamente (`formato_desconhecido`).
3. **Atribuição em sessões mistas (janelas semiabertas `[de, ate)`):**
   - Para evitar contaminar fases ou US distintas com flags globais, o manifesto local define janelas semiabertas `[de, ate)` em RFC 3339 UTC com `us`, `ciclo`, `rodada`, `fase`, `papel`, `modelo`, `esforco` e `compartilhada`.
   - Eventos fora de qualquer janela ficam em `fase = "nao_classificada"` e `us = null`, contabilizados explicitamente em `lacunas` e `cobertura`.
4. **Discriminação de invocações e chamadas internas:**
   - `invocacoes_coordenador`: conta apenas chamadas de ferramenta top-level do coordenador (`origem = "coordenador"`).
   - `comandos_escritos_total` e `invocacoes_curto_circuito`: contam comandos sintáticos escritos em chamadas shell compostas (respeitando aspas e heredocs) sem assumir execução após `&&`/`||`.
   - `chamadas_internas_script`: conta chamadas `script_interno` com `pai_chave` confirmado; chamadas sem pai válido ficam em `filhos_orfaos` (lacuna). Sem `--script-log`, `cobertura.scripts_observados = false`.
5. **Privacidade (zero-egress):**
   - Prompts, linhas de comando, caminhos locais, saídas brutas, credenciais e dados pessoais são descartados na leitura local em memória e nunca trafegam pela API nem são gravados no PostgreSQL, diário, prévia (`--dry-run`) ou erros.
   - Hashes de alvo/conteúdo para detectar `leitura_repetida_sem_mudanca` existem apenas em memória durante a extração.
   - Todos os campos persistidos usam enums fechados, contadores numéricos, timestamps UTC ou hashes SHA-256 opacos.

## 2. Separação de tempo ocupado, espera e tokens

- **União de intervalos em precisão nativa (`time.Duration` / ms):** intervalos são pareados por `(US, ciclo, rodada, referencia)` antes do corte na janela `[de, ate)` e fundidos em precisão nativa antes de qualquer arredondamento.
- **Atividade prevalece sobre espera:** `tempo_espera_liquido_ms = uniao(espera \ ocupado_global)`. Comandos de espera explícita (`sleep`) entram em `espera` e saem de `ocupado`.
- **Zero vs nulo:** espera totalmente coberta por atividade vale `0`; ausência de intervalos válidos vale `null` (lacuna). Gaps não observados nunca são inferidos como ociosidade humana.
- **Tokens separados dos caracteres:** inventariados por turno deduplicado (`consumo_turno_tokens`), inclusive turnos sem `usage` (para cobertura real). Turnos compartilhados entre múltiplas ferramentas/US ficam em `escopo_turno = "compartilhado"` sem replicar tokens.

## 3. Amostra inicial histórica (2026-12-14) — pendente de revalidação

Os números abaixo vêm do levantamento inicial de 2026-12-14 e estão versionados em `docs/eficiencia/linha-de-base-v1.json` com `origem_dados = "historico_taiga_pendente_revalidacao"` e `revalidacao_pendente = true`:

| ID | Onda | Escopo | Invocações agrupadas | Caracteres de retorno | Situação |
|---|---|---|---:|---:|---|
| `onda-434-inicial` | #434 | `onda` | 210 | 302.110 | Pendente revalidação de recortes e fases (`inconclusiva` em comparações) |
| `onda-435-inicial` | #435 | `onda` | 201 | 320.269 | Pendente revalidação de recortes e fases (`inconclusiva` em comparações) |
| `onda-436-despacho-inicial` | #436 | `despacho` | 34 | 196.260 | Exclusivo para fase `despacho`; pendente revalidação (`inconclusiva`) |

> **Importante:** O trecho da onda `#436` vale **exclusivamente** para o escopo `despacho`. Qualquer tentativa de compará-lo com uma onda completa é marcada como `inconclusiva` por incompatibilidade de escopo. As metas conjuntas (-50% em caracteres operacionais e -30% em chamadas do coordenador) não são reivindicadas nesta US.

## 4. Cenários executáveis repetíveis (sintéticos)

Para validação determinística do extrator, da agregação e do comparador (sem confundir dados sintéticos com medições históricas do Taiga), três cenários versionados residem em `internal/consumo/testdata/` e são verificados em `internal/consumo/cenarios_test.go`:

1. `cenario-despacho-v1` (`testdata/cenario_despacho.jsonl`): despacho inicial com chamada agrupada, script auxiliar com filhos confirmados e leitura repetida sem mudança.
2. `cenario-revisao-v1` (`testdata/cenario_revisao.jsonl`): rodada de revisão com consulta de ajuda, erro de uso real, teste falho citando `"unknown flag"` (não classificado como erro de uso) e truncamento Unicode.
3. `cenario-espera-v1` (`testdata/cenario_espera.jsonl`): duas esperas explícitas disjuntas (`sleep`) de 600 ms (1.200 ms brutos em precisão nativa), uma atividade disjunta de 400 ms e uma segunda atividade de 400 ms sobrepondo 200 ms da segunda espera (800 ms ocupados, 200 ms sobrepostos e 1.000 ms líquidos).

## 5. Regras de comparação e inconclusividade

```bash
orq metricas consumo --onda <id> --comparar-base docs/eficiencia/linha-de-base-v1.json --base-id <id>
orq metricas consumo --onda <id_atual> --comparar-onda <id_base>
```

Uma comparação só produz `variacao_pct` para um indicador quando:
- ambos os lados têm escopo, limite de autorização, US, fases e rodadas equivalentes;
- nenhum lado está marcado com `revalidacao_pendente = true`;
- a cobertura mínima e os dados daquele indicador estão completos em ambos os lados; e
- o valor da base é estritamente positivo (`base > 0`).

Caso contrário, o indicador retorna `status = "inconclusiva"`, `variacao_pct = null`, preservando amostra, valores absolutos e motivo explícito.
