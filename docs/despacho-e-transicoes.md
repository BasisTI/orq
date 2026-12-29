# Despacho recuperável e transições entre implementação e revisão (US #148)

Este documento descreve os contratos de despacho recuperável (`orq despacho plano`, `orq despacho executar`) e de transições entre implementação e revisão (`orq despacho transicao`) introduzidos na **API v18** (janela móvel `16–18`, migration aditiva `0031_despacho_transicao.sql`, `leitor-minimo 17`, `escritor-minimo 31`).

## 1. Fronteira com #147 e #149

- **#147 (leitura pura):** `orq onda contexto`, `orq us contexto` e `orq despacho preflight` fornecem diagnóstico sem mutações.
- **#148 (esta entrega):** comandos **discretos, síncronos, idempotentes e recuperáveis** de planejamento somente leitura, preparo/envio de despacho e transição após relatório validado. Nenhuma transação de banco fica aberta durante subprocessos locais.
- **#149 (fora do escopo):** acompanhamento contínuo orientado a eventos, cursores de eventos, daemon de reação automática e substituição da espera dedicada (`espera-onda.sh`).

## 2. Plano somente leitura vs Operação com efeitos

### Planos (`orq despacho plano <ref>` e `orq despacho transicao <ref> --plano`)
- Negociam leitura pura via `/api/v1/preflight/versao` (`X-Orq-Preflight-Leitura: 1`) e `/api/v1/preflight/rpc/*` usando `credencial.ClienteSomenteLeitura` (sem `login.lock`, sem refresh token, sem criar `maquina.id` e sem gravar diagnóstico).
- Usam a seleção de `orq alias selecionar` sem gravar contrato, Git com `--no-optional-locks` e `herdr api snapshot`.
- Retornam `somente_leitura: true`, `elegivel`, `chave_idempotente`, `conteudo_hash`, `escopo_efetivo` (menor escopo entre onda, contrato e ação) e `bloqueios[]`. Saída `0` se elegível, `4` (`ExitConflict`) se bloqueado ou servidor `< v18`.

### Execução (`orq despacho executar <ref>`)
- **Chave estável e conteúdo imutável:** `despacho:<onda_id>:<projeto>/<ref>:c<ciclo>:r<rodada>:<papel>:t<tentativa>` + `conteudo_hash` SHA-256 do alvo, política, escopo, PR/SHA, versão e pacote. Mesma chave com conteúdo divergente retorna `chave_idempotente_divergente`; mudança legítima exige sucessão explícita (`SuperarAnteriorID`).
- **Exclusividade por etapa e efeito:** serializa trabalho via `despacho_efeito_lock` (aba por `aba:<maquina>:<workspace>:<onda>`, recursos por `recursos:<projeto>/<ref>`, worktree por `despacho:<id>:worktree`). Em efeito `incerto`, exige reconciliação antes de transferir titularidade.
- **Worktree e recursos:** se o worktree já existe, valida e reutiliza **preservando commits e arquivos locais** (nunca `reset --hard` ou `clean`). Atualiza `recursos.json` preservando campos alheios.
- **Pane sem foco e `herdr-workers.sh`:** cria aba `<onda>-workers` ou divide pane com `--no-focus` no workspace real; lança agente via `herdr-workers.sh start`; confere modelo efetivo (detectando alertas/degradação como `Switch to gpt-6-luna`) e grava `RegistrarConferenciaDespacho`.
- **Envio único com `token_envio` e sessão:** `ReivindicarEnvioDespacho` emite `token_envio` exclusivamente ao titular vencedor (nunca gravado no diário, plano ou replay). Usa `herdr-workers.sh suporta-sessao` e `prompt --sessao` quando suportado.
  - `entregue` ou `entregue_timeout` (com agente `working` na mesma sessão) → `enviado`.
  - `recusado_sessao_divergente` / `recusado_bloqueado` → `recusado_pre_envio` (distinto de perda de resposta).
  - `nao_confirmado` ou queda em `em_envio` sem prova atribuível à mesma sessão → `entrega_incerta` (zero reenvio automático).

