# Acompanhamento orientado a eventos da onda e das US (US #149)

A janela atual é **v18–v23**, com schema 35. As três seções finais descrevem a vigilância, o acompanhamento de todas as ondas e as esperas técnicas.

A #149 introduziu os contratos de acompanhamento por eventos com cursor persistente (`orq onda acompanhar`, `orq us acompanhar`, `orq metricas acompanhamento`), a rota dedicada `POST /api/v1/acompanhamento/eventos`, a migration aditiva `0032_acompanhamento_eventos.sql` (`leitor-minimo 17`, `escritor-minimo 32`) e a janela móvel **API v19** (`17–19`, encerrando `v16`).

## 1. Autoridade, observação passiva e fronteira com #150

- **Observação estritamente passiva:** o produtor local (`internal/acompanhamento`) e os adaptadores (`validar-relatorio.py`, `herdr-workers.sh`, `vigia-agy.sh --classificar`) nunca enviam teclas (`Enter`), prompts, aprovações, consumo de avisos (`aviso_entrega` da #158) nem liberam reservas por relógio.
- **Autoridade exclusiva na Store:** fatos centrais (`pendencia_respondida`, `pr_mesclada`, `pr_fechada`, `pr_reaberta`, `sha_alterado`, `ci_resultado`, `reserva_proxima_vencer`, `reserva_vencida`, `dependencia_satisfeita`) são emitidos transacionalmente pela própria Store. O RPC `RegistrarObservacaoAcompanhamento` aceita somente observações locais tipadas, valida titularidade, máquina vinculada, onda, US, ciclo, reserva, geração e destino, e constrói a chave de deduplicação exclusivamente na Store.
- **Invariante de não-aprovação:** CI verde isolada, tempo decorrido e ausência de resposta **nunca** produzem aprovação, remoção de Draft nem merge.
- **Fronteira com #150:** os scripts da skill instalada (`espera-onda.sh`, `vigia-agy.sh`, `herdr-workers.sh`, `validar-relatorio.py`) permanecem intactos no Vault e são tratados apenas como adaptadores candidatos ou caminhos de contingência operacional separados.

## 2. Entrega repetível, cursor persistente e reconciliação

- **Isolamento do cursor:** cada cursor em `acompanhamento_cursor` é isolado por `(usuario_id, consumidor, escopo_tipo, onda_id, projeto, ref, ciclo, maquina_id)` sem depender de `NULL` em chaves únicas. Gerente em onda alheia lê com `somente_comunicacao = true` e não muta cursor nem opera a onda.
- **Oferta e confirmação explícita de prefixo:** a consulta com `OferecerLote` grava `oferecido_ate_seq` e `oferecido_lote_id`. `ConfirmarCursorAcompanhamento` só confirma `confirmar_seq <= oferecido_ate_seq`, na mesma `geracao_historia` e `esperado_seq` atual. Falha antes ou depois da saída preserva a entrega repetível com `evento_uid` estável.
- **Troca de história pós-restauração:** `acompanhamento_historia.geracao_historia` (renovável via `RenovarHistoriaAcompanhamento`) detecta troca de história mesmo quando o banco restaurado tem `max_seq` maior que o cursor antigo, disparando `reconciliacao_necessaria: true` com `resumo_reconciliado` na mesma transação `REPEATABLE READ`.
- **Espera longa sem conexão de banco presa:** `POST /api/v1/acompanhamento/eventos` inscreve-se no notificador em memória antes da primeira leitura (eliminando corrida entre leitura e inscrição), fecha a transação imediatamente e aguarda com fallback curto de 1 s (compatível com múltiplas instâncias do servidor).

## 3. `agy` em `done`/`idle` com processo ativo e entrega tardia

- Com `done`/`idle` sem relatório válido, o produtor confere vínculo `(pane, sessao_id)` **antes e depois** de consultar filhos. Troca de sessão ou pane no intervalo mantém `estado_desconhecido`.
- Filhos ativos (shell ou processo direto) mantêm `espera_normal` (`background_ativo`) sem contar `worker_parado`. Falha na leitura de filhos ou raízes ausentes nunca prova fim de background (`estado_desconhecido` → `fonte_indisponivel` após `FalhasMax`).
- O estado por tentativa persiste em `acompanhamento_observacao_estado` para sobreviver a reinícios durante a janela de graça `--pos-background-s`.
- Relatório válido entregue tardiamente (exigindo SHA integral de 40 hex, arquivo regular não temporário, hash SHA-256 estável e veredito/contagens na revisão) emite `relatorio_entregue` (`entrega_tardia: true`) e supera alertas anteriores.

## 4. Compatibilidade e rollback na implantação original da API v19

- **Protocolo:** API **v19** com janela móvel `[17..19]` (`v16` encerra na `v19`; `v17` encerra na `v20`; a v21 mantém o piso v18).
- **Barreira em RPC e rota dedicada:** tanto os RPCs v19 quanto `POST /api/v1/acompanhamento/eventos` recusam clientes v17/v18 com HTTP 409 `operacao_incompativel_versao` usando autenticação somente leitura (sem atualizar `ultimo_uso`, `GarantirUsuario` nem diário).
- **Schema e rollback:** `0032_acompanhamento_eventos.sql` declara `leitor-minimo 17` e `escritor-minimo 32`. Em rollback para servidor v18 (schema 31) sobre banco já migrado para 32:
  - um processo `orq servidor` v18 **já aberto** antes da migração mantém leituras compatíveis na Store e recusa qualquer escrita com `banco_somente_leitura`;
  - um **novo processo** `orq servidor` v18 recusa iniciar (`exit 4`, `banco_somente_leitura`), pois `internal/cli/servidor.go` exige capacidade de escrita no arranque;
  - rotas cuja autenticação escreve (`ultimo_uso`) ficam indisponíveis para escrita durante o rollback, devendo-se retornar ao binário v19 (schema 32) para retomar operações com reconciliação.

## 5. Vigilância passiva por US (#167)

Use `orq onda vigilancia 457 --us orq/148` para consultar uma US ou omita
`--us` para listar a onda. A consulta aceita `--output json` e não confirma
lotes. Mostra a idade do fato, o tempo observado, o estado do coordenador,
as entregas por PR, o motivo e a ação sugerida. O ID da ocorrência liga a
consulta aos registros `vigilancia.alerta` e `vigilancia.resolvida` do diário.

O daemon identificado avalia as ondas próprias da máquina, inclusive sem reservas.
O servidor serializa a avaliação e a gravação do diário por transação. A chave
é onda, projeto, referência e ciclo. Uma mudança de motivo conserva a ocorrência.
Na retomada, espera legítima, encerramento ou fim do alvo, o servidor registra
a causa da resolução. A manutenção recolhe até 64 ocorrências encerradas por
passada, mesmo quando já não há ondas abertas no snapshot.

### Como interpretar o sinal

- Um worker em execução, inclusive com filhos ativos, exige observação recente e
  vínculo confirmado com a tentativa. Uma reserva retida após o vencimento
  continua servindo de evidência. Sem observação local, confira a configuração
  de `ORQ_HERDR_WORKERS_SCRIPT` e `ORQ_VALIDAR_RELATORIO_SCRIPT`.
- Uma oferta válida do consumidor `coordenador`, mesmo vazia, cobre a onda ou a
  US no ciclo vigente. A Store agrupa atualizações em intervalos de 20 s.
  Outra máquina, leitura pura, outro consumidor ou oferta em reconciliação
  ficam de fora. Sem sinal operacional prévio, uma renovação recente da reserva
  ainda vigente cobre apenas o worker daquela tentativa.
- Uma entrega válida pendente tem prioridade. Ler o evento, confirmar o cursor
  ou renovar a reserva não comprova processamento. A Store verifica a cabeça
  de cada PR, a versão, a rodada, o ciclo e a tentativa. Uma revisão manual
  sem identificação da PR só serve para PR única. Sem SHA, precisa ter
  vínculo com a reserva ou, na ausência de vínculo, data igual ou posterior
  à entrega. Uma invalidação precisa ser posterior na sequência e corresponder
  à tentativa, versão e PR informada. Uma resposta parcial da forja preserva
  a idade do último SHA observado enquanto a PR continua aberta. Uma transição presa em
  `em_andamento` continua pendente. O relatório validado depois do vencimento
  fica em `vigilancia_entrega`, fora do fluxo acionável. Não libera capacidade
  nem autoriza nova execução.
- Dependências, ordem estrita, decisões abertas e pendências com resposta ainda
  devida explicam a espera. Em qualquer status aberto, o último registro
  de espera explícita precisa ser posterior às entregas pendentes para
  justificá-las. Atualizar outro campo da US não renova essa espera. Em lote, importa a resposta de cada item.
  A presença do pane por si só não comprova acompanhamento. Sem pane registrado
  o diagnóstico informa `sem_pane`. Atividade manual sem sinal observável pode
  exigir conferência humana.

### Tempo e compatibilidade

A janela começa na primeira observação confiável. O limiar é de 10 minutos,
ou 20 minutos quando o coordenador está trabalhando sem progresso atribuível.
O relógio é o da Store. Despacho, transição, mudança de status, revisão
e tratamento de pendências contam como progresso na US. A importação
automática de pendência fica de fora. Criação e renovação de reserva contam
somente para o worker da tentativa. Com o coordenador em `working`, o alerta
aos 20 minutos informa falta de evidência no alvo.
Uma leitura vencida do Herdr, uma amostra repetida do worker ou uma falha
transitória pausam a contagem até a próxima confirmação saudável. Mais de 90 segundos sem amostra válida, regressão
do relógio, máquina offline ou suspensão interrompem a janela. Perda de sinal
preserva a ocorrência como `nao_confirmado` e mantém sua data de início. A vigilância nunca envia prompts,
executa transições ou recupera cursores. A retomada multi-onda cabe à #168.

A API v20 aceita clientes v18–20. Os RPCs `AvaliarVigilancia`,
`RegistrarEntregaVencida` e `ConsultarVigilancia` exigem v20. Atualize o servidor
antes dos clientes. Um daemon v18/v19 online aparece como `cobertura_ausente`.
A migration 0033 preserva leitor mínimo 17 e escritor mínimo 32. Um servidor
schema 32 pode escrever durante rollback, sem alimentar a vigilância. Ao
retornar, revalide o sinal e respeite a lacuna de continuidade.

## 6. Todas as ondas do coordenador (#168, API v21)

A v21 aceita v18 a v21. Apenas os novos RPCs `ListarOndasAcompanhamento` e `ReconciliarEntregasOnda` exigem v21. A rota de eventos mantém o piso v19 e os métodos de vigilância mantêm o piso v20. O schema continua em 33. Uma oferta vazia válida renova a cobertura da #167 a cada 20 segundos sem trocar o lote do cursor. A leitura pura, a reconciliação e as consultas de outra máquina não renovam o sinal.

`orq onda acompanhar` sem ID continua escolhendo a onda aberta mais recente. Use um ID para acompanhar uma onda específica. Para acompanhar o conjunto, resolva o coordenador pelo pane registrado, por `ORQ_COORD` ou por `--coord`.

```sh
orq onda acompanhar --coord equipe --todas --limite-s 60
orq onda acompanhar --coord equipe --todas --continuo --output json --limite-s 600
orq onda acompanhar --coord equipe --todas --somente-leitura
```

A descoberta consulta a cada dois segundos as ondas visíveis do coordenador em todas as máquinas. Ela inclui encerramentos entre consultas, compara US e ciclos e distingue revogação de encerramento. Há até oito pedidos de ondas simultâneos, uma vaga por onda, com revezamento por lote. O comando aguarda mesmo se começar sem ondas. Abertura, inclusão, encerramento, reconciliação, evento e degradação de fonte contam como mudança. O limite padrão é 30 s e o máximo é 7200 s.

No quadro de retomada, envios saudáveis (`em_andamento`), entregas já tratadas e obsoletas são informativos. Com o cursor em dia e fontes saudáveis, só `pendente_avaliacao`, `transicao_em_andamento` e `incerta_conferencia` interrompem a espera por causa do quadro. Uma implementação entregue antes da identificação da PR só é vinculada se a tentativa corresponder a uma única transição.

O modo padrão emite um documento com `motivo`, `registros` e, quando houver, `pendentes`. Cada registro traz o tipo e a onda com máquina, autorização e ciclos. Mesmo sem confirmação, o ID entra em `pendentes` se ainda há páginas do lote. O lote usa o formato singular da v19. Na entrada e na recuperação o quadro reúne tentativas abertas e entregas por sequência, inclusive as confirmadas antes da interrupção. Quando a entrega também está no lote, a sequência remete ao UID desse evento. Estados incertos pedem conferência. A leitura nunca envia prompt, consome aviso, libera reserva ou executa transição.

`--continuo` emite um registro por linha em JSON até o prazo. Combine com `--ate-mudanca=true` para sair na primeira mudança após consultar o conjunto. Um erro de onda é isolado e o fluxo volta a tentar com intervalo crescente. Gerentes em ondas alheias e `--somente-leitura` usam paginação local sem ofertas. `--confirmar=false` deixa a oferta inicial sem confirmação. `--exclusivo` exige `--titular` e vale por onda.

Para retomar, repita o comando com o mesmo usuário e consumidor (padrão `coordenador`). O cursor é compartilhado com a consulta por ID. O avanço só ocorre depois da saída, com até dois segundos adicionais para confirmação. Em caso de `confirmacao_parcial`, stderr indica os IDs pendentes e stdout permanece um único documento. Uma queda entre emissão e confirmação pode reapresentar um UID. Se houver mais páginas, repita o comando ou use o modo contínuo. Ao reiniciar, ondas encerradas com cursor e eventos restantes também entram para concluir o dreno. A restauração do banco requer renovar a história conforme o procedimento da #149.

## Esperas técnicas

A #169 acrescenta a condução do impedimento ao acompanhamento da #149. As seções anteriores descrevem as versões em que cada recurso foi introduzido. Os sete RPCs de espera exigem v22. A migração 0034 exige leitor 17 e escritor 34. Para retomar escritas após um rollback do servidor, use um binário compatível com o schema 34. Consulte as [notas de versão](notas-de-versao.md).

Uma espera técnica pode ser registrada com a US em execução. Para também mudar o status use `us status orq/149 wait --tecnica --motivo "ambiente indisponível"` e os dados de condução. O status de fila, o texto livre de `us espera`, o CI em curso e a espera por capacidade continuam independentes. Anotações livres aparecem com natureza não informada. Limpar a anotação comum preserva a técnica.

```sh
orq us espera orq/149 "ambiente indisponível" --tecnica --responsavel Ana --proxima-acao "repetir o teste" --condicao "ambiente liberado" --chave incidente-1
orq us impedimento listar --onda 468
orq us impedimento atualizar orq/149 --id 7 --revisao 1 --motivo "ambiente indisponível" --responsavel Bia --proxima-acao "repetir o teste" --condicao "ambiente liberado" --chave troca-1
orq us impedimento verificar --onda 468
orq us impedimento resolver orq/149 --id 7 --revisao 2 --evidencia "teste passou no ambiente restaurado" --chave resolucao-1
```

Use o ID e a revisão exibidos na consulta. A atualização substitui todos os dados de condução. Para repetir uma chamada após perda de resposta, use a mesma chave e os mesmos campos. Se omitida, a CLI gera outra chave por execução. Reprogramar exige justificativa em `--evidencia`. Um prazo novo deve ser futuro, por exemplo `--reavaliar-em 2030-01-01T14:00:00-03:00`. Pode acompanhar ou substituir a condição. A condição textual depende de conferência pelo responsável. O prazo vence inclusive no instante indicado.

A vigilância considera a abertura de uma espera técnica vigente e sem lacunas no ciclo atual. Uma troca de responsável ou um alerta de prazo não renova essa data. Uma entrega posterior continua exigindo acompanhamento.

O daemon por onda, o acompanhamento fora do modo de leitura pura e a verificação manual registram alertas de legado incompleto ou prazo vencido no diário e no fluxo de eventos. Cada lote processa até 100 esperas. Sem esses produtores, a consulta ainda calcula o vencimento. Trocar responsável mantém o alerta. Regularização, reprogramação e resolução tornam a ocorrência antiga obsoleta. O cursor permite reentregar o mesmo evento até a confirmação.

O coordenador da onda assume falhas automáticas de aprovação, falta de substituto autorizado ou de revisor independente e persistência após intervenção. A transição pós-escalada reaproveita as esperas das classes da PR. Use `us classe-escalar --modo impedido` com condição ou prazo para atribuição explícita. Atraso não abre pergunta humana. Resolver com evidência libera apenas o impedimento indicado. Uma classe ainda impedida mantém o veto da #158. Durante a análise pendente, a #158 permite reservar para a troca autorizada de executor. Só depois da saída autorizada retome pelo fluxo normal, com as validações de reserva, SHA e revisão. O encerramento manual da onda arquiva as esperas vigentes.
