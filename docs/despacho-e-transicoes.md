# Despacho recuperável e transições entre implementação e revisão (US #148)

Este documento descreve os contratos de despacho recuperável (`orq despacho plano`, `orq despacho executar`) e de transições entre implementação e revisão (`orq despacho transicao`) introduzidos na **API v18** (janela móvel `16–18`, migration aditiva `0031_despacho_transicao.sql`, `leitor-minimo 17`, `escritor-minimo 31`).

## 1. Fronteira com #147 e #149

- **#147 (leitura pura):** `orq onda contexto`, `orq us contexto` e `orq despacho preflight` fornecem diagnóstico sem mutações.
- **#148 (esta entrega):** comandos **discretos, síncronos, idempotentes e recuperáveis** de planejamento somente leitura, preparo/envio de despacho e transição após relatório validado. Nenhuma transação de banco fica aberta durante subprocessos locais.
- **#149 (fora do escopo):** acompanhamento contínuo orientado a eventos, cursores de eventos, daemon de reação automática e substituição da espera dedicada (`espera-onda.sh`).

## 2. Plano somente leitura vs Operação com efeitos

### Planos (`orq despacho plano <ref>` e `orq despacho transicao <ref> --plano`)
- Negociam leitura pura via `/api/v1/preflight/versao` (`X-Orq-Preflight-Leitura: 1`) e `/api/v1/preflight/rpc/*` usando `credencial.ClienteSomenteLeitura` (sem `login.lock`, sem refresh token, sem criar `maquina.id` e sem gravar diagnóstico).
- Invocam `selecionar-alias.py` sem `--saida`, Git com `--no-optional-locks` e `herdr api snapshot`.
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

- **Validação estável do relatório:** invoca `validar-relatorio.py` por caminho absoluto confiável, confirma que o SHA-256 do arquivo não mudou durante a validação e exige veredito explícito e contagem de achados (inclusive `0`) na revisão.
- **Ordem correta de persistência e liberação:**
  - Na revisão (`--origem revisao`), `IniciarTransicao` persiste a revisão via `registrarRevisaoTx` **enquanto a reserva produtora ainda está vigente**, preserva resultados separados por `(PR, SHA, versão)` em `transicao_execucao`, registra telemetria `revisao_fim` e **só depois libera a reserva ociosa**.
  - Na entrega (`--origem implementacao`), registra `entrega_rodada` e `relatorio_disponivel` imediatamente (mesmo sem sucessor disponível), libera a reserva ociosa do executor, exclui famílias de **todos** os executores do delta na seleção do revisor e inicia revisão independente **no máximo uma vez** (fechando a lacuna da #436). Sem vaga ou família distinta, marca `aguardando_sucessor` sem reter vaga ociosa.
- **Aprovação, CI e merge humano em `main`:** exige parecer válido no SHA atual, zero Bloqueante/Sério aberto e CI verde (e Sonar OK quando aplicável) no mesmo SHA integral. Projeta `--aprovado <url>=<sha>` em `recursos.json` somente após confirmação da Central, tira Draft apenas quando autorizado e sem pré-condição pendente, e **sempre conclui em `aguardando_merge_humano` para `main`** (merge humano preservado por invariante).
- **Recorrência técnica e decisões humanas (#145/#158):** respeita a decisão única da Central (`corrigir`, `corrigir_classe_com_matriz`, `redesenhar_tecnico`, `escalar_tecnico`, `decisao_humana`, `bloquear_impedimento`), sem contador paralelo.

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

Na base da R1, a migration 0033 exige escritor 33 e mantém leitor 17.
A API 20 aceita 18–20. Os novos RPCs exigem 20. Clientes anteriores também
passam pela guarda e precisam atualizar se não conseguirem indicar o alvo.
Antes de integrar com as PRs #94, #99, #100, #104, #105 e #107, conferir a ordem em main,
renumerar apenas a migration inédita, rever pisos, versão e janela das duas
versões publicadas anteriores e repetir os testes de despacho e rollback.
