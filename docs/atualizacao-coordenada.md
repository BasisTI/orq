# Atualização coordenada e reversão (servidor, CLI, plugin e daemon)

Roteiro operacional para viradas de versão do `orq` que sobem `api.Versao` (US #144 / Roadmap 2E).

## Por que uma migration aditiva não resolve compatibilidade RPC

O `orq` separa duas compatibilidades:

1. **Banco de dados (schema):** migrations aditivas declaram `-- orq:leitor-minimo` e `-- orq:escritor-minimo`. Por exemplo, as migrations `0021`, `0022` e `0023` mantêm `leitor-minimo 17` e `escritor-minimo 19`: um `orq servidor` anterior (ex.: schema 22 / API 8 ou schema 23 / API 9) continua abrindo e escrevendo no banco migrado sem corromper nem apagar eventos anteriores.
2. **RPC HTTP (`X-Orq-Api`):** a partir da API v14 (US #151), `api.ConferirVersao` mantém uma **janela móvel de compatibilidade** (`[VersaoMinima..Versao]`, cobrindo a versão atual e pelo menos duas versões publicadas anteriores em `main`; na v14, `v10–v14`). Clientes dentro da janela continuam operando normalmente e recebem aviso antecipado na Central (`/maquinas`) e via cabeçalhos HTTP antes do encerramento do suporte. Quando há divergência **fora da janela**:
   - cliente abaixo do piso (`v < VersaoMinima`) recebe HTTP 409 `cliente_desatualizado` (orientando `orq upgrade`);
   - cliente acima do servidor (`v > Versao`) recebe HTTP 409 `servidor_desatualizado` (orientando atualizar e reiniciar o `orq servidor`).
   Em ambos os casos, a operação é bloqueada **antes** de qualquer escrita operacional e **nenhum evento anterior é apagado**. Servidores anteriores à v14 ainda exigiam igualdade exata.

Consequência prática: a partir da v14, atualizar o `orq servidor` não interrompe ondas em andamento em máquinas com CLI/daemon dentro da janela (`v10` ou `v13`), permitindo atualização gradual máquina por máquina (veja a matriz completa em [notas-de-versao.md](notas-de-versao.md)).

## Matriz de referência (2C → 2D → 2E)

| Etapa | `api.Versao` | `Schema()` | `leitor-minimo` / `escritor-minimo` | Observação |
|---|---|---|---|---|
| 2C (US #142) | 8 | 22 | 17 / 19 | Reservas de capacidade |
| 2D (US #143) | 9 | 23 | 17 / 19 | Observação e aviso antecipado de CI |
| 2E (US #144) | 10 | 24 | 17 / 19 | Métricas integradas (`espera_ci_s` por ciclo de origem, P50/P90 de ciclos completos, lacunas) e controle de despacho |
| 2F (US #145) | 13 | 27 | 17 / 19 | Retomada idempotente, classes de causa por PR/achado e métricas de recorrência (v11/v12 intermediárias no PR #78) |
| Janela móvel (US #151) | 14 (aceita `10..14`) | 28 | 17 / 19 | Janela móvel de compatibilidade de API, avisos antecipados e diagnóstico isolado por componente (`daemon`/`cli`) |
| Classificação (US #170) | 23 (aceita `18..23`) | 35 | 17 / 34 | Registro opcional por dono, US e ciclo. A v19 permanece aceita. |
| Marcos por onda (US #171) | 24 (aceita `18..24`) | 35 | 17 / 34 | Procedência de observações e tempos por onda. Sem migration. |
| Validação de variantes (US #172) | 25 (aceita `18..25`) | 36 | 17 / 36 | Provas do executor e validação antes da revisão. |

Antes de integrar PRs paralelas que alterem API ou migrations, confira a ordem em main. Atribua o próximo número livre à migration ainda inédita, preserve os pisos publicados e recalcule a janela preservando os clientes ativos e pelo menos duas versões publicadas anteriores. Confira também `central.APIClassificacao`, a matriz de métodos e os testes de aviso. Na v25, os avisos de encerramento para v18 a v24 apontam respectivamente para v26 a v32.

Clientes v18 a v22 recebem contexto e métricas no formato anterior. O RPC `RegistrarClassificacao` exige v23. Sobre o schema 35, um servidor com schema 34 pode voltar a escrever sem apagar classificações. Após a 0036 esse retorno permite apenas leitura. Os schemas 32 e 33 continuam limitados à leitura pela migration 0034. Para esse rollback use clientes da janela do servidor anterior.

## Sequência de atualização coordenada

Execute em janela curta sem despachos em andamento:

1. **Pré-voo (antes da virada):**
   - Anotar versões atuais (`orq version`, `GET /api/v1/versao`, tag de imagem do `orq servidor`).
   - Confirmar que não há reservas críticas no meio de uma transição (`orq reserva listar`).
   - Guardar snapshot de conferência (`orq snapshot --incluir-encerradas > antes.json`).
2. **Banco e `orq servidor`:**
   - Publicar a nova imagem (`ghcr.io/basisti/orq:production-AAAA.MM.DD.N`) e atualizar o deployment do `orq servidor`.
   - Ao subir, o `orq servidor` aplica migrations aditivas pendentes sob trava de escrita em uma transação única.
   - Validar `GET /saude` (`ok`) e `GET /api/v1/versao` (confirmando `api`, `schema` e `banco`).
   - Durante o intervalo entre o passo 2 e o passo 3, clientes antigos recebem `cliente_desatualizado` sem perder eventos.
3. **CLI, plugin do Herdr e `orq daemon` (em cada máquina):**
   - Rodar `orq upgrade` (ou `orq upgrade --ref <tag|commit>`).
   - O `orq upgrade` atualiza o binário do `go install` e o plugin do Herdr (`herdr plugin install`), sincroniza links estáveis, para o daemon antigo (guardando backup `orq-anterior`), sobe o daemon novo e confere a versão contra o `orq servidor`.
   - Se o daemon novo falhar ao subir, o `orq upgrade` restaura automaticamente o daemon anterior e retorna `upgrade_incompleto`.
4. **TUIs abertas:**
   - Reabrir qualquer `orq tui` listado em `tuis_para_reabrir`.
5. **Validação pós-virada:**
   - Conferir `orq version`, `orq plugin doctor`, `orq snapshot`, `orq metricas` e `orq reserva listar`.
   - Conferir que eventos históricos (diário, revisões, telemetria, reservas e observações de CI) permanecem íntegros.

## Reversão (rollback)

Caso a versão nova precise ser revertida após a virada:

1. **Drenar tentativas e confirmar barreira no banco (antes de reverter):**
   - Confirmar que não há tentativas ativas pendentes (`orq reserva listar`) e drenar entregas em andamento antes de trocar o binário do servidor.
   - A migration `0024` instala a barreira `revisao_rodada_proteger_controlada_trg`: qualquer `UPDATE`/`DELETE` vindo de escritor anterior (API 9 / schema 23, que não sinaliza `orq.escritor_revisao_2e = 'on'`) sobre rodadas controladas (`reserva_id IS NOT NULL`) é bloqueado no PostgreSQL sem alterar a revisão nem o diário, enquanto escritas legadas legítimas (`INSERT` ou `UPDATE` em linhas com `reserva_id IS NULL`) seguem permitidas.
2. **Reverter `orq servidor`:**
   - Voltar a imagem/binário do `orq servidor` para a tag/commit anterior (ex.: API 9/schema 23 ou API 8/schema 22).
   - Não é necessário desfazer migrations aditivas quando `leitor-minimo` e `escritor-minimo` continuam compatíveis com o binário anterior (schema 22 e 23 aceitam leitura 17+ e escrita 19+).
   - Conferir `GET /saude` e `GET /api/v1/versao`.
3. **Reverter CLI, plugin e daemon em cada máquina:**
   - Rodar `orq upgrade --ref <commit-ou-tag-anterior>` (ou restaurar o binário/plugin anterior e reiniciar `orq daemon --detach`).
   - Reabrir TUIs abertas.
4. **Validação pós-reversão e retomada para v10:**
   - Conferir que `GET /api/v1/versao` e `orq version` reportam a mesma `api.Versao`.
   - Conferir que `orq snapshot` e `orq diario` preservam integralmente os eventos gravados antes e durante a janela (nenhum evento apagado).
   - Validar uma escrita legada autorizada na versão revertida (ex.: criar reserva, atualizar status ou registrar revisão legada sem vínculo 2E) e confirmar que tentativas de alteração em rodadas controladas (`reserva_id IS NOT NULL`) são bloqueadas pela barreira.
   - **Diagnóstico esperado na v9 (M1):** ao bater na barreira `revisao_rodada_proteger_controlada_trg`, o binário anterior (v9) reporta erro interno/genérico cuja causa inclui `SQLSTATE P0001` (`rodada controlada (reserva_id=...) protegida contra escrita de versão anterior sem vínculo de tentativa`), confirmando que a linha controlada e o diário permaneceram intactos.
   - Ao retornar para v10, conferir conteúdo (`resultado`, `sha`, `achados`) e produtor (`reserva_id`, `geracao`) das rodadas controladas em `orq snapshot` e `orq metricas`.

## Verificação em ambiente descartável

Os testes automatizados em `internal/api/compat_2e_test.go` e `internal/cli/integracao_2e_test.go` exercitam em Postgres e servidores HTTP descartáveis:

- bloqueio por incompatibilidade RPC (`cliente_desatualizado` e `servidor_desatualizado`) preservando todos os eventos anteriores (conferidos por ID, tipo, projeto, ref e detalhe);
- ida e volta de versões RPC (servidor simulando API anterior e servidor API 10 alternados contra o mesmo banco migrado aditivamente) e compatibilidade de leitura/escrita após rollback de schema (22/23 sobre banco 24);
- fluxo ponta a ponta com Herdr falso, forja simulada, reservas, conferência com bloqueio real por divergência e métricas.

O ensaio de binários reais (`orq` API 9 ↔ `orq` API 10, incluindo CLI e servidor) é executado em ambiente descartável separado durante a validação da entrega, sem tocar a Central compartilhada.

## Semântica das métricas e do controle de despacho (Desenho A — US #144)

- **Vínculo de despacho:** cada tentativa vincula reserva, geração, pane, ciclo, papel, rodada, contrato e SHA (obrigatório em revisão). A conferência pode ocorrer na mesma transação de `orq reserva renovar --contrato ...`; qualquer divergência de modelo, esforço, harness, família ou pane é persistida (commitada) e invalida confirmações anteriores até nova conferência positiva válida.
- **Origem histórica de CI:** `(us_projeto, us_ref, us_ciclo, onda_id)` é congelada no `INSERT` (inclusive por trigger para escritores v9 após rollback) e preservada integralmente em `UPDATE`/`ON CONFLICT`, inclusive quando `NULL` (origem incerta permanece lacuna em `observacoes_ci_sem_ciclo_origem`).
- **Ciclos e percentis (`P50`/`P90`):** filtros por `--modelo` ou `--familia` selecionam os ciclos em que o modelo/família atuou e medem todos os marcos desses ciclos. Apenas ciclos completos — com marco inicial, conclusão comprovada no recorte, sem truncamento em `--de`/`--ate` e sem despachos, revisões ou bloqueios em aberto — entram nos percentis de ciclo; ciclos parciais preservam `caminho_critico_s` e são contabilizados em `lacunas.ciclos_incompletos`.

## Integração da captura de marcos (orq #171)

A base 3266d4b já inclui as migrations 0032 a 0035 e a classificação por dono da #170. A v24 mantém o schema 35, os pisos de leitor 17 e escritor 34 e a janela contínua desde v18, inclusive o cliente ativo v19. Atualize o servidor antes dos produtores. Em caso de retorno à v23, volte também os clientes v24.

A rota de acompanhamento exige v19, a vigilância v20, a descoberta e a reconciliação v21, as esperas técnicas v22 e a classificação v23. A partir da v24 o produtor pode enviar `modificado_em` e `somente_metrica`. Desde a v24 o cliente recebe `tempos_por_onda` nas métricas. O servidor distingue observações históricas restritas a métricas das entregas de reservas vencidas usadas pela vigilância.

Antes de integrar outras PRs, revalide a ordem em main, versões de introdução, janela, SHAs da matriz de binários, numeração de migrations inéditas e pisos. Confira a leitura da #165 na PR #96, inclusive a separação por tentativa e planejamento e a exclusão de estimativas dos totais comprovados.

## Integração da validação de variantes (orq #172)

Sobre a base `d6c5d70`, com os marcos da #171 e o histórico da #165,
aplique a 0036 com o servidor v25 antes de
atualizar os clientes. A janela continua aceitando v19 e todas as versões
entre v18 e v25. A validação de revisão na Store vale para toda a janela.
A consulta e o registro de provas e os novos campos de `AlvoDespacho`
exigem v25. As versões de introdução dos contratos anteriores permanecem
as indicadas acima.

Após a migração, servidores com schema 17 a 35 só leem. Para retomar
escritas use um servidor compatível com o piso 36. Um escritor anterior
poderia liberar uma revisão sem as provas. Antes de integrar outra PR
com alterações concorrentes, confira a base, a numeração ainda inédita,
os pisos e a matriz de binários históricos, inclusive v19 e v24.
