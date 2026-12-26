# Acompanhamento orientado a eventos da onda e das US (US #149)

Este documento descreve os contratos de acompanhamento por eventos com cursor persistente (`orq onda acompanhar`, `orq us acompanhar`, `orq metricas acompanhamento`), a rota dedicada `POST /api/v1/acompanhamento/eventos`, a migration aditiva `0032_acompanhamento_eventos.sql` (`leitor-minimo 17`, `escritor-minimo 32`) e a janela móvel **API v19** (`17–19`, encerrando `v16`).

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

## 4. Compatibilidade, janela de API v19 e rollback

- **Protocolo:** API **v19** com janela móvel `[17..19]` (`v16` encerra na `v19`; `v17` encerra na `v20`; `v18` encerra na `v21`).
- **Barreira em RPC e rota dedicada:** tanto os RPCs v19 quanto `POST /api/v1/acompanhamento/eventos` recusam clientes v17/v18 com HTTP 409 `operacao_incompativel_versao` usando autenticação somente leitura (sem atualizar `ultimo_uso`, `GarantirUsuario` nem diário).
- **Schema e rollback:** `0032_acompanhamento_eventos.sql` declara `leitor-minimo 17` e `escritor-minimo 32`. Em rollback para servidor v18 (schema 31) sobre banco já migrado para 32:
  - um processo `orq servidor` v18 **já aberto** antes da migração mantém leituras compatíveis na Store e recusa qualquer escrita com `banco_somente_leitura`;
  - um **novo processo** `orq servidor` v18 recusa iniciar (`exit 4`, `banco_somente_leitura`), pois `internal/cli/servidor.go` exige capacidade de escrita no arranque;
  - rotas cuja autenticação escreve (`ultimo_uso`) ficam indisponíveis para escrita durante o rollback, devendo-se retornar ao binário v19 (schema 32) para retomar operações com reconciliação.

## Todas as ondas do coordenador (#168, API v20)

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
