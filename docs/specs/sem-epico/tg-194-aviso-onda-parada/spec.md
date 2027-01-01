# TG-194 — Avisar quando uma onda ativa ficar parada sem atualizações e pausa de onda

**Épico:** sem épico
**Status da spec:** em validação

## Contexto e objetivo

Em ondas abertas — especialmente com coordenadores rodando no Codex — pode ocorrer de o coordenador esquecer de despachar a próxima etapa ou de armar uma espera, deixando a onda parada silenciosamente até que o operador perceba manualmente.

A vigilância passiva por US (US #167) monitora entregas pendentes sem processamento e workers ativos sem acompanhamento em janelas curtas (10/20 min), mas não cobre ondas paradas sem worker/entrega (`sem_alvo`), não destaca a parada na Central Web, não notifica o operador nem tenta destravar o coordenador.

Esta US entrega:

1. **Pausa explícita de onda via CLI** (`orq onda pausar` / `orq onda retomar`), suspendendo monitoramento e avisos enquanto a onda estiver pausada, com retomada manual ou automática por atividade operacional.
2. **Detecção autoritativa de inatividade por onda na Central**, com proteção contra falsos positivos (pausa, worker ativo, pipeline rodando, espera legítima humana, onda pronta para encerrar e máquina offline) e patamares progressivos configuráveis globalmente (padrão `1h,2h`).
3. **Exposição no `orq snapshot`, na CLI e na Central Web** (marcação visual na onda, tempo desde a última atividade, ordenação por atenção, barra de situação e notificações do navegador em `GET /avisos`).
4. **Destravamento automático do coordenador via Herdr**, enviando um único prompt seguro no 1º patamar atingido (`1h` por padrão).

## Pausa explícita de onda

### Comandos da CLI

```text
orq onda pausar [<id>] [--motivo <texto>]
orq onda retomar [<id>]
```

- A resolução de `<id>` opcional segue o padrão de `orq onda ver` (única onda aberta do coordenador atual quando omitido).
- **Permissões:** exigem `operarOnda` (apenas o dono da onda pode pausar ou retomar; Gerente em onda alheia segue restrito a leitura/comunicação).
- **Conflitos:**
  - onda já encerrada retorna conflito `onda_encerrada`;
  - `orq onda pausar` em onda já pausada retorna conflito `onda_pausada`;
  - `orq onda retomar` em onda não pausada retorna conflito `onda_nao_pausada`.
- `--motivo` é opcional (texto curto sem caracteres de controle, até 200 caracteres).
- **Central Web:** não ganha escrita para pausar/retomar nesta US; apenas exibe o estado pausado e o motivo.

### Efeito da pausa e retomada

- **Não bloqueia comandos operacionais:** a onda pausada continua aceitando comandos normais (`orq us status`, despachos, pendências, mensagens, `orq onda encerrar`).
- **Suspende o monitoramento:**
  - **Inatividade (#194):** onda pausada não conta inatividade nem dispara alertas/avisos; se havia alerta aberto de inatividade, ele é encerrado com motivo `onda_pausada`.
  - **Vigilância passiva (#167):** alvos da onda pausada são classificados como `espera_legitima` com motivo `onda_pausada`, sem abrir novos alertas enquanto durar a pausa.
  - **Wakeup automático (#186):** o despertador do daemon pula ondas pausadas.
- **Saída da pausa:**
  1. **Manual:** `orq onda retomar [<id>]` limpa `pausada_em`/`pausa_motivo`/`pausada_por`, grava evento `onda.retomar` (`automatica: false`) no diário e reinicia o relógio de inatividade a partir desse instante.
  2. **Automática por atualização operacional:** qualquer evento operacional na onda (lista abaixo) limpa automaticamente a pausa na mesma transação, grava `onda.retomar` (`automatica: true`, `gatilho: <tipo_evento>`) no diário e reinicia o relógio de inatividade.
  3. **Encerramento:** `orq onda encerrar` (ou `EncerrarOndaSePronta`) encerra normalmente a onda pausada (limpando estado de monitoramento).

## Critério de atividade e supressão de falsos positivos

### O que conta como atividade real

O relógio de autoridade é o do servidor (`Store`). Cada onda aberta acompanha `ultima_atividade_em` (inicializada em `criada_em`) e o instante em que a onda deixou de ter atividade passiva em curso:

1. **Eventos operacionais (resetam o relógio E retomam onda pausada automaticamente):**
   - `onda.criar`, `onda.adicionar`, `onda.retomar`;
   - `us.status`, `us.revisao`, `us.espera`, `us.espera_tecnica`, `us.classificacao`, `us.pr_aprovada`, `us.achado`, `us.classe_escalada`, `us.classe_decisao`, `us.classe_redesenho`, `us.classe_escalada_tecnica`, `us.classe_impedimento`, `us.retomada_solicitada`, `us.retomada_em_envio`, `us.retomada_atualizada`, `us.retomada_impedida`;
   - `mr.add`, `mr.rm`, `mr.precondicao`, `spec.registrar`;
   - `pend.add`, `pend.responder`, `pend.resolver`, `pend.itens_responder`;
   - `msg.enviar`, `msg.responder`;
   - `despacho.iniciado`, `despacho.etapa`, `despacho.envio_reivindicado`, `despacho.enviado`, `despacho.reconciliado`, `despacho.entrega_incerta`, `despacho.falha_parcial`;
   - `transicao.iniciada`, `transicao.concluida`, `transicao.bloqueada`;
   - `worker.abrir`, `worker.enviar`, `worker.fechar`.
2. **Sinais passivos observados (resetam/congelam o relógio SEM despausar onda pausada manualmente):**
   - mudança de estado de MR (`mr.estado`);
   - **worker ativo em execução:** ao menos uma US aberta da onda possui observação fresca com estado `working` ou `background_ativo` (no cache Herdr do pane da US, em `acompanhamento_observacao_estado` com vínculo verificado ou em `worker_sessao` ativa em trabalho);
   - **pipeline `rodando`:** ao menos uma MR aberta (não `mesclada` nem `fechada`) da onda possui `pipeline == "rodando"` em cache fresco (não vencido).
   - Enquanto um sinal passivo estiver ativo, o relógio de inatividade permanece zerado (`estado: "ativa"`); ao cessar sem evento operacional, a contagem de inatividade começa a partir do fim dessa atividade (não soma o tempo em que o worker/pipeline estava rodando).
3. **Eventos de monitoramento e ruído (NUNCA resetam o relógio nem despausam):**
   - `inatividade.*` (inclusive o próprio envio do prompt de destravamento ao coordenador);
   - `vigilancia.*`, `onda.pane_nome`, `onda.consumo_importado`, `limpar.*`;
   - `pend.avisada`, `pend.aviso_falhou`, `msg.avisada`, `msg.aviso_falhou`;
   - heartbeats, consultas de cache sem mudança de estado e leituras puras.

### Casos de supressão (não disparam aviso de onda parada)

Uma onda aberta **não** entra em estado `parada` nem dispara alertas quando ocorre qualquer uma das condições abaixo:

1. **Onda pausada** (`pausada_em != null`) → `estado: "pausada"`.
2. **Worker ativo ou pipeline `rodando`** (leitura fresca) → `estado: "ativa"`.
3. **Máquina da onda offline** (`maquina != null && !maquina.online`) → `estado: "suprimida"`, `motivo: "maquina_offline"`.
4. **Onda pronta para encerrar** (`EncerramentoDe(o).Pronta == true`) → `estado: "suprimida"`, `motivo: "onda_pronta"`.
5. **Espera legítima por ação humana** → `estado: "suprimida"`, `motivo: "espera_humana"`, quando **nenhuma US aberta está acionável pelo coordenador**, ou seja:
   - todas as US ainda não concluídas (`status != "done"`) estão bloqueadas em:
     - pendência aberta sem resposta humana (ou pendência consolidada/lote com ao menos um item sem resposta);
     - decisão de classe (`revisao_classe_decisao`) aberta em `aguardando_decisao` ou `impedido`;
     - espera técnica vigente (`encerrada_em IS NULL` e não legada) com prazo futuro ou sem prazo vencido;
     - `espera_motivo` explícito preenchido;
     - dependência de outra US ou ordem estrita cuja antecessora esteja em uma das esperas legítimas acima; **OU**
   - onda com `--ate mr-pronta` em que todas as US já chegaram a `done` e o único motivo de não estar pronta para encerrar são MRs abertas/prontas aguardando revisão ou merge humano.

Nota sobre o estado `working` do coordenador: se o próprio coordenador estiver marcado como `working` no Herdr mas **sem** worker ativo, **sem** pipeline rodando e **sem** progresso registrado por tempo superior ao patamar, a onda ainda entra em estado `parada` (o aviso ao operador dispara normalmente; o envio do prompt ao coordenador aguarda `idle`/`done` com backoff).

## Limiares, configuração global e controle de ruído

- **Configuração global no `orq servidor`:** variável de ambiente `ORQ_INATIVIDADE_PATAMARES` contendo lista crescente e sem duplicatas de durações válidas em Go (`time.ParseDuration`, > 0), separadas por vírgula.
  - **Padrão:** `1h,2h`.
  - **Desligar:** `off` (ou `0` / `desligado`) desativa a geração de alertas de inatividade sem afetar pausa/retomada.
  - Valor inválido (duração `<= 0`, não crescente ou sintaxe inválida) recusa a inicialização do `orq servidor` com erro de uso explícito antes de aplicar migrations.
- **Escalonamento sem spam:**
  - A cada ciclo de inatividade (identificado por `ultima_atividade_em` da onda), cada patamar `k` (`1`, `2`, ...) dispara **no máximo uma vez** ao ser cruzado (`tempo_parado >= patamar[k]`).
  - Se o ciclo de avaliação só rodar após cruzar dois patamares de uma vez (ex.: 2h15 sem atividade), avança diretamente para o patamar mais alto atingido (registrando-o uma única vez, sem rajada de alertas retroativos).
  - Não há repetição em ciclos seguintes após o último patamar configurado.
  - Uma nova atividade real (ou retomada de pausa) resolve o estado `parada` (evento `inatividade.resolvida`), reinicia o relógio e libera os patamares para um eventual ciclo futuro.

## Canais de aviso

### 1. Exposição no `orq snapshot` (aditivo, mantém `versao: 1`)

A `Onda` no snapshot ganha campos aditivos (sem subir `VersaoSnapshot`; `docs/snapshot.md` atualizado):

```json
{
  "pausada_em": "2027-01-01T14:00:00Z",
  "pausa_motivo": "aguardando janela de deploy",
  "pausada_por": "Ana Souza",
  "ultima_atividade_em": "2027-01-01T13:10:00Z",
  "inatividade": {
    "estado": "ativa|parada|pausada|suprimida",
    "motivo": "sem_atualizacoes|onda_pausada|espera_humana|onda_pronta|maquina_offline|null",
    "parada_desde": "2027-01-01T13:10:00Z",
    "patamar_atual": "1h",
    "patamar_indice": 1,
    "aviso_coord_estado": "nao_aplicavel|pendente|enviado|falhou",
    "aviso_coord_em": "2027-01-01T14:10:05Z",
    "aviso_coord_erro": null
  }
}
```

- Em ondas encerradas, `inatividade` é `null`.
- Em `orq onda ver` e `orq onda list` (modo texto), exibir o estado `pausada` (com motivo) ou `parada há <idade>` (com patamar e estado do aviso ao coordenador).

### 2. Central Web (marcação na onda + notificações do navegador)

- **Marcação visual na onda** (`central.html`, `/vivo` e cabeçalho de `onda.html`):
  - Onda `parada`: selo de aviso `parada há <idade>` (ex.: `parada há 1 h`) em `.onda-sinais`, com `title` indicando patamar e se o coordenador foi avisado; no corpo da onda (`.onda-meta`), exibir `Última atividade há <idade>` e o estado do aviso ao coordenador (`coordenador avisado às HH:MM`, `aviso ao coordenador pendente` ou `aviso ao coordenador falhou`).
  - Onda `pausada`: selo neutro `pausada` em `.onda-sinais` (com `title` trazendo o motivo e data/hora da pausa).
  - Toda onda aberta exibe `Última atividade há <idade>` em `.onda-meta`.
- **Ordenação por atenção na Central (`vistaOnda`):**
  - `4` = tem pendência esperando você;
  - `3` = tem MR aberta com pipeline `falhou`;
  - `2` = onda `parada` (atingiu ao menos o 1º patamar);
  - `1` = tem MR `pronta`;
  - `0` = restante (inclui ondas pausadas sem outros sinais).
  - Atualizar a nota `.ordem-nota` e a legenda "Como ler" para incluir `parada` e `pausada`.
- **Barra de situação (`SituacaoVista`):** inclui item `N onda(s) parada(s)` quando houver ondas em estado `parada`.
- **Notificações do navegador (`GET /avisos` + `avisos.js`):**
  - Novo tipo `"inatividade"` emitido para cada onda aberta em estado `parada` com `patamar_indice >= 1`.
  - **ID estável:** `"i:<onda_id>@<ultima_atividade_em>:p<patamar_indice>"`. A deduplicação já existente (base da aba + IndexedDB entre abas + `tag`) garante exatamente 1 notificação por patamar atingido, e um novo patamar (`p2`) ou um novo ciclo de parada (novo `ultima_atividade_em`) produz novo ID e volta a notificar.
  - **Payload mínimo (sem vazar dados sensíveis/panes):** `chave: "onda #<id>"`, `titulo: "<título da onda> (parada há <patamar>)"`, `projeto` (primeiro projeto da onda, se único/presente), `href: "/#onda-<id>"`.
  - Clicar na notificação foca a aba e abre o accordion da onda (`/#onda-<id>`).
- **Diário da onda (`internal/web/diario.go`):** registrar em `camposDoDiario` e `titulosDoDiario` (mascarando panes): `onda.pausar`, `onda.retomar`, `inatividade.alerta`, `inatividade.resolvida`, `inatividade.aviso_coord` e `inatividade.aviso_coord_falhou`.

### 3. Prompt de destravamento ao coordenador pelo Herdr

- **Política (D6):** enviado **uma única vez no 1º patamar (`patamar_indice == 1`)** por ciclo de inatividade; patamares seguintes (`2h`, etc.) apenas atualizam a marcação na onda e disparam nova notificação no navegador (`GET /avisos`).
- **Mecanismo de entrega:** o daemon da máquina da onda consulta os avisos de inatividade pendentes das ondas próprias da máquina e utiliza o mesmo `pendencias.Avisador` (`Roteado`) já usado para pendências/mensagens:
  - **`herdr` legado:** verifica `herdr agent get` e só envia via `herdr agent prompt` quando o coordenador está `idle` ou `done`.
  - **`herdr-core` (Desktop):** entrega exclusivamente via receptor dedicado do vínculo imutável da onda (`VinculoInstancia`), com chave de operação idempotente durável (`inatividade:<onda_id>:<ultima_atividade_em>:p1`), reconciliando recibos incertos sem duplicar após reinício do daemon.
- **Texto de uma linha:**
  ```text
  [orq] onda #<id> sem atualizações há <patamar> — confira com orq onda ver <id> e orq onda proxima <id> (ou pause com orq onda pausar <id>)
  ```
- **Tratamento de falhas e anti-loop:**
  - `ErrOcupado` (`working`/`blocked`) ou erro transitório: aplica backoff exponencial enquanto a onda continuar parada; se a onda receber atividade ou for pausada/encerrada antes do envio, o aviso pendente é cancelado/superado.
  - `ErrSemCoordenador` (`agent_not_found`, sem pane) ou ausência permanente de receptor no `herdr-core`: marca `aviso_coord_estado = "falhou"` e registra `inatividade.aviso_coord_falhou` no diário, encerrando novas tentativas neste ciclo (a marcação na Central Web e a notificação ao operador seguem ativas).
  - **Invariante crítica:** registrar `inatividade.aviso_coord` ou `inatividade.aviso_coord_falhou` **nunca** altera `ultima_atividade_em` nem reseta o ciclo de inatividade.

## Compatibilidade de schema e API

- **Migration aditiva** (`0039_onda_inatividade_pausa.sql`, ou próximo número livre no `main` na implementação):
  - Novas colunas nulas em `onda`: `pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em` (preenchida inicialmente com o maior `ts` operacional ou `criada_em`), `atividade_passiva_ate`.
  - Tabela de estado/ocorrência de inatividade por onda (`onda_inatividade`) para controlar ciclo (`ciclo_atividade_em`), `patamar_indice`, `patamar_rotulo`, `alerta_em`, `resolvida_em`, estado/recibo do aviso ao coordenador (`aviso_coord_estado`, `aviso_coord_em`, `aviso_coord_erro`, `aviso_coord_chave`).
  - Diretivas de compatibilidade aditiva: `-- orq:leitor-minimo 17` e `-- orq:escritor-minimo 37`.
- **API:** sobe `api.Versao` para `30` mantendo `VersaoMinima = 18` (janela `18..30`), com `versaoMinimaMetodo` = `30` para os novos RPCs (`PausarOnda`, `RetomarOnda`, `AvaliarInatividade`, `AvisosInatividadePendentes`, `ConfirmarAvisoInatividade`, `RegistrarFalhaAvisoInatividade`). Ordem de atualização: subir `orq servidor` antes dos daemons/CLIs.
- **Snapshot:** `VersaoSnapshot` permanece `1` (apenas campos aditivos).

## Fora do escopo

- Botões/rotas POST na Central Web para pausar ou retomar ondas.
- Override de patamares por onda individual (configuração é global).
- Exibição no `orq tui`.
- Canais externos (webhook HTTP, e-mail, Slack/Telegram, `notify-send` ou `herdr notification show`).

## Critérios de aceite

- `orq onda pausar [<id>] [--motivo ...]` pausa a onda, grava `onda.pausar` no diário, exige `operarOnda` e recusa onda já pausada (`onda_pausada`) ou encerrada (`onda_encerrada`).
- `orq onda retomar [<id>]` retoma a onda pausada, grava `onda.retomar` (`automatica: false`), reinicia o relógio de inatividade e recusa onda não pausada (`onda_nao_pausada`).
- Qualquer atualização operacional em onda pausada retoma a onda automaticamente na mesma transação (`onda.retomar` com `automatica: true` e `gatilho`), enquanto sinais passivos (`mr.estado`, cache, monitoramento) não despausam a onda.
- Enquanto pausada, a onda não dispara alertas de inatividade, tem alvos classificados como `espera_legitima` (`onda_pausada`) na vigilância (#167) e é ignorada pelo wakeup (#186).
- Onda ativa sem eventos operacionais nem sinais passivos entra em estado `parada` ao cruzar cada patamar de `ORQ_INATIVIDADE_PATAMARES` (padrão `1h,2h`), gravando `inatividade.alerta` uma única vez por patamar, sem repetir a cada ciclo.
- Onda com worker ativo (`working`/`background_ativo` fresco) ou pipeline `rodando` (fresco) mantém o relógio zerado; após a atividade cessar, a contagem começa do zero a partir do encerramento dela.
- Ficam suprimidos de alerta de parada: espera legítima humana (pendências sem resposta, decisões pendentes, esperas técnicas vigentes, `espera_motivo`, dependências dessas US, e onda `--ate mr-pronta` com todas as US `done` aguardando merge humano), onda pronta para encerrar (`concluída`) e máquina offline.
- Nova atividade real resolve o alerta (`inatividade.resolvida`) e reinicia o relógio para futuros ciclos.
- No 1º patamar atingido, o daemon envia exatamente 1 prompt de destravamento ao coordenador pelo `Avisador` (`herdr` legado apenas em `idle`/`done`, `herdr-core` via receptor dedicado com idempotência), sem enviar novo prompt no 2º patamar; o envio do aviso não reseta o relógio da onda; em pane ausente/sem receptor, registra falha definitiva sem loop infinito.
- `orq snapshot` expõe `pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em` e `inatividade` mantendo `versao: 1`, e `docs/snapshot.md` está atualizado.
- Central Web exibe selo `parada há <idade>`, selo `pausada`, tempo desde a última atividade, estado do aviso ao coordenador, contagem de ondas paradas na barra de situação, ordenação por atenção atualizada e notificações do navegador em `GET /avisos` com tipo `"inatividade"`, ID estável por patamar e clique abrindo `/#onda-<id>`.
- `orq tui` não é alterado.
- `go vet ./...`, `go test -race ./...`, `gofmt -l .`, `scripts/build-frontend.sh` (com `internal/web/estatico/` sincronizado) e `npm run contraste` passam limpos.
