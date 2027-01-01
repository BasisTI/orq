# Plano — TG-194

Spec: [spec.md](spec.md). Decisões: [decisoes.md](decisoes.md).

## Passos

1. **Migration aditiva** (`internal/central/migrations/0039_onda_inatividade_pausa.sql`, ajustando o número para o próximo livre no `main` na implementação):
   - Acrescentar colunas nulas em `onda`: `pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em`, `atividade_passiva_ate`.
   - Backfill seguro de `ultima_atividade_em` para ondas abertas existentes a partir do último evento operacional no diário ou `criada_em`.
   - Criar tabela `onda_inatividade` (chave por `onda_id` para o ciclo vigente ou histórico por `(onda_id, ciclo_atividade_em)`): `patamar_indice`, `patamar_rotulo`, `alerta_em`, `resolvida_em`, `aviso_coord_estado`, `aviso_coord_em`, `aviso_coord_erro`, `aviso_coord_chave`, `atualizada_em`.
   - Declarar `-- orq:leitor-minimo 17` e `-- orq:escritor-minimo 37`.

2. **Store — pausa, retomada e marcação de atividade** (`internal/central/onda.go`, `internal/central/onda_pausa.go`, `internal/central/store.go`):
   - Implementar `PausarOnda(ctx, coord, id, motivo)` e `RetomarOnda(ctx, coord, id)` com `operarOnda`, validação de conflitos (`onda_encerrada`, `onda_pausada`, `onda_nao_pausada`), limites de texto do motivo e gravação de `onda.pausar` / `onda.retomar` no diário na mesma transação.
   - Centralizar no ponto de registro de eventos da Store (`Store.registrar`) o conjunto fechado de tipos de evento operacionais vs passivos vs ruído:
     - eventos operacionais atualizam `onda.ultima_atividade_em`, encerram eventual ocorrência aberta em `onda_inatividade` (`inatividade.resolvida`) e, se `onda.pausada_em IS NOT NULL`, retomam a onda automaticamente (`onda.retomar` com `automatica: true`, `gatilho: tipo`) na mesma transação;
     - `mr.estado` atualiza `onda.ultima_atividade_em` (e resolve alerta de inatividade) sem despausar uma onda pausada manualmente;
     - eventos `inatividade.*`, `vigilancia.*`, `*.avisada`, `*.aviso_falhou`, `limpar.*`, `onda.pane_nome` e `onda.consumo_importado` nunca alteram `ultima_atividade_em` nem despausam.

3. **Store — configuração, motor de inatividade e fila de avisos ao coordenador** (`internal/central/inatividade.go`):
   - Implementar `PatamaresInatividadeDoAmbiente(env)` lendo `ORQ_INATIVIDADE_PATAMARES` (padrão `1h,2h`; `off`/`0`/`desligado` desabilita; validação estrita de ordem crescente e `> 0`) e expor a configuração na `Store`.
   - Implementar avaliação autoritativa `AvaliarInatividade(ctx, ondaID)` (com `ondaID == 0` avaliando ondas abertas próprias da máquina ou todas as abertas elegíveis no servidor):
     - detectar sinais passivos frescos (worker `working`/`background_ativo` no cache Herdr, `acompanhamento_observacao_estado` verificado ou `worker_sessao` ativa; MR aberta com `pipeline == "rodando"` fresco) atualizando `atividade_passiva_ate`;
     - aplicar todas as supressões (D3/D10): `onda_pausada`, sinal passivo ativo, `maquina_offline`, `onda_pronta` (`EncerramentoDe.Pronta`) e `espera_humana` (todas as US `!= done` em pendência sem resposta / decisão de classe / espera técnica vigente / `espera_motivo` / dependência dessas US, ou onda `--ate mr-pronta` com todas as US `done` aguardando merge humano);
     - calcular tempo decorrido desde `max(ultima_atividade_em, atividade_passiva_ate)` usando o relógio da Store;
     - ao cruzar um novo patamar, gravar/avançar `onda_inatividade` e emitir `inatividade.alerta` uma única vez por patamar (sem rajada retroativa ao pular patamares); marcar `aviso_coord_estado = "pendente"` apenas quando `patamar_indice == 1` (ou ao atingir o primeiro alerta do ciclo).
   - Implementar métodos de consumo seguro pelo daemon: `AvisosInatividadePendentes(ctx)` (ondas da máquina com `aviso_coord_estado == "pendente"` ainda paradas e não pausadas), `ConfirmarAvisoInatividade(ctx, ...)` (grava `inatividade.aviso_coord`, sem alterar `ultima_atividade_em`) e `RegistrarFalhaAvisoInatividade(ctx, ...)` (grava `inatividade.aviso_coord_falhou`, sem alterar `ultima_atividade_em`).
   - Integrar `pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em` e `inatividade` em `carregarOndasComPanesCoord`, `snapshot.go` e `snapshot_central_web.go` (mantendo `VersaoSnapshot = 1` e derivando a projeção consistente na leitura).