## 3. Transições (`orq despacho transicao <ref>`)

- **Validação estável do relatório:** usa a mesma validação de `orq relatorio validar`, confirma que o SHA-256 do arquivo não mudou durante a validação e exige veredito explícito e contagem de achados (inclusive `0`) na revisão.
- **Ordem correta de persistência e liberação:**
  - Na revisão (`--origem revisao`), `IniciarTransicao` persiste a revisão via `registrarRevisaoTx` **enquanto a reserva produtora ainda está vigente**, preserva resultados separados por `(PR, SHA, versão)` em `transicao_execucao`, registra telemetria `revisao_fim` e **só depois libera a reserva ociosa**.
  - Na entrega (`--origem implementacao`), registra `entrega_rodada` e `relatorio_disponivel` imediatamente (mesmo sem sucessor disponível), libera a reserva ociosa do executor, exclui famílias de **todos** os executores do delta na seleção do revisor e inicia revisão independente **no máximo uma vez** (fechando a lacuna da #436). Sem vaga ou família distinta, marca `aguardando_sucessor` sem reter vaga ociosa.
- **Aprovação, CI e merge humano em `main`:** exige parecer válido no SHA atual, zero Bloqueante/Sério aberto e CI verde (e Sonar OK quando aplicável) no mesmo SHA integral. Projeta `--aprovado <url>=<sha>` em `recursos.json` somente após confirmação da Central, tira Draft apenas quando autorizado e sem pré-condição pendente, e **sempre conclui em `aguardando_merge_humano` para `main`** (merge humano preservado por invariante).
- **Recorrência técnica e decisões humanas (#145/#158):** respeita a decisão única da Central (`corrigir`, `corrigir_classe_com_matriz`, `redesenhar_tecnico`, `escalar_tecnico`, `decisao_humana`, `bloquear_impedimento`), sem contador paralelo.

A seleção de alias e a validação do relatório rodam em Go por padrão, sem scripts em `ORQ_SKILL_DIR`. Para instalações legadas, `--seletor` e `--validador-relatorio` permitem substituir cada operação por um executável externo. Informe caminhos absolutos confiáveis. A CLI verifica esses caminhos antes de acessar a Central.

### Vínculo da tentativa em cada efeito

- **Identidade no envio:** a tentativa é serializada por `despacho:<id>:execucao` inclusive entre instâncias do mesmo titular e separa o painel esperado da sessão observada. O painel escolhido pela criação ou reutilização validada (workspace, agente e reserva) é fixado na Store via operação específica `VincularDestinoDespacho` **antes** de `RenovarReserva` e de `StartAgente`/`EstadoAgente` (condicionada à execução, titular, reserva vigente e geração; idempotente na repetição exata, omissão preserva o valor, vazio explícito, espaços e troca de identidade são recusados). Quando ainda não há sessão vinculada, abre-se o lock write-ahead `despacho:<id>:vinculo_sessao` antes de consultar o Herdr: se o snapshot válido já trouxe sessão no painel esperado, ela é vinculada antes de `RenovarReserva` e `EstadoAgente` (garantindo que erro antes ou depois do commit da renovação da reserva preserve o vínculo e impeça adoção de sessão substituta na retomada); se faltava sessão, só se admite a primeira sessão não vazia observada nesse mesmo painel esperado (leitura de outro painel produz apenas diagnóstico em `falha_parcial` e permite nova leitura do painel esperado). Falha antes do commit mantém `vinculo_sessao` incerto e bloqueia adoção automática (`vinculo_sessao_incerto`); efeito concluído sem sessão ou contradição de pane entre reserva e execução também bloqueiam (`vinculo_sessao_inconsistente`, `destino_inconsistente`); perda da resposta após commit preserva o vínculo na Store e permite recuperação legítima do destino original. `AtualizarDespachoExecucao` não cria nem altera destino (aceita apenas omissão ou repetição exata dos campos já vinculados para compatibilidade), `ReivindicarEnvioDespacho` exige sessão preenchida e identidade completa compatível, e `ConfirmarEnvioDespacho` registra a evidência separadamente sem mutar `sessao_id` (evidência divergente após possível transmissão sinaliza `entrega_incerta` preservando o destino original e sem reenvio automático).
- **Checkout no envio:** o HEAD do worktree é reconferido imediatamente antes de `ReivindicarEnvioDespacho`, depois das leituras do pane; HEAD diferente do SHA alvo para em `falha_parcial` (`sha_local_divergente`) sem tocar no trabalho local.
- **Ociosidade do produtor:** a liberação da vaga recupera agente, pane e sessão do `despacho_execucao` da reserva produtora e exige que estado e filhos repitam esse vínculo. Sessão diferente ou ausente retém a vaga (e, por ela, o sucessor).
- **Produtor em todas as PRs e no replay:** `IniciarTransicao` confere modelo, esforço e família declarados contra a conferência da reserva produtora antes de qualquer escrita, inclusive quando a chave idempotente já existe e na 2ª PR da rodada. Um novo SHA da mesma PR na mesma versão é recusado (`sha_divergente_mesma_versao`) antes de gravar.
- **Resumo multi-PR:** `revisao_rodada` recebe resultado, contagens, SHA e causa da PR decisiva (maior severidade do veredito, depois mais bloqueantes e sérios, depois a menor URL), igual em qualquer ordem. A causa declarada por PR fica em `achados_json.causa_retorno` da transição.
- **Itens aplicados:** o envio declara o subconjunto de itens de lote que aplica (`--item-aplicado <codigo>:<versao>`, `PedidoEnvioDespacho.ItensAplicados`). A Store confere código e versão contra os itens respondidos e pendentes do escopo antes de transmitir e, após a confirmação, consome só esses (versão editada depois vira `divergencia_pos_consumo`). Sem seleção, nada é consumido. O `despacho.enviado` do diário guarda os itens aplicados.

## 4. Recuperação em caso de falha parcial ou efeito incerto

1. **Falha parcial antes de `em_envio` (`falha_parcial`):** corrija a causa (ex.: Herdr indisponível, modelo divergente) e reexecute `orq despacho executar` com os mesmos parâmetros. Worktree, commits locais, pacote e `recursos.json` já criados são preservados.
2. **Envio incerto (`em_envio` / `entrega_incerta`):**
   - **Nunca** execute `orq reserva liberar` nem envie outro prompt manualmente: o servidor v18 bloqueia `LiberarReserva` (`envio_pendente_reconciliacao`) e `SolicitarRetomada` (`envio_despacho_incerto`).
   - Reexecute `orq despacho executar` com a mesma chave para reconciliar pela sessão real (`working` na mesma sessão promove a `enviado` sem reenviar).
   - Se o agente estiver `idle`/`done` sem prova atribuível à tentativa, abra decisão tipada vinculada ao despacho (`AbrirDecisaoReenvioDespacho`), sem gastar tentativa de retomada da #145.
3. **Contingência manual:** só utilize comandos manuais após consultar `ConsultarDespachoExecucao` / `ConsultarTransicaoExecucao` e reconciliar qualquer efeito já iniciado.

## 5. Compatibilidade, janela de API e rollback

- **Protocolo:** API v18 com janela móvel `[16..18]` (`v15` encerra na `v18`; `v16` encerra na `v19`; `v17` encerra na `v20`). Clientes `v16` e `v17` seguem operando seus RPCs compatíveis; tentativas de chamar RPCs v18 a partir de clientes antigos recebem `operacao_incompativel_versao` antes de qualquer efeito.
- **Schema e rollback:** migration `0031_despacho_transicao.sql` é puramente aditiva (`leitor-minimo 17`, `escritor-minimo 31`). Em rollback para servidor v17 (schema 30) sobre banco já migrado para 31, o servidor antigo abre apenas em modo leitura (impedindo que um escritor schema 30 libere ou reatribua reservas com envio pendente em `despacho_execucao`).

## Validação de variantes antes da nova revisão (orq #172)

A partir da segunda rodada distinta de uma causa na mesma US, ciclo e PR,
o executor precisa demonstrar cada variante, inclusive menor. A/B/A na
mesma classe conta três rodadas e exige duas provas. Para A, os dois ids
devem aparecer juntos. Duas variantes na primeira rodada contam uma rodada.
Modelo, esforço e severidade permanecem no histórico. O critério de aprovação
por severidade não muda. Uma PR já aprovada no mesmo SHA continua aprovada.

1. Finalize o relatório antes de calcular seu SHA-256. Execute a transição
   de implementação com a reserva e a geração do executor conferido. Mesmo
   com lacunas, a entrega é registrada e a reserva ociosa pode ser liberada.
   O sucessor fica em `aguardando_sucessor`, com saída 4 e
   `validacao_variantes_incompleta`. O plano apenas antecipa o diagnóstico.
2. Consulte `orq us variantes orq/172 --ciclo 1 --rodada 4 --pr https://github.com/BasisTI/orq/pull/88 --sha aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa --versao-entrega 1 --output json`.
   Confira `historico`, `rodadas_por_causa`, `variantes` e `lacunas`.
   O campo `produtor` identifica a implementação vigente pelo relatório,
   rodada, reserva e geração. Para o fluxo direto também é necessário
   registrar a entrega por transição. Uma retomada legada sem relatório
   verificável não comprova a correção.
3. Com os valores reais da consulta, registre `orq us validar-variantes orq/172 --arquivo matriz.json`.
   Exemplo de lote parcial com dados ilustrativos

```json
{
  "ciclo": 1,
  "rodada": 4,
  "pr_url": "https://github.com/BasisTI/orq/pull/88",
  "sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "versao_entrega": 1,
  "produtor": {
    "rodada": 4, "reserva_id": 21, "geracao": 3,
    "relatorio_hash": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  },
  "chave": "cache-r4-a-1",
  "itens": [
    {
      "classe_causa": "cache", "variante": "A", "achados": [10, 25],
      "caso": "TestCacheInvalido com duas leituras",
      "resultado": "aprovado",
      "evidencia": "artefato testes-r4.log linha 72, PASS TestCacheInvalido"
    }
  ]
}
```

4. Complete as demais variantes e repita a transição com os mesmos bytes do
   relatório. Não edite o relatório para anotar o lote. A última prova de
   cada variante no alvo prevalece. Um novo lote pode corrigir `falhou`
   no mesmo SHA e versão após repetir o caso. Repetir uma chave com os
   mesmos dados é idempotente, conteúdo diferente conflita. Outra rodada
   de destino, versão, produtor, relatório ou SHA exige cobertura própria.
   Novo achado da variante invalida a lista anterior. A implementação deve
   ser posterior à última rodada de revisão da PR, inclusive quando a última
   devolução trouxe outra causa. A nova revisão pode ocorrer na rodada da implementação.
   Enquanto houver decisão, redesenho ou análise pendente da recorrência,
   a cobertura permanece incompleta mesmo com as provas aprovadas.

Use uma referência e um trecho sanitizado por caso, sem segredos. A Central
não executa os casos nem busca artefatos. O revisor independente confere
as provas. A matriz não resolve decisões, redesenhos nem vetos. Para dispensar
uma variante superada, a resposta humana da classe na PR precisa incluir uma
linha exata como `Dispensar [10,25] A`, com ids ordenados. A decisão deve
estar resolvida pelo fluxo de classe. Em lote vale a versão consumida do
item correspondente. A consulta identifica a pendência da dispensa.

No vínculo manual, informe `orq despacho validar --contrato contrato.json
--reserva ID --pr URL --versao-entrega N`. A retomada aceita um prefixo
compatível de pelo menos sete caracteres e confere a matriz com o SHA
integral do despacho.

O despacho de revisão com PR usa a identidade canônica da forja na chave
da tentativa e na reserva, que inclui também o ciclo. PRs distintas podem
prosseguir na mesma rodada respeitando capacidade, worktree e sessão.
O envio revalida a cobertura na transação que reivindica o prompt. Uma
mudança remota posterior à leitura da forja ainda exige reconciliação.

A migration 0036 exige escritor 36 e mantém leitor 17. A API v25 aceita
v18–v25. Os dois RPCs da matriz e os campos de PR e versão no alvo de
`RegistrarDespacho` exigem v25. Clientes anteriores passam pela mesma
validação de cobertura e precisam atualizar quando faltar o alvo da revisão.
Veja [atualização coordenada](atualizacao-coordenada.md) para a ordem de
integração e o retorno a uma versão anterior.

## Marcos automáticos da rodada (orq #171)

A confirmação de envio grava `despacho` e, para revisão, `revisao_inicio` no mesmo commit do estado enviado. Uma entrada por status com papel e rodada explícitos também abre a fase quando não há despacho controlado. A criação, a adição à onda e a liberação de dependência registram a entrada na fila, mesmo sem despacho. O primeiro início de planejamento ou implementação completa o papel e a rodada. A revisão nunca consome essa entrada. A devolução abre a fila da próxima implementação na mesma transação da decisão, antes da tentativa de reservar o executor. A fila permanece aberta em `aguardando_sucessor`, inclusive após reinício. O despacho da rodada correspondente fecha a espera.

Para a revisão, a criação da transição e o aceite da CI da mesma PR e SHA podem chegar em qualquer ordem. O segundo fato abre a fila, identificada pela transição de origem até o envio. O envio automático ou manual, a mudança de status e a renovação com status usam a mesma regra. A transição, a PR canônica e o SHA conhecidos precisam concordar. Sem identificador, apenas uma fila compatível e livre da mesma onda, US, ciclo e rodada pode ser consumida. Ambiguidade ou início anterior à liberação deixam a lacuna visível, sem abertura retroativa. Repetir a decisão, o aceite ou o envio preserva a primeira marcação. Clientes v18 a v23 podem repetir a chave de um despacho confirmado mesmo após um bloqueio de modelo. O bloqueio continua valendo para novos envios.

A pendência vinculada à US abre bloqueio mesmo em espera sem papel ou rodada. Uma resposta integral marca a resposta. Só o retorno à atividade ou envio confirmado fecha a espera. A baixa administrativa isolada mantém a lacuna de retomada. Uma decisão de revisão com abertura unívoca e sem relatório fecha a revisão com a causa `entrega_ausente`.

O produtor da #149 verifica relatórios nas ondas abertas da própria máquina. Usa o diretório do pacote sob `ORQ_TRABALHO_DIR` ou, sem pacote local, `<projeto>/TG-<ref>/<papel>/r<N>/relatorio.md`. A revisão prévia e a pasta de specs ficam fora da coleta. O produtor ignora temporários, recusa links abaixo da raiz configurada e limita cada arquivo a 2 MiB. Confere a captura antes e depois da validação. O daemon desacoplado herda as opções dos scripts de validação, Herdr e vigia.

Sem script, o relatório precisa identificar projeto e US (por exemplo, `orq #171`), papel e uma linha `Rodada: 2`. Implementação e revisão precisam do SHA integral. A revisão exige parecer canônico. Planejamento pode entregar sem commit. A Central confere reserva, geração e vínculo com o despacho, incluindo PR e SHA quando disponíveis. A descoberta não atribui R1 por omissão. Identidade incompleta deixa lacuna.

Entrega em implementação ou planejamento gera `relatorio_disponivel`. Parecer gera `revisao_fim`. O início da transição reaproveita o mesmo marco por produtor e PR. Uma revisão registrada pode comprovar o fim mesmo na ausência de arquivo. O diário recebe um único `us.telemetria` por chave, inclusive no replay das chamadas de clientes antigos. Um digest divergente da mesma tentativa segue o tratamento de relatório inválido da #149.

Uma captura tardia de tentativa controlada deve corresponder ao período de vigência da reserva e ao despacho enviado na onda original. Essa leitura serve apenas à medição. Não autoriza transição, não altera o estado do worker e não dispensa a conferência de identidade para a decisão operacional. Um arquivo removido antes de qualquer observação ou sem vínculo verificável não permite reconstruir o horário.
