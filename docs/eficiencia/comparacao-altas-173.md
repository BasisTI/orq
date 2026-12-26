# Cinco Altas após a #149 — parcial de 26/12/2026

**0 de 5 ciclos completos comprovados. Faltam cinco.** Seis Altas da onda 468 chegaram a `done` com revisão aprovada e PR pronta. A Central informa `ciclo_completo=false` nas seis. Há um evento de telemetria para a #167 e zero para as outras cinco. As aprovações permitem medir rodadas, mas a duração integral continua desconhecida. O estudo permanece aberto.

A ordem observada dessas seis é #167, #170, #168, #169, #172 e #171. As primeiras cinco **candidatas da 468** tiveram 3, 2, 2, 2 e 2 rodadas, seis devoluções e uma classe recorrente. A #171 teve quatro rodadas. Esse recorte não estabelece as primeiras cinco elegíveis do dono. A #467 já tinha trabalho em curso, há classificações ausentes e a plataforma-iac/81 c2 estava em execução.

A hipótese da [#155](https://agile.basis.com.br/project/orq/us/155) exige mediana de até quatro rodadas sem aumento dos defeitos relevantes após aprovação. Não há acompanhamento pós-aprovação comparável em nenhum dos três grupos. Regressão em revisão é outra medida. Não há conclusão sobre a meta, tendência, efeito da #149 ou superioridade de modelos. A meta não limita revisões.

## Quando a #149 estava disponível

Instantes em UTC. A cadeia de implantação até o ReplicaSet foi conferida pela coordenação e registrada no contrato da [#173](https://agile.basis.com.br/project/orq/us/173). Os demais marcos foram confrontados com o código e o estado local na coleta.

|Data e hora|Evidência|O que estabelece|
|---|---|---|
|25/12 12:21:26|[d0316df](https://github.com/BasisTI/orq/commit/d0316df3e4d68b679027676ffa85f4e815962c3b), PR #89|Introdução da API 19|
|25/12 12:34:56|Início do [run 51785903354](https://github.com/BasisTI/orq/actions/runs/51785903354), concluído com sucesso|Imagem production-2026.12.25.43|
|25/12 12:41:57|Application orq-production, histórico 31, deployedAt, revisão argocd-apps bf9fd3a88843d3f302b4df38b48113c279935e9d, manifests/orq/overlays/production/kustomization.yaml|Sincronização da .43|
|25/12 12:41:58|ReplicaSet orq-8f9b4df57, revisão 31|Criação, sem horário exato de prontidão|
|25/12 12:42:06 e 12:42:54|aviso-api.json, daemon e CLI, respectivamente, cliente 18 e servidor 19|Servidor já respondia em v19. Clientes ainda em v18|
|25/12 14:12:56 e 18:46:37|daemon.log.1, início e recuperação de acompanhamento. Nova recuperação às 19:36:44|Há atividade da #149 antes do último reinício. O log não identifica o SHA da CLI naquele instante|
|26/12 02:20:38.061151744 e 02:20:40|mtime do binário resolvido no PATH e início em daemon.log. `orq version` e `orq plugin doctor --output json` confirmaram PATH, plugin e daemon em 40a7713f9bd35e1bafb965691bb158b97d0d88d6, API 19|Limite conservador de disponibilidade conjunta na máquina observada|

Em [aviso_api.go](../../internal/cli/aviso_api.go) a chave inclui componente, servidor, API cliente e API servidor. O instante é o último aviso gravado com supressão por seis horas. Não data a primeira resposta nem a atualização do cliente. O mtime também não data a primeira execução. Adotamos **2026-12-26T02:20:40Z** como corte operacional conservador, sujeito a revisão se aparecer prova anterior de ambos os clientes. Não há prova de uso de todos os recursos por cada coordenador.

A janela entre prontidão observada e corte permanece auditável. Na #466, orq/90 c1 e orq/159 c4 começaram às 12:24:51Z de 25/12, antes mesmo da sincronização. Na #457, #150 começou às 12:27:30Z e #164 às 18:09:04Z. Esta última fica na janela incerta, sem classificação recuperada. Reexaminar a janela se o corte mudar.

## Como repetir

Use Python 3.11+ e a cópia confiável de `scripts/medir-piloto.py` da skill orquestrador no repositório Assistente, revisão observada 1b2374abca5ffcfbca8f3c201e4f9e77efb81eb0. Defina MEDIDOR_155 com o caminho desse script. A partir da raiz de orq execute

```sh
sha256sum docs/eficiencia/altas-173.json "$MEDIDOR_155"
python3 -B scripts/comparar_altas_173.py docs/eficiencia/altas-173.json "$MEDIDOR_155"
python3 -B -m unittest discover -s scripts -p test_comparar_altas_173.py
```

SHA-256 do [extrato](altas-173.json) `fa92dce02cfbb7cc814c320025a7950e7242f07e6c71780253677ed90d661fb5`. Medidor `5c98e96a37aba98a9fa76b8855609d8dce9e6d409cb71a4c977a40b5816075ec`. A consulta usa arquivos temporários com `--metricas`, `--recorrencia`, `--complemento` e `--saida-json`. Não consulta serviços. Sem MEDIDOR_155 os dois testes de integração são pulados.

### Proveniência e renovação do extrato

1. Fechamento da leitura em 26/12 às 10:18:12Z. As chamadas não constituem transação única. Em `orq onda list --output json` exigir dono não nulo da 468, comparar IDs em memória e descartar os demais antes de consultar detalhes. Foram 472 ondas próprias. Incluir #454 e #457, todas as abertas e as encerradas desde a sincronização. Restaram dez ondas e 40 pares US/ciclo. As demais já haviam encerrado. Revalidar inventário e vínculos na retomada.
2. Conferir o mesmo dono em `orq onda ver N`. Para cada N autorizado ler `orq metricas --onda N`, `orq us recorrencia --onda N` e `orq diario --onda N --limite 0` com `--output json`. Conferir onda dos fatos, cobertura e transferências. O filtro de métricas v19 segue o dono atual da US. Recusar origem alheia, ambígua ou sem comprovação. A chave D apenas atesta o recorte já conferido. Não guardar identidades, textos livres ou credenciais.
3. Cada entrada de `ondas` traz dono, datas e ciclos. Agrupar por projeto/ref e ciclo explícito, incluindo reaberturas do diário ausentes da lista atual. Guardar primeiro `us.status` em plan, exec ou rev e último done, estado final e pares de planejamento do contrato. Usar o início mais antigo, inclusive análise antecipada. Ordenar em UTC por início, onda, projeto, ref numérica e ciclo. Sem início vai ao fim. Conferir histórico antes de atribuir ciclo 1. Conciliar transferências antes de alimentar a consulta, que rejeita chaves repetidas.
4. Exemplo mínimo de linha sem trabalho iniciado é `{"us":"orq/175","ciclo":1,"inicio":null,"fim":null,"estado":"wait"}`. Para ciclos medidos, copiar de métricas os campos homônimos de revisão e de `metrica`. Em `execucoes` cada tripla indica rodada, modelo e esforço de exec. Na #468 o contrato confirma medium também na primeira rodada. O revisor vem de cada revisão. Sem esforço explícito, manter desconhecido mesmo quando o nome contém high ou medium. Combinações com + indicam trocas ou lacunas, contadas uma vez por ciclo.
5. Numerar PRs canônicas dentro do ciclo e distinguir exigidas e aprovadas vigentes. Em `achados` guardar rodada, PR, classe, variante e regressão. Classe e variante são índices locais que preservam igualdade. O adaptador cria URLs sintéticas para o medidor. A #155 consolida correções por rodada, separa retries puros de CI, conta recorrências por classe e PR em rodadas distintas e une intervalos simultâneos da mesma fase. Cobertura parcial indica mínimos observados. Não somar fases para obter decorrido. O intervalo início–done é complemento, descartado do decorrido se o ciclo estiver incompleto.
6. Na #454 a missão da onda registra quatro Altas e duas Médias. O perfil de #118 c2 herda a classificação da missão, sem novo pré-voo recuperado. Com apenas os primeiros ciclos das quatro Altas a mediana é 3. Na #457 a referência foi reconstruída pelos cinco casos que somam os 113 bloqueantes e 73 sérios da [#172](https://agile.basis.com.br/project/orq/us/172), #146, #147, #158, #148 e #149. A soma dos cinco com bloqueantes identifica o conjunto, sem recuperar o fluxo individual. As sete US juntas dariam mediana 7. Na #468, #470 e #472 usamos cabeçalhos de contratos disponíveis. Na #471 houve planejamento sem revisão de código e a #81 reaparece em novo ciclo na #472. Classificação ausente permanece desconhecida.
7. Selecionar no máximo cinco US distintas, alta/antecipado, início estritamente posterior ao corte, done efetivo sem baixa administrativa, aprovação final de código e de todas as PRs, ciclo completo e zero despachos, revisões ou bloqueios em aberto. Marcar baixa administrativa com `baixa_administrativa=true`. Não promover uma lacuna a zero. A lista é provisória enquanto houver candidato anterior sem resolução.

A consulta não muda schema 32, pisos 17/32 ou API 19. A [#100](https://github.com/BasisTI/orq/pull/100) propõe migration 0033 e classificação por dono. Ao renovar, associar `classificacoes[].classificacao` ao ciclo correto antes de fornecer `classificacao`, conferindo a data anterior à implementação e preservando a inicial na escalada. A [#107](https://github.com/BasisTI/orq/pull/107) acrescenta `tempos_por_onda` sem migration. Usar segundos de pares comprovados, sem mtime nem atribuição automática de espera a pessoa. Ambas propõem API 20 independentemente. Antes de integrar revalidar ordem, números, pisos e janela negociada com #94, #99, #100 e #107. Campos opcionais dependem do conteúdo exportado.

## Retomada e leitura das tabelas

Refazer desde o corte a cada conclusão de Alta, recuperação de classificação ou telemetria, ou mudança na evidência de ativação. Conferir novamente os casos anteriores antes de fixar a ordem. Com cinco casos e janelas pós-aprovação equivalentes, apurar defeitos relevantes por US e confrontar a mediana com a hipótese. Até lá manter o estudo aberto.

R/D indica rodadas de código e devoluções. Os tempos em segundos seguem a ordem decorrido, planejamento, execução, revisão, CI, espera humana e cota. Parênteses indicam n válido. Datas da tabela em mês-dia de 2026 UTC. O símbolo ? indica desconhecido. Os grupos por modelo incluem também casos observados fora da amostra.

Corte UTC 2026-12-26T02:20:40+00:00 · 0/5 · estudo em aberto

|Recorte|US/ciclos medidos|R por início|Mediana R|Devoluções|Classes/regressões observadas|Medianas em segundos (n)|
|---|---|---|---|---|---|---|
|454 Altas (ciclos)|4/5|2, 1, 5, 4, 1|2|8|2/0|3408 (4) / ? / 3402 (5) / 261 (5) / ? / ? / ?|
|457 referência|5/5|7, 8, 8, 9, 6|8|33|41/1|21757 (2) / ? / 15250.5 (4) / 2577 (4) / ? / 16806.5 (4) / ?|
|468 Altas com done|6/6|3, 2, 2, 2, 2, 4|2|9|2/0|? / 657 (6) / ? / ? / ? / ? / ?|
|Amostra provisória|0/0|?|?|?|?|?|

|Onda|US/ciclo|Início UTC|Perfil|Situação|R/D|Classes/regressões|Cobertura|Segundos D/P/E/R/CI/H/C|Executor|Revisor|
|---|---|---|---|---|---|---|---|---|---|---|
|412|liven-painel/469 c1|12-09 22:35:02|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|412|liven-painel/109 c1|12-09 22:35:53|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|412|liven-painel/110 c1|12-10 10:49:50|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|454|orq/20 c1|12-17 20:42:29|alta/antecipado|até o corte|2/1|0/0|completa|4719/?/3402/261/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/115 c1|12-17 20:42:29|alta/antecipado|até o corte|1/0|0/0|completa|2097/?/1549/172/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/118 c1|12-17 20:42:29|alta/antecipado|até o corte|5/4|1/0|completa|54473/?/5912/868/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/151 c1|12-17 20:42:29|alta/antecipado|até o corte|4/3|1/0|completa|?/?/5711/914/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/27 c1|12-17 20:44:37|media/roteiro|até o corte|3/2|1/0|completa|7109/?/3447/488/?/?/?|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/116 c1|12-17 20:45:13|media/roteiro|até o corte|5/4|3/0|completa|53771/?/3101/821/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/118 c2|12-18 13:00:02|alta/antecipado|até o corte|1/0|0/0|completa|1864/?/535/171/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/146 c1|12-18 19:01:16|?|até o corte|7/6|9/0|completa|15251/?/3181/717/?/335/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/147 c1|12-18 23:53:16|?|até o corte|8/7|7/0|completa|?/?/15640/2357/?/57057/?|claude-opus-5-5-medium/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/158 c1|12-21 14:40:26|?|até o corte|8/7|9/0|completa|28263/?/14861/2797/?/6355/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/148 c1|12-22 22:57:22|?|até o corte|9/8|10/1|completa|?/?/19222/3302/?/27258/?|claude-opus-5-5-medium/? + gemini-4-neon-high/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/149 c1|12-24 16:39:20|?|até o corte|6/5|6/0|completa|?/?/?/?/?/?/?|claude-opus-5-5-medium/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|466|orq/90 c1|12-25 12:24:51|?|até o corte|5/4|3/1|parcial|16851/?/13573/1161/?/?/?|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|466|orq/159 c4|12-25 12:24:51|?|até o corte|7/6|9/1|parcial|30546/?/20501/2992/?/5547/?|claude-opus-5-5-medium/? + gemini-4-neon-medium/? + opencode-go/deepseek-v4.1-flash/high|gpt-6.3-astra/medium|
|457|orq/150 c1|12-25 12:27:30|?|até o corte|1/0|0/0|completa|?/?/?/?/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/164 c1|12-25 18:09:04|?|até o corte|2/1|0/0|completa|2663/?/1732/372/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|467|orq/157 c1|12-26 02:36:55|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|467|orq/166 c1|12-26 02:37:12|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|467|orq/165 c1|12-26 02:37:13|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|468|orq/167 c1|12-26 02:59:27|alta/antecipado|telemetria incompleta|3/2|1/0|completa|?/765/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/170 c1|12-26 03:04:38|alta/antecipado|telemetria incompleta|2/1|0/0|completa|?/701/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|469|plataforma-iac/107 c1|12-26 03:06:52|?|classificação pendente|1/0|?/?|ausente|527/?/303/160/?/?/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|468|orq/168 c1|12-26 03:08:01|alta/antecipado|telemetria incompleta|2/1|0/0|completa|?/617/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/169 c1|12-26 03:12:12|alta/antecipado|telemetria incompleta|2/1|0/0|completa|?/679/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|470|orq/174 c1|12-26 03:41:39|media/roteiro|fora do perfil|?|?/?|ausente|?/314/?/?/?/?/?|?|?|
|470|orq/176 c1|12-26 03:42:02|media/roteiro|fora do perfil|?|?/?|ausente|?/300/?/?/?/?/?|?|?|
|470|orq/177 c1|12-26 03:42:04|media/roteiro|fora do perfil|?|?/?|ausente|?/298/?/?/?/?/?|?|?|
|471|plataforma-iac/67 c1|12-26 03:48:48|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|471|plataforma-iac/81 c1|12-26 03:48:48|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|468|orq/172 c1|12-26 04:09:59|alta/antecipado|telemetria incompleta|2/1|0/0|completa|?/635/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|472|plataforma-iac/81 c2|12-26 04:38:40|alta/antecipado|sem conclusão|4/4|2/0|parcial|?/800/?/1157/?/5966/?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|468|orq/171 c1|12-26 05:15:02|alta/antecipado|telemetria incompleta|4/3|1/0|completa|?/528/?/?/?/?/?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/173 c1|12-26 10:10:01|media/roteiro|fora do perfil|?|?/?|ausente|?/229/?/?/?/?/?|?|?|
|412|liven-painel/267 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|412|liven-painel/268 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|470|orq/175 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|
|470|orq/178 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|

|Onda|Perfil|Executor|Revisor|Ciclos|Mediana R|Devoluções|
|---|---|---|---|---|---|---|
|454|alta/antecipado|gemini-4-neon-medium/?|gpt-6.3-astra/medium|5|2|8|
|454|media/roteiro|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|3|2|
|454|media/roteiro|gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|5|4|
|457|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|2|1.5|1|
|457|referência|claude-opus-5-5-medium/? + gemini-4-neon-high/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|9|8|
|457|referência|claude-opus-5-5-medium/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|2|7|12|
|457|referência|gemini-4-neon-medium/?|gpt-6.3-astra/medium|2|7.5|13|
|466|?|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|5|4|
|466|?|claude-opus-5-5-medium/? + gemini-4-neon-medium/? + opencode-go/deepseek-v4.1-flash/high|gpt-6.3-astra/medium|1|7|6|
|468|alta/antecipado|gpt-6.3-astra/medium|gemini-4-neon-high/?|6|2|9|
|469|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|1|0|
|472|alta/antecipado|gemini-4-neon-medium/?|gpt-6.3-astra/medium|1|4|4|
