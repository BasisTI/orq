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

## Esperas técnicas

A #169 acrescenta a condução do impedimento ao acompanhamento da #149. As referências anteriores à v19 descrevem a implantação original. A janela da #169 está nas [notas de versão](notas-de-versao.md).

Uma espera técnica pode ser registrada com a US em execução. Para também mudar o status use `us status orq/149 wait --tecnica --motivo "ambiente indisponível"` e os dados de condução. O status de fila, o texto livre de `us espera`, o CI em curso e a espera por capacidade continuam independentes. Anotações livres aparecem com natureza não informada. Limpar a anotação comum preserva a técnica.

```sh
orq us espera orq/149 "ambiente indisponível" --tecnica --responsavel Ana --proxima-acao "repetir o teste" --condicao "ambiente liberado" --chave incidente-1
orq us impedimento listar --onda 468
orq us impedimento atualizar orq/149 --id 7 --revisao 1 --motivo "ambiente indisponível" --responsavel Bia --proxima-acao "repetir o teste" --condicao "ambiente liberado" --chave troca-1
orq us impedimento verificar --onda 468
orq us impedimento resolver orq/149 --id 7 --revisao 2 --evidencia "teste passou no ambiente restaurado" --chave resolucao-1
```

Use o ID e a revisão exibidos na consulta. A atualização substitui todos os dados de condução. Para repetir uma chamada após perda de resposta, use a mesma chave e os mesmos campos. Se omitida, a CLI gera outra chave por execução. Reprogramar exige justificativa em `--evidencia`. Um prazo novo deve ser futuro, por exemplo `--reavaliar-em 2030-01-01T14:00:00-03:00`. Pode acompanhar ou substituir a condição. A condição textual depende de conferência pelo responsável. O prazo vence inclusive no instante indicado.

O daemon por onda, o acompanhamento fora do modo de leitura pura e a verificação manual registram alertas de legado incompleto ou prazo vencido no diário e no fluxo de eventos. Cada lote processa até 100 esperas. Sem esses produtores, a consulta ainda calcula o vencimento. Trocar responsável mantém o alerta. Regularização, reprogramação e resolução tornam a ocorrência antiga obsoleta. O cursor permite reentregar o mesmo evento até a confirmação.

O coordenador da onda assume falhas automáticas de aprovação, falta de substituto autorizado ou de revisor independente e persistência após intervenção. A transição pós-escalada reaproveita as esperas das classes da PR. Use `us classe-escalar --modo impedido` com condição ou prazo para atribuição explícita. Atraso não abre pergunta humana. Resolver com evidência libera apenas o impedimento indicado. Uma classe ainda impedida ou aguardando análise mantém o veto da #158. Só depois da saída autorizada retome pelo fluxo normal, com as validações de reserva, SHA e revisão. O encerramento manual da onda arquiva as esperas vigentes.
