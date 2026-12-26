# Contexto compacto e pré-voo somente leitura (US #147)

Este documento descreve os contratos de consulta compacta (`orq onda contexto`, `orq us contexto`) e de pré-voo somente leitura (`orq despacho preflight`) introduzidos na API v17 (piso v15, schema 30 sem migration nova sobre a #158).

## 1. Consulta compacta (`orq onda contexto` e `orq us contexto`)

```bash
orq onda contexto [<id>] [--detalhe mr,ci,pendencias,reservas,revisoes,spec,tudo] [--limite-us 20] [--limite-itens 3] [--output text|json]
orq us contexto <ref> [--detalhe ...] [--limite-itens 3] [--output text|json]
```

- **Atomicidade e visibilidade:** executada em uma única transação `REPEATABLE READ` via RPC `ConsultarContexto` (API v17+), aplicando `internal/central/papel.go` antes de contar ou cortar. Desenvolvedor recebe o mesmo erro de ausência para onda/US alheia e inexistente; Gerente vê ondas alheias com `permissoes.somente_comunicacao = true` e `pode_operar = false`.
- **Próxima ação consistente:** derivada sobre a onda inteira antes dos cortes de paginação (`--limite-us`), evitando duplicação de despacho, respeitando `--ate`, ordem estrita, dependências, pendências respondidas vs abertas, reservas ativas/vencidas retidas (separando agente de `build_pesado`) e divergência de SHA.
- **Confiança, origem, idade e lacunas:** cada fonte informa `origem`, `atualizado_em`, `idade_s`, `prazo_validade_s`, `vencido` (comparação estrita acima de `15 s` Herdr, `3 min` MR, `15 min` Taiga e `5 min` CI) e `erro`. Máquina offline invalida atividade atual (`confirmada = false`). Datas ausentes, inválidas ou futuras geram lacuna explícita. Cada PR/MR separa `sha.cabeca_comprovada`, `sha.pipeline`, `sha.despacho` e `sha.revisao` (`alinhado | divergente | desconhecido`). Modelo escolhido é separado do observado (`conferido | divergente | indeterminado`) e o relatório separa evento de telemetria, revisão registrada e validação local (`nao_verificada_pelo_servidor`).

## 2. Pré-voo somente leitura (`orq despacho preflight`)

```bash
orq despacho preflight [--operacao <op>] [--onda <id>] [--contrato <arq>] [--repo <dir> | --worktree <dir>] [--base <branch>] [--pane <id>] [--workspace <id>] [--agente <nome>] [--modelo <id>] [--esforco <nivel>] [--harness <h>] [--origem-evidencia <src>] [--ttl <dur>] [--classe <c>] [--ler-pane] [--output text|json]
```

- **Leitura pura ponta a ponta:**
  - Credencial e identidade de máquina lidas sem `login.lock`, sem refresh token, sem regravar `login.json` e sem criar `maquina.id`.
  - Comunicação com o `orq servidor` restrita às rotas exclusivas `/api/v1/preflight/versao` e `/api/v1/preflight/rpc/{metodo}`, negociadas sem credencial via `X-Orq-Preflight-Leitura: 1` (garantindo zero escrita até contra servidores antigos < v17), autenticadas com `autenticarBearerSomenteLeitura` e sem gravar `ultimo_uso`, `GarantirUsuario` nem `maquina_api_diagnostico`.
  - Git executado com `--no-optional-locks -c core.fsmonitor=false -c core.untrackedCache=false`, sem `fetch`, `pull` nem reescrita do índice.
  - Herdr consultado apenas por leitura (`--version`, `api snapshot` via `result.snapshot`, `pane read` em texto puro sanitizado).
- **Operações e estados padronizados (iguais em texto e JSON):**
  - Operações: `consulta_central`, `contexto_compacto`, `reserva_capacidade`, `pre_criacao_worker`, `envio_worker`, `forja_gitlab`, `forja_github`, `taiga`, `cache_automatico`.
  - Estados: `liberada`, `bloqueada`, `nao_verificada`, `nao_aplicavel`.
- **Códigos de saída:**
  - Com `--operacao <op>`: `0` se `liberada` (mesmo com falha independente em outra operação); `4` (`ExitConflict`) com saída estruturada preservada se `bloqueada` ou `nao_verificada`.
  - Sem `--operacao`: `0` ao produzir diagnóstico (sem autorizar operação).
  - Uso inválido: `2`; falha inesperada: `1`.
- **Fronteira com #148 e #149:** o pré-voo apenas diagnostica; não reserva, não cria worktree/pane, não envia prompts nem automatiza espera/intervenção. A operação real deve sempre revalidar a fotografia.

## 3. Registro separado da classificação (US #170, API v23)

O dono da onda usa a escrita autenticada `RegistrarClassificacao` depois do diagnóstico e antes de despachar. Consulte o contexto para obter a onda aberta e o ciclo. A versão esperada inicial é zero. Exemplo de decisão e posterior escalada no mesmo ciclo:

```bash
orq us classificar orq/170 --onda 468 --ciclo 1 --complexidade media --fluxo roteiro --origem coordenador --justificativa "Vários arquivos e regras de borda"
orq us classificar orq/170 --onda 468 --ciclo 1 --escalar --versao-esperada 1 --complexidade alta --fluxo antecipado --origem coordenador --justificativa "A proposta revelou risco de concorrência"
```

- Pares permitidos: `simples/direto`, `media/roteiro`, `alta/antecipado`. A única revisão é a escalada explícita de media para alta. O registro inicial é v1 e a escalada cria v2. A operação exige pré-voo em `wait` ou `plan` e recusa evidência de início da implementação no ciclo do dono (despacho de implementação não cancelado, controle conferido, telemetria de despacho, fim de testes ou entrega de implementação, ou revisão registrada). Esses três marcos de telemetria contam mesmo sem papel informado. Papéis explícitos de planejamento e revisão ficam fora dessa guarda de telemetria.
- Campos de classificação são UTF-8 em linha única, sem controles, com espaços externos removidos. Complexidade, fluxo e origem são convertidos para minúsculas. Origem segue `^[a-z0-9][a-z0-9._-]{0,63}$` e identifica a fonte declarada. A justificativa tem 1 a 1.024 caracteres Unicode e aparece integralmente inclusive no contexto compacto. Evite segredos. O diário guarda origem, onda, ciclo, versão, par e indicador de escalada. A justificativa fica fora do diário.
- Repetir o mesmo pedido da versão vigente preserva instante, versão e onda de origem. Se mudar a onda, informe a nova onda atual. Para o mesmo dono e ciclo a repetição permanece idempotente. Onda encerrada, identidade desatualizada, versão divergente ou transição proibida geram conflito (saída 4). Entrada inválida sai com 2. Releia o contexto antes de decidir sobre conflitos.
- A identidade é projeto, ref, ciclo e dono. Um novo ciclo ou outro dono começa sem classificação. O contexto da onda e da US traz `classificacao` vigente com `versao`, `onda_id`, `registrado_em` em UTC, complexidade, fluxo, origem e justificativa. Após escalada, `inicial` preserva a primeira decisão. Ausência é `null` ou “classificação ausente”. Nunca se deduz complexidade de rodadas.
- `orq metricas` traz `classificacoes` ordenadas por projeto, ref e ciclo, uma entrada por US, ciclo e dono dos fatos selecionados, mesmo se o registro anteceder o período. Quando uma US muda de dono sem mudar de ciclo, o gerente pode ver duas classificações separadas pela onda de origem, sem duplicar os tempos. O contexto mostra somente a decisão do dono atual. Nas métricas, também entram registros independentes quando a versão inicial ou a vigente satisfaz todos os filtros de onda e período na mesma versão. O resultado exibe a vigente com a inicial preservada. Ciclos atuais sem fatos nem classificação só entram com `--onda` ou `--us`, sem período. Modelo ou família exigem fatos selecionados. Achados isolados seguem em `por_classe`. A lista não altera ciclos medidos, lacunas, resumos, percentis ou comparação.
