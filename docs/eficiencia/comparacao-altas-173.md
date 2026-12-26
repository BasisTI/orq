# Cinco Altas após a #149 — parcial de 26/12/2026

Cinco US concluídas compõem a lista provisória. Por início, são orq/167, orq/170, orq/168, orq/169 e orq/172, da onda 468. Tiveram 3, 2, 2, 2 e 2 rodadas de código, mediana 2, seis devoluções e uma classe recorrente. A sexta Alta concluída, orq/171, teve quatro rodadas. As referências históricas tiveram medianas de 3 na #454 e 8 na #457 por US distinta.

Sete casos iniciados antes da quinta selecionada ainda têm classificação desconhecida. A lista abaixo identifica cada um. Na #467 o trabalho seguia em execução. Na #469 falta também comprovação de aprovação de PR e na #471 só há planejamento sem revisão de código. A plataforma-iac/81 c2 da #472 continuava aberta, com início posterior ao da quinta selecionada. A ordem ainda pode mudar.

As seis Altas da #468 têm conclusão, aprovação e zero despachos, revisões ou bloqueios em aberto. A telemetria registra um evento para a #167 e zero nas outras cinco. Por isso o intervalo observado entre início e done aparece como decorrido parcial. Nenhum dos seis entra na mediana de decorrido com telemetria completa. A análise antecipada teve mediana de 679 segundos nas cinco selecionadas.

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
|25/12 14:12:56|Início em daemon.log.1. O mesmo processo executou o acompanhamento introduzido na #149, com falhas e recuperações às 18:46:21/37 e 19:36:31/44|Início do daemon com a funcionalidade, corroborado pelo ciclo de acompanhamento|
|25/12 14:13:06|Central, `orq maquina listar` e `orq onda ver N`, campo `maquina.compatibilidade_api.cli` com versão 19, situação atual e `observado_em`|Primeiro registro da sequência compatível atual da CLI nessa máquina|
|26/12 02:20:40|Reinício posterior em daemon.log, binários em 40a7713f9bd35e1bafb965691bb158b97d0d88d6|Confirma continuidade da versão 19, sem deslocar o corte|