4. **Integração da pausa com vigilância (#167) e wakeup (#186)**:
   - Em `internal/central/vigilancia.go` e `internal/central/vigilancia_fontes.go`: carregar `o.pausada_em IS NOT NULL`; quando pausada, classificar alvos como `espera_legitima` (`motivo: "onda_pausada"`), sem abrir novas ocorrências (e resolvendo ocorrências abertas com causa `onda_pausada`).
   - Em `internal/acompanhamento/wakeup.go`: pular ondas com `o.PausadaEm != nil`.

5. **API RPC e compatibilidade** (`internal/api/api.go`, `internal/api/metodos.go`, `internal/api/cliente.go`, `internal/api/compat.go`):
   - Subir `api.Versao` para `30`, atualizar `versoesPublicadasJanela` mantendo `VersaoMinima = 18`.
   - Adicionar os novos métodos à interface `api.Central`, tabela `metodos` (marcando os de escrita), cliente HTTP e `versaoMinimaMetodo` (= `30`), classificando os métodos de daemon/CLI em `compat.go`.

6. **CLI e inicialização do servidor** (`internal/cli/comandos.go`, `internal/cli/servidor.go`, `internal/cli/daemon.go`, `internal/cli/texto.go`):
   - Adicionar subcomandos `orq onda pausar [<id>] [--motivo <texto>]` e `orq onda retomar [<id>]`.
   - Atualizar saída texto de `orq onda ver` e `orq onda list` para mostrar estado pausado (e motivo) ou parado (patamar, tempo parado e estado do aviso ao coordenador).
   - Em `orq servidor`: carregar e validar `ORQ_INATIVIDADE_PATAMARES` antes de abrir o banco, configurar na `Store` e rodar ticker leve no servidor para avaliar inatividade das ondas abertas (mesmo sem daemon ou com múltiplos daemons).

7. **Daemon — entrega do prompt de destravamento ao coordenador** (`internal/enriquecer/daemon.go`, `internal/pendencias/inatividade.go`, `internal/cli/daemon.go`):
   - Criar rotina de ciclo no daemon (reutilizando `pendencias.Avisador` / `Roteado`, backoff por coordenador e recibo local atômico em `ORQ_STATE_DIR` no mesmo padrão de `avisador.go` / `wakeup.go`) para:
     - acionar `AvaliarInatividade` para as ondas próprias da máquina (opcionalmente complementar ao servidor, garantindo avaliação imediata após leitura do Herdr);
     - buscar `AvisosInatividadePendentes`, entregar o prompt de 1 linha ao coordenador (`herdr` legado apenas em `idle`/`done`, `herdr-core` via receptor dedicado com vínculo imutável e chave idempotente `inatividade:<onda_id>:<ultima_atividade_em>:p1`), confirmar entrega ou registrar falha definitiva sem loop infinito.

8. **Central Web e notificações do navegador** (`internal/web/`):
   - `internal/web/vista.go`: projetar selos `parada há <idade>` e `pausada` em `OndaVista`, `UltimaAtividade` e resumo do aviso ao coordenador; ajustar `Atencao` (`4` pendência > `3` pipeline falhou > `2` onda parada > `1` MR pronta > `0` resto); incluir `N onda(s) parada(s)` em `SituacaoVista`; atualizar `Legenda()`.
   - `internal/web/tmpl/central.html` e `internal/web/tmpl/onda.html`: renderizar novos selos, `Última atividade há …`, estado do aviso ao coordenador e atualizar `.ordem-nota` (também no `/vivo`).
   - `internal/web/avisos.go` e `internal/web/estatico/avisos.js`: adicionar tipo `"inatividade"` em `montarAvisos` com ID `i:<onda_id>@<ultima_atividade_em>:p<patamar_indice>` e `href: "/#onda-<id>"`; atualizar `textoDe` e rótulo/título do botão de avisos em `avisos.js`.
   - `internal/web/diario.go`: cadastrar os 6 novos tipos em `camposDoDiario`, `titulosDoDiario` e `resumir`.
   - Se classes CSS mudarem, ajustar `internal/web/frontend/input.css`, rodar `scripts/build-frontend.sh` (Node 24), commitar `internal/web/estatico/` e validar `npm run contraste`.

9. **Documentação**:
   - Atualizar `docs/snapshot.md` (histórico e esquema de `Onda`), `docs/central-web-v2.md` (ordenação/avisos), `docs/notas-de-versao.md`, `README.md` (comandos `orq onda pausar|retomar` e `ORQ_INATIVIDADE_PATAMARES`) e `AGENTS.md` se necessário.

## Testes

- **Store (pausa/retomada):** pausar com e sem motivo, conflitos (`onda_pausada`, `onda_nao_pausada`, `onda_encerrada`), `operarOnda` (dono vs Gerente alheio), retomada manual reiniciando relógio, retomada automática por evento operacional gravando `onda.retomar` (`automatica: true`), e garantia de que `mr.estado` e eventos de monitoramento não despausam.
- **Store (detecção e supressão):**
  - onda parada cruzando patamar 1 (`1h`) e patamar 2 (`2h`) sem repetir alertas em avaliações intermediárias; salto direto de patamares sem rajada; configuração `ORQ_INATIVIDADE_PATAMARES` (padrão, customizada, `off`, valores inválidos recusados);
  - worker ativo (`working`/`background_ativo` fresco) e pipeline `rodando` (fresco) zerando relógio e iniciando contagem somente após cessarem; cache vencido não mascarando onda parada;
  - supressão por espera legítima humana (pendência sem resposta, item de lote sem resposta, decisão de classe, espera técnica vigente, `espera_motivo`, dependência de US bloqueada, onda `--ate mr-pronta` concluída aguardando merge humano); espera técnica vencida ou pendência já respondida não suprimem;
  - supressão por onda pronta para encerrar (`concluída`) e por máquina offline;
  - reset completo do relógio e resolução (`inatividade.resolvida`) após nova atividade real;
  - invariante: `inatividade.aviso_coord` e `inatividade.aviso_coord_falhou` não alteram `ultima_atividade_em`.
- **Integração com vigilância (#167) e wakeup (#186):** onda pausada classificada como `espera_legitima` (`onda_pausada`) na vigilância e ignorada no wakeup; retorno ao comportamento normal após retomada.
- **Daemon (envio ao coordenador):** entrega única no 1º patamar (nunca no 2º), respeito a `idle`/`done` com backoff em `working`/`blocked`, idempotência após reinício (recibo local + receptor `herdr-core` falso), falha definitiva em `agent_not_found`/sem receptor sem loop infinito, cancelamento se a onda for retomada/pausada/encerrada antes da entrega.
- **API e compatibilidade:** serialização JSON de todos os RPCs novos, recusa de cliente v29 nos métodos v30 (`operacao_incompativel_versao`), preservação da janela `18..30` e `VersaoSnapshot == 1`.
- **Central Web e `avisos.js`:** renderização dos selos `parada há …` e `pausada`, ordenação por atenção, `SituacaoVista`, atualização incremental no `/vivo`, diário mascarando panes nos 6 novos eventos, `GET /avisos` emitindo `"inatividade"` com ID estável por patamar e teste Node (`avisos_logica.mjs`) cobrindo deduplicação, 2º patamar e novo ciclo pós-atividade.
- **Qualidade final:** `go build ./cmd/orq`, `go vet ./...`, `go test -race ./...`, `gofmt -l .`, `scripts/build-frontend.sh` + diff limpo em `internal/web/estatico/` e `npm run contraste`.
