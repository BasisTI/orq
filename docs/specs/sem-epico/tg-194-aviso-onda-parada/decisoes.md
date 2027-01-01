# Decisões — TG-194

## D1 — Pausa explícita de onda via CLI, sem novas escritas na Central Web
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a pausa explícita de onda entra no escopo da US #194 operável apenas pela CLI (`orq onda pausar` / `orq onda retomar`), mantendo a Central Web restrita às escritas atuais.
- **Fala:** "Opção B"

## D2 — Efeito da pausa e retomada automática por atividade
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** `orq onda pausar` (com `--motivo` opcional) suspende o monitoramento da onda (avisos de inatividade, vigilância #167 e wakeup automático #186) sem bloquear comandos normais; a onda sai da pausa por `orq onda retomar`, `orq onda encerrar` ou automaticamente ao receber atualização operacional na onda, reiniciando o relógio de inatividade.
- **Fala:** "Opção B"

## D3 — Supressão de falsos positivos
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** além de onda pausada, worker ativo (`working`/`background_ativo`) e pipeline `rodando` em MR aberta, ficam suprimidos dos avisos de onda parada a espera legítima por ação humana, onda pronta para encerrar (`concluída` pelo `EncerramentoDe`) e máquina da onda offline.
- **Fala:** "Opção A"

## D4 — Patamares progressivos configuráveis globalmente e controle de ruído
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** os alertas de inatividade usam patamares progressivos configuráveis globalmente (padrão `1h,2h`), disparando uma única vez ao cruzar cada patamar, sem repetir a cada ciclo, reiniciando apenas após nova atividade real (ou retomada de pausa); para silenciar antes, usa-se `orq onda pausar`.
- **Fala:** "Opção A"

## D5 — Canais de aviso: navegador, marcação na onda e prompt ao coordenador
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** além da exposição no `orq snapshot`, a detecção de onda parada atua por três frentes: notificação do navegador na Central Web (`GET /avisos` + `avisos.js`), marcação visual na própria onda e envio de prompt ao coordenador pelo Herdr (`Avisador`) para destravar automaticamente coordenadores travados.
- **Fala:** "Opção A mais uma marcação na própria onda e envio de mensagem para o coordenador pelo herdr (o obejtivo seria destravar automaticamente coordenador travado, como ainda acontece com o Codex)"

## D6 — Envio ao coordenador apenas no 1º patamar e ao operador em todos
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a marcação na onda e a notificação ao operador no navegador (`GET /avisos`) disparam em cada patamar atingido (`1h,2h`), enquanto o prompt de destravamento ao coordenador pelo Herdr é enviado uma única vez no 1º patamar (`1h`). O envio do próprio aviso não reseta o relógio de inatividade.
- **Fala:** "Opção C"

## D7 — `orq tui` fora do escopo da US #194
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1)
- **Decisão:** manter o `orq tui` fora do escopo da US #194, expondo os indicadores de onda parada e pausada apenas no `orq snapshot`, na CLI e na Central Web.
- **Fala:** "Opção B"

## D8 — CLI de pausa/retomada, permissões e eventos do diário
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** `orq onda pausar [<id>] [--motivo <texto>]` e `orq onda retomar [<id>]`, com permissão via `operarOnda` (conflitos `onda_pausada`, `onda_nao_pausada` e `onda_encerrada`); eventos no diário `onda.pausar`, `onda.retomar` (indicando retomada automática e gatilho), `inatividade.alerta`, `inatividade.resolvida`, `inatividade.aviso_coord` e `inatividade.aviso_coord_falhou`, todos cadastrados em `camposDoDiario` e `titulosDoDiario`.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D9 — Definição de atividade real: reset do relógio vs despausa automática
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** eventos operacionais da onda/US resetam o relógio e retomam onda pausada automaticamente; sinais passivos (`mr.estado`, worker ativo `working`/`background_ativo` fresco e pipeline `rodando` em MR aberta fresco) mantêm/resetam o relógio sem despausar onda pausada manualmente; eventos de monitoramento/ruído (`inatividade.*`, `vigilancia.*`, `onda.pane_nome`, `onda.consumo_importado`, `limpar.*`, `*.avisada`, `*.aviso_falhou`, heartbeats) nunca resetam nem despausam.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D10 — Regra detalhada de espera legítima humana
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** suprime inatividade por espera legítima humana quando nenhuma US aberta está acionável pelo coordenador — todas as US `!= done` estão bloqueadas em pendência sem resposta (ou item de lote sem resposta), decisão de classe aguardando humano, espera técnica vigente não vencida, `espera_motivo` explícito ou dependência/ordem estrita de outra US em espera legítima — e também em onda `--ate mr-pronta` onde todas as US estão em `done` restando apenas MRs aguardando revisão/merge humano.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D11 — Configuração global, persistência e entrega segura ao coordenador
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** configuração global no `orq servidor` via `ORQ_INATIVIDADE_PATAMARES` (padrão `1h,2h`; `off` desliga); avaliação autoritativa na Store com migration aditiva (`leitor-minimo 17`, `escritor-minimo 37`, API `v30` mantendo janela `18..30` e `VersaoSnapshot = 1`); daemon da máquina entrega 1 único prompt no 1º patamar via `Avisador` (`herdr` legado em `idle`/`done`, `herdr-core` via receptor dedicado com chave idempotente durável), retentando com backoff em `working`/`blocked` e marcando falha sem loop infinito em pane ausente ou sem receptor.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D12 — Exposição no `orq snapshot` e apresentação na Central Web
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** campos aditivos em `Onda` no snapshot (`pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em`, `inatividade`); na Central Web, selo `parada há <idade>`, selo `pausada`, tempo desde a última atividade e estado do aviso ao coordenador na onda, contagem de ondas paradas na barra de situação, ordenação por atenção `pendência > pipeline falhou > onda parada > MR pronta > resto`, e tipo `"inatividade"` em `GET /avisos` com ID estável `i:<onda_id>@<ultima_atividade_em>:p<patamar>` levando para `/#onda-<id>`.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D13 — Integração da pausa com vigilância (#167) e wakeup (#186)
- **Data:** 2027-01-01
- **Origem:** conversa de planejamento (r1), fechamento
- **Decisão:** enquanto a onda estiver pausada, a vigilância (#167) classifica alvos da onda como espera legítima (`onda_pausada`) sem abrir novos alertas e o wakeup (#186) pula a onda até a retomada.
- **Fala:** "De acordo com as Propostas P1 a P6"

## D14 — Aprovação da spec
- **Data:** 2027-01-01
- **Origem:** TG-194#P1, respondida em 2027-01-01
- **Decisão:** spec aprovada para merge.
- **Fala:** "Aprovar"
- **SHA aprovado:** 81aec100ca924bee85c381a8d30a4b0e1bd4e0d1