Em [aviso_api.go](../../internal/cli/aviso_api.go) o aviso da combinação componente, servidor e versões é limitado a um por seis horas. Ele comprova resposta do servidor com cliente antigo. Em [maquina_api.go](../../internal/central/maquina_api.go#L111-L118) repetir o diagnóstico compatível com as mesmas versões preserva o horário gravado. Uma mudança da tupla pode iniciar nova sequência. As dez ondas pertencem ao mesmo dono e à mesma máquina, cedagente, conferidos antes da análise. O diagnóstico de outra máquina não fornece um corte para estas ondas.

O último dos três marcos de disponibilidade conjunta é 2026-12-25T14:13:06Z. Não se presume que cada coordenador tenha usado todos os recursos. Na #466, orq/90 c1 e orq/159 c4 começaram às 12:24:51Z de 25/12, antes da sincronização. Na #457, #150 começou às 12:27:30Z. Já #164 começou às 18:09:04Z, após o corte, e permanece com classificação pendente.

## Como repetir

Use Python 3.11+ e a cópia confiável de `scripts/medir-piloto.py` da skill orquestrador no repositório Assistente, revisão observada 1b2374abca5ffcfbca8f3c201e4f9e77efb81eb0. Exporte MEDIDOR_155 com o caminho desse script. A partir da raiz de orq execute

```sh
sha256sum docs/eficiencia/altas-173.json "$MEDIDOR_155"
python3 -B scripts/comparar_altas_173.py docs/eficiencia/altas-173.json "$MEDIDOR_155"
python3 -B -m unittest discover -s scripts -p test_comparar_altas_173.py
```

SHA-256 do [extrato](altas-173.json) `22276e56d728c1c371a18b15a07cec73f473f5969aeece838eda98124652aa3b`. Medidor `5c98e96a37aba98a9fa76b8855609d8dce9e6d409cb71a4c977a40b5816075ec`. A consulta usa arquivos temporários com `--metricas`, `--recorrencia`, `--complemento` e `--saida-json`. Não consulta serviços. Sem MEDIDOR_155 os testes de integração são pulados.

### Proveniência e renovação do extrato

1. Fechamento da leitura em 26/12 às 10:18:12Z. As chamadas não constituem transação única. Em `orq onda list --output json` exigir dono não nulo da 468, comparar IDs em memória e descartar os demais antes de consultar detalhes. Foram 472 ondas próprias. Incluir #454 e #457, todas as abertas e as encerradas desde a sincronização. Restaram dez ondas e 40 pares US/ciclo. As demais já haviam encerrado. Revalidar inventário e vínculos na retomada.
2. Conferir o mesmo dono e a mesma máquina em `orq onda ver N`. Para cada N autorizado ler `orq metricas --onda N`, `orq us recorrencia --onda N` e `orq diario --onda N --limite 0` com `--output json`. Conferir onda dos fatos, cobertura e transferências. O filtro de métricas v19 segue o dono atual da US. Recusar origem alheia, ambígua ou sem comprovação. A chave D apenas atesta o recorte já conferido. Não guardar identidades, textos livres ou credenciais.
3. Cada entrada de `ondas` traz dono, máquina, datas e ciclos. Agrupar por projeto/ref e ciclo explícito, incluindo reaberturas do diário ausentes da lista atual. Guardar primeiro `us.status` em plan, exec ou rev e último done, estado final e pares de planejamento do contrato. Usar o início mais antigo, inclusive análise antecipada. Ordenar em UTC por início, onda, projeto, ref numérica e ciclo. Sem início vai ao fim. Conferir histórico antes de atribuir ciclo 1. Conciliar transferências antes de alimentar a consulta, que rejeita chaves repetidas.
4. Exemplo mínimo de linha sem trabalho iniciado é `{"us":"orq/175","ciclo":1,"inicio":null,"fim":null,"estado":"wait"}`. Para ciclos medidos, copiar de métricas os campos homônimos de revisão e de `metrica`. Em `execucoes` cada tripla indica rodada, modelo e esforço de exec. Na #468 o contrato confirma medium também na primeira rodada. Normalizar os horários de revisão em UTC e usar a última versão por atualização, registro e ID. Desconsiderar tentativas puras de CI nos papéis. O revisor vem da revisão vigente. Sem esforço explícito, manter desconhecido mesmo quando o nome contém high ou medium. Combinações com + indicam trocas ou lacunas, contadas uma vez por ciclo.
5. Numerar PRs canônicas dentro do ciclo e distinguir exigidas e aprovadas vigentes. A PR #80 pertence aos ciclos 1 e 2 de orq/118, conforme aprovações vigentes da #454. Em `achados` guardar rodada, PR, classe, variante e regressão. Classe e variante são índices locais que preservam igualdade. O adaptador cria URLs sintéticas para o medidor. A #155 consolida correções por rodada, separa retries puros de CI, conta recorrências por classe e PR em rodadas distintas e une intervalos simultâneos da mesma fase. Cobertura parcial indica mínimos observados. Não somar fases para obter decorrido. O intervalo início–done é complemento, descartado do decorrido se o ciclo estiver incompleto.
6. Na #454 a missão da onda registra quatro Altas e duas Médias. O perfil de #118 c2 herda a classificação da missão, sem novo pré-voo recuperado. Pela #155 a #118 soma 5 + 1 rodadas como uma US. As quatro Altas somam individualmente 2, 1, 6 e 4 rodadas, com mediana 3. Na #457 a referência foi reconstruída pelos cinco casos que somam os 113 bloqueantes e 73 sérios da [#172](https://agile.basis.com.br/project/orq/us/172), #146, #147, #158, #148 e #149. A soma dos cinco com bloqueantes identifica o conjunto, sem recuperar o fluxo individual. As sete US juntas dariam mediana 7. Na #468, #470 e #472 usamos cabeçalhos de contratos disponíveis. Na #471 houve planejamento sem revisão de código e a #81 reaparece em novo ciclo na #472. Classificação ausente permanece desconhecida.
7. Selecionar no máximo cinco US distintas, alta/antecipado, início estritamente posterior ao corte, done efetivo sem baixa administrativa, aprovação final de código e de todas as PRs, ao menos uma rodada de código e zero despachos, revisões ou bloqueios em aberto. Marcar baixa administrativa com `baixa_administrativa=true`. Não promover uma lacuna a zero. A lista é provisória enquanto houver candidato anterior sem resolução.

A primeira execução do medidor descreve todos os ciclos e as referências históricas, inclusive suas lacunas. A segunda avalia apenas as selecionadas e, como base da hipótese da #155, Altas anteriores nos fluxos direto ou roteiro com dados disponíveis. A #454 antecipada e a #457 sem fluxo recuperado servem à comparação descritiva. Não há base direta ou roteiro comprovada neste extrato. Na retomada fornecer `defeitos_pos_aprovacao`, `pos_aprovacao_verificada`, `regressoes_extra`, `recorrencia_verificada` e `papeis` quando documentados. Só aceitar parecer conclusivo após resolver a seleção e verificar a cobertura pós-aprovação dos dois lados.

### Compatibilidade com a Central

O extrato histórico permanece na API 19, schema 32. A consulta também aceita as extensões da base integrada `67d56b2`, API 25 com janela 18–25, schema 36 e pisos de leitura e escrita 17 e 36. Não é necessário migrar o extrato. A presença dos campos depende da versão negociada.

- A [#100](https://github.com/BasisTI/orq/pull/100) introduziu classificação na API 23 e migration 0035. Para renovar o extrato, associar `classificacoes[].classificacao` por dono, projeto, ref e ciclo. Preservar a inicial na escalada. Informar `inicio_implementacao` para conferir a anterioridade de `registrado_em`. Na ausência daquele campo, o limite é o início registrado.
- A [#107](https://github.com/BasisTI/orq/pull/107) introduziu `ciclos[].tempos_por_onda` na API 24, sem migration. Usar somente ondas do mesmo dono e máquina registradas no manifesto. A #155 une intervalos datados por onda, papel, rodada e referência, inclusive com planejamento do contrato. Sem extremos suficientes, a consulta mostra os segundos por onda em separado para evitar somar agregados que podem se sobrepor. Não usa mtime nem atribui espera genérica a pessoa.
- Conforme [acumuladorFase.par](../../internal/central/intervalos_marcos.go#L52-L76), uma origem posterior à observação ou um fim anterior ao início invalida apenas aquele par. A consulta mostra as lacunas informadas pela Central por fase e onda e preserva pares válidos. Uma observação posterior ao fechamento invalida o recorte, inclusive quando o marco não tem par.

## Retomada e leitura das tabelas

Refazer desde o corte a cada conclusão de Alta, recuperação de classificação ou telemetria, ou mudança na evidência de ativação. Conferir novamente os casos anteriores antes de fixar a ordem. Com cinco casos e janelas pós-aprovação equivalentes, apurar defeitos relevantes por US e confrontar a mediana com a hipótese. Até lá manter o estudo aberto.

C/P/A particiona os ciclos medidos por cobertura de recorrências completa, parcial e ausente. Totais com lacunas são mínimos observados. R/D indica rodadas de código e devoluções. Os tempos em segundos seguem a ordem decorrido, planejamento, execução, revisão, CI, espera humana e cota. Parênteses indicam n válido. Datas da tabela em mês-dia de 2026 UTC. O símbolo ? indica desconhecido. Os grupos por modelo incluem também casos observados fora da amostra.

Corte UTC 2026-12-25T14:13:06+00:00 · 5/5 · lista provisória

Casos anteriores que podem alterar a seleção — orq/164 c1, orq/157 c1, orq/166 c1, orq/165 c1, plataforma-iac/107 c1, plataforma-iac/67 c1, plataforma-iac/81 c1.

Hipótese #155 — inconclusiva (estudo em aberto). Pós-aprovação verificada em 0/5 US da amostra e 0/0 da base alta direta ou roteiro. Mediana observada de 2 rodadas frente à meta de até 4.

|Recorte|US/ciclos medidos|R por US|Mediana R por US|Devoluções|Classes/regressões observadas|Cobertura C/P/A|Medianas em segundos (n)|
|---|---|---|---|---|---|---|---|
|454 Altas|4/5|2, 1, 6, 4|3|8|2/0|5/0/0|3408 (4) / ? / 3402 (5) / 261 (5) / ? / ? / ?|
|457 referência|5/5|7, 8, 8, 9, 6|8|33|41/1|5/0/0|21757 (2) / ? / 15250.5 (4) / 2577 (4) / ? / 16806.5 (4) / ?|
|Altas pós-corte aprovadas|6/6|3, 2, 2, 2, 2, 4|2|9|2/0|6/0/0|? / 657 (6) / ? / ? / ? / ? / ?|
|Amostra|5/5|3, 2, 2, 2, 2|2|6|1/0|5/0/0|? / 679 (5) / ? / ? / ? / ? / ?|

|Onda|US/ciclo|Início UTC|Perfil|Situação|R/D|Classes/regressões|Cobertura|Segundos D/P/E/R/CI/H/C|Decorrido parcial (s)|Defeitos pós-aprovação|Executor|Revisor|
|---|---|---|---|---|---|---|---|---|---|---|---|---|
|412|liven-painel/469 c1|12-09 22:35:02|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|49271|?|?|?|
|412|liven-painel/109 c1|12-09 22:35:53|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|58633|?|?|?|
|412|liven-painel/110 c1|12-10 10:49:50|?|até o corte|?|?/?|ausente|?/?/?/?/?/?/?|11356|?|?|?|
|454|orq/20 c1|12-17 20:42:29|alta/antecipado|até o corte|2/1|0/0|completa|4719/?/3402/261/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/115 c1|12-17 20:42:29|alta/antecipado|até o corte|1/0|0/0|completa|2097/?/1549/172/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/118 c1|12-17 20:42:29|alta/antecipado|até o corte|5/4|1/0|completa|54473/?/5912/868/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/151 c1|12-17 20:42:29|alta/antecipado|até o corte|4/3|1/0|completa|?/?/5711/914/?/?/?|52920|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/27 c1|12-17 20:44:37|media/roteiro|até o corte|3/2|1/0|completa|7109/?/3447/488/?/?/?|?|?|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/116 c1|12-17 20:45:13|media/roteiro|até o corte|5/4|3/0|completa|53771/?/3101/821/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|454|orq/118 c2|12-18 13:00:02|alta/antecipado|até o corte|1/0|0/0|completa|1864/?/535/171/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/146 c1|12-18 19:01:16|?|até o corte|7/6|9/0|completa|15251/?/3181/717/?/335/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/147 c1|12-18 23:53:16|?|até o corte|8/7|7/0|completa|?/?/15640/2357/?/57057/?|341706|?|claude-opus-5-5-medium/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/158 c1|12-21 14:40:26|?|até o corte|8/7|9/0|completa|28263/?/14861/2797/?/6355/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/148 c1|12-22 22:57:22|?|até o corte|9/8|10/1|completa|?/?/19222/3302/?/27258/?|106756|?|claude-opus-5-5-medium/? + gemini-4-neon-high/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/149 c1|12-24 16:39:20|?|até o corte|6/5|6/0|completa|?/?/?/?/?/?/?|70641|?|claude-opus-5-5-medium/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|466|orq/90 c1|12-25 12:24:51|?|até o corte|5/4|3/1|parcial|16851/?/13573/1161/?/?/?|?|?|?/? + gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|466|orq/159 c4|12-25 12:24:51|?|até o corte|7/6|9/1|parcial|30546/?/20501/2992/?/5547/?|?|?|claude-opus-5-5-medium/? + gemini-4-neon-medium/? + opencode-go/deepseek-v4.1-flash/high|gpt-6.3-astra/medium|
|457|orq/150 c1|12-25 12:27:30|?|até o corte|1/0|0/0|completa|?/?/?/?/?/?/?|3456|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|457|orq/164 c1|12-25 18:09:04|?|classificação pendente|2/1|0/0|completa|2663/?/1732/372/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|467|orq/157 c1|12-26 02:36:55|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|467|orq/166 c1|12-26 02:37:12|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|467|orq/165 c1|12-26 02:37:13|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|468|orq/167 c1|12-26 02:59:27|alta/antecipado|selecionada|3/2|1/0|completa|?/765/?/?/?/?/?|8532|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/170 c1|12-26 03:04:38|alta/antecipado|selecionada|2/1|0/0|completa|?/701/?/?/?/?/?|7582|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|469|plataforma-iac/107 c1|12-26 03:06:52|?|classificação pendente|1/0|?/?|ausente|527/?/303/160/?/?/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|468|orq/168 c1|12-26 03:08:01|alta/antecipado|selecionada|2/1|0/0|completa|?/617/?/?/?/?/?|10538|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/169 c1|12-26 03:12:12|alta/antecipado|selecionada|2/1|0/0|completa|?/679/?/?/?/?/?|11103|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|470|orq/174 c1|12-26 03:41:39|media/roteiro|fora do perfil|?|?/?|ausente|?/314/?/?/?/?/?|?|?|?|?|
|470|orq/176 c1|12-26 03:42:02|media/roteiro|fora do perfil|?|?/?|ausente|?/300/?/?/?/?/?|?|?|?|?|
|470|orq/177 c1|12-26 03:42:04|media/roteiro|fora do perfil|?|?/?|ausente|?/298/?/?/?/?/?|?|?|?|?|
|471|plataforma-iac/67 c1|12-26 03:48:48|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|2215|?|?|?|
|471|plataforma-iac/81 c1|12-26 03:48:48|?|classificação pendente|?|?/?|ausente|?/?/?/?/?/?/?|2252|?|?|?|
|468|orq/172 c1|12-26 04:09:59|alta/antecipado|selecionada|2/1|0/0|completa|?/635/?/?/?/?/?|6614|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|472|plataforma-iac/81 c2|12-26 04:38:40|alta/antecipado|sem conclusão|4/4|2/0|parcial|?/800/?/1157/?/5966/?|?|?|gemini-4-neon-medium/?|gpt-6.3-astra/medium|
|468|orq/171 c1|12-26 05:15:02|alta/antecipado|excedente|4/3|1/0|completa|?/528/?/?/?/?/?|17670|?|gpt-6.3-astra/medium|gemini-4-neon-high/?|
|468|orq/173 c1|12-26 10:10:01|media/roteiro|fora do perfil|?|?/?|ausente|?/229/?/?/?/?/?|?|?|?|?|
|412|liven-painel/267 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|412|liven-painel/268 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|470|orq/175 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|
|470|orq/178 c1|?|?|sem início|?|?/?|ausente|?/?/?/?/?/?/?|?|?|?|?|

|Onda|Perfil|Executor|Revisor|Ciclos|Mediana R por US|Devoluções|
|---|---|---|---|---|---|---|
|454|alta/antecipado|gemini-4-neon-medium/?|gpt-6.3-astra/medium|5|3|8|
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
