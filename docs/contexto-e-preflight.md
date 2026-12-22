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
