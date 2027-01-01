# Contrato do `orq snapshot` (versão 1)

`orq snapshot` imprime, sempre em JSON, o estado consolidado da Central: coordenadores → ondas → US (com MRs e pendências), mais a lista das pendências abertas e o estado vivo que os enriquecedores trazem do Herdr, das forjas e do Taiga. É o que o TUI e o daemon consomem; o resto da CLI pode mudar de forma, este documento não sem subir a versão.

- Por padrão, só as ondas abertas. `--incluir-encerradas` traz todas.
- `orq snapshot --json`, a forma do desenho, também vale: a flag é aceita e não muda nada. `--output text` é ignorado.
- A leitura é uma transação só: o snapshot é um instante coerente do banco.

## Estabilidade

- `versao` sobe quando um campo é removido, muda de tipo ou de sentido. Campo novo não sobe a versão: o consumidor ignora o que não conhece.
- Toda chave listada aqui sempre aparece. Valor ausente é `null`; lista vazia é `[]`, nunca `null`.
- Datas em RFC 3339, UTC, com segundos (`2026-10-11T14:03:40Z`).
- Ordem: coordenadores por nome; ondas por id; US pela posição na onda; MRs pela ordem em que foram ligadas; pendências pela abertura.

### Histórico

- Versão 1, US #3: o esqueleto.
- Ainda versão 1, US #57: a `Onda` ganhou `dono` (`Usuario` ou nulo). Aditivo. O snapshot passou a trazer o que quem pede vê: o Desenvolvedor, só as próprias ondas, pendências e os coordenadores delas ou registrados por ele; o Gerente, tudo. A forma e o sentido dos campos não mudaram, e `versao` não sobe. A migration 0016 acrescenta o dono à onda e `registrado_por` ao coordenador; declara leitor 16 e escritor 16: um servidor anterior leria sem o recorte por dono.
- Ainda versão 1, US #68: `MR.precondicao` (texto ou nulo) entrou, aditivo; migration 0006. Draft com `precondicao` é "Draft com pré-condição", distinto de `pronta` e de `draft` comum.
- Ainda versão 1, US #4: os campos `herdr` (coordenador e US), `taiga` (US), `atualizado_em` e `erro` (MR) e `fontes` (raiz) entraram, e `MR.estado` passou a ser preenchido. Tudo aditivo: `estado` já estava declarado como `draft|aberta|pronta|mesclada|fechada`, e quem lia a versão 1 continua lendo.
- Ainda versão 1, US #10: o campo `projetos` (raiz) entrou, com o índice de tom de cada projeto. Aditivo.
- Ainda versão 1, US #15: a `Pendencia` ganhou `chave`, `estado`, `tem_detalhe`, `opcoes`, `slug`, `arquivo`, `autor`, `resposta_opcao`, `respondida_em`, `respondida_por`, `avisada_em`, `resposta_versao`, `arquivo_alterado` e `sem_coordenador`. Aditivo: o sentido dos campos antigos não mudou, e `aberta` continua `true` na pendência respondida (ela só fecha em `orq pend resolver`). O `detalhe` (até 64 KiB por pendência) não vai no snapshot: `orq pend ver` o traz.
- Ainda versão 1, US #56: a `Pendencia` ganhou `respondida_por_nome` e a `Mensagem`, `enviada_por_nome`. `respondida_por` e `enviada_por` seguem sendo quem agiu; o valor passou a ser o identificador do usuário autenticado (o `sub` do Keycloak), e `local` deixou de ser gravado.

- Ainda versão 1, US #58: entraram `maquinas` (raiz) e `Onda.maquina` (objeto ou nulo). Aditivo, `versao` não sobe. O que vem de uma onda com `maquina.online` falso (`herdr`, `taiga`, MRs e conferência da spec dela) é **velho**: quem desenha o marca vencido, qualquer que seja o `atualizado_em`. O Herdr é de cada máquina: o `herdr` da US é o da máquina da onda, e `pane_id`, `workspace_id` e `herdr` do coordenador são os do registro dele na máquina que pede (sem máquina, o mais recente). Um `pane_id` de onda com `maquina.esta` falso não é um pane desta máquina. O snapshot que o daemon e a limpeza leem traz só as ondas da máquina que pede. A migration 0017 declara leitor 17 e escritor 17.
- Ainda versão 1, US #81: a `US` ganhou `modelo` e `esforco` (nulos até `orq us status --modelo/--esforco`). Aditivo; a migration 0007 só acrescenta colunas nulas e declara leitor 4 e escritor 5.
- Ainda versão 1, US #128: `Coordenador` e `Onda` ganharam `modelo` e `esforco` (modelo do coordenador), e a `US` ganhou `modelo_executor`, `esforco_executor`, `modelo_revisor` e `esforco_revisor` para registrar separadamente o modelo do executor (`implementacao`) e do revisor (`revisao`) sem sobrescrever o anterior. Aditivo, `versao` não sobe; a migration 0019 acrescenta colunas nulas, preenche os novos campos de US a partir de `modelo`/`esforco` existentes e declara leitor 17 e escritor 19.
- Ainda versão 1, US #130: `Maquina` ganhou `motivo_offline` (`"api_desatualizada"|"timeout"|null`), `api_cliente` (`int|null`) e `api_servidor` (`int|null`) para distinguir máquina offline por incompatibilidade de versão da API (precisa `orq upgrade`) de timeout de heartbeat. Aditivo, `versao` não sobe; a migration 0020 acrescenta colunas nulas na tabela `maquina` e declara leitor 17 e escritor 19.
- Ainda versão 1, US #87 (Roadmap 2B): a `US` ganhou `ciclo` (`int`, começa em 1 e sobe ao reabrir de `done` com `--forcar` ou ao reiniciar em `wait` em nova onda com outro limite), `revisoes` (`[RevisaoRodada]`, `[]` quando vazio) e `telemetria` (`[EventoTelemetria]`, `[]` quando vazio). Aditivo, `versao` do snapshot não sobe. A migration 0021 acrescenta `ciclo` em `us` (`DEFAULT 1`), o trigger `us_ciclo_reabrir` (que garante o avanço de `ciclo` ao sair de `done` mesmo para escritores de schema 19/20) e cria as tabelas aditivas `revisao_rodada` e `telemetria_evento`, declarando leitor 17 e escritor 19 (um binário anterior de schema 17+ segue lendo o banco migrado e um de schema 19+ segue escrevendo nas tabelas antigas). Como `US`, `MudancaStatus` e a interface RPC ganharam novos campos e métodos, `api.Versao` subiu para 7: a compatibilidade cliente/servidor é tratada separadamente da compatibilidade de banco (`cliente_desatualizado` para cliente v6 em servidor v7, `servidor_desatualizado` para cliente v7 em servidor v6). O diário ganhou `us.revisao` e `us.telemetria`.

- Ainda versão 1, US #100: a `US` ganhou `espera_motivo` (texto curto ou nulo, até 200 caracteres; nulo até `orq us espera`). Aditivo, `versao` não sobe; a migration 0010 só acrescenta uma coluna nula e declara leitor 4 e escritor 5. O diário ganhou o evento `us.espera`. Sair de `wait` limpa o motivo.

- Ainda versão 1, US #59: a `US` ganhou `spec` (objeto ou nulo, nulo até `orq spec registrar`) e a `Pendencia` ganhou `sha_validacao` (omitido fora da `validacao`). Aditivo, `versao` não sobe; a migration 0011 cria as tabelas `spec` e `spec_conferencia`, acrescenta `sha_validacao` em `pendencia` e refaz `pendencia` para o `tipo` aceitar `validacao`; declara leitor 4 e escritor 5. O diário ganhou o evento `spec.registrar` (com o registro anterior quando `--substituir`), e `pend.add` traz `sha` na validação.

- Ainda versão 1, US #61: a `spec` da `US` ganhou `versao` (inteiro: 1 no registro inicial, +1 a cada `orq spec registrar --substituir`; `atualizada_em` é de quando foi substituída por último). Aditivo, `versao` do snapshot não sobe; a migration 0013 cria a coluna (nos registros existentes: 1 mais as substituições do diário), a tabela `spec_link` (links públicos; só o hash do código fica no banco) e as colunas `caminho` e `mr_url` de `spec_versao`; declara leitor 4 e escritor 13. O diário ganhou os eventos `spec.link.gerar` e `spec.link.revogar` (id e rótulo, nunca o código), e `spec.registrar` com `--substituir` traz `versao` e `links_ativos`. Os links não vão no snapshot.

- Ainda versão 1, US #64: a `Onda` ganhou `mensagens` (`[Mensagem]`, em ordem decrescente de envio). Aditivo; a migration 0008 cria a tabela `mensagem` e declara leitor 4 e escritor 5.

- Ainda versão 1, US #19: a `MR` ganhou `situacao_em` e `situacao_erro` (aditivo, sem migration; ficam no mesmo valor em cache). Falha da consulta extra do GitHub mantém o último pipeline e a última aprovação; check `STALE` ou desconhecido deixa de ser `sucesso`.
- Ainda versão 1, US #16: a `MR` ganhou `pipeline` e `aprovacao`. Aditivo, sem migration: saem do último valor bom do cache da MR, que ganhou os dois campos opcionais.
- Ainda versão 1, US #194: a `Onda` ganhou `pausada_em`, `pausa_motivo`, `pausada_por`, `ultima_atividade_em` e `inatividade` (`InatividadeOnda` ou nulo em ondas encerradas). Aditivo, `versao` não sobe; a migration 0039 acrescenta colunas nulas em `onda` e cria a tabela `onda_inatividade`, declarando leitor 17 e escritor 37. O diário ganhou `onda.pausar`, `onda.retomar`, `inatividade.alerta`, `inatividade.resolvida`, `inatividade.aviso_coord` e `inatividade.aviso_coord_falhou`.

## Estado vivo (US #4)

O snapshot não consulta nada: ele lê o cache que `orq daemon` (em laço) e `orq atualizar` (uma vez) gravam. Cada fonte guarda o último valor bom e o erro da última consulta, então um valor pode estar velho e com `erro` ao lado; quem desenha decide pelo `atualizado_em`.

| Fonte | O que lê | Cadência no daemon |
|---|---|---|
| `herdr` | `herdr api snapshot`: status do agente, nome e workspace de cada pane, tokens | a cada tick (5 s) e a cada `pane.agent_status_changed` |
| `mr` | `glab api` (GitLab) ou `gh api` (GitHub), só leitura | TTL de 60 s por MR |
| `taiga` | `taiga story get --output json`, só leitura | TTL de 5 min por US |

Estado da MR: `mesclada`, `fechada`, `draft`, `pronta` (aberta, não draft e mesclável: `detailed_merge_status` `mergeable` no GitLab, `mergeable_state` `clean` ou `has_hooks` no GitHub) ou `aberta` (o resto: conflito, pipeline, revisão obrigatória, ainda não calculado). Mudança de estado gera `mr.estado` no diário.

Pipeline e aprovação da MR vêm da mesma consulta. No GitLab, de `head_pipeline.status` e de `detailed_merge_status` da própria resposta (`not_approved` é `pendente`; `mergeable` é `aprovada`, no sentido de que a aprovação não bloqueia o merge, tendo sido dada ou não exigida; os outros bloqueios escondem a aprovação e ela fica `null`). No GitHub, de uma chamada a mais, `gh pr view <n> -R <repo> --json statusCheckRollup,reviewDecision`, só para PR aberto: o pipeline é o pior dos checks (`falhou` > `rodando` > `pendente` > `sucesso`; sem checks, `sem`) e a aprovação vem de `reviewDecision` (`APPROVED` é `aprovada`; `CHANGES_REQUESTED` e `REVIEW_REQUIRED` são `pendente`; vazio, repositório sem exigência de revisão, é `nao_exigida`). Só `SUCCESS`, `NEUTRAL` e `SKIPPED` contam como `sucesso`: `STALE`, `COMPLETED` sem conclusão e qualquer conclusão ou estado que o orq não conhece ficam `pendente`. Saída com código 0 mas sem dado (não é JSON, `{}`, os dois campos nulos) conta como falha (`resposta_invalida`); `statusCheckRollup: []` (`sem`) e `reviewDecision: ""` (`nao_exigida`) são valores verdadeiros e substituem o anterior. Se essa chamada falha, o estado da MR sai atualizado e pipeline e aprovação mantêm o último valor bom (`null` se nunca houve), com a falha em `situacao_erro` e a idade dos valores em `situacao_em` (num cache do binário anterior, sem esse campo, vale o `valor_em` da linha; a página marca "vencido" passado o prazo da fonte `mr`); ela não vira `erro` da MR nem suspende a ferramenta.

Erro de autenticação de `glab`, `gh` ou `taiga` suspende a ferramenta por 30 min: o orq não tenta login nem define token. Na taiga-cli, é o exit 3 (`auth_*`, `session_*`, `secret_*`, `keyring_*`, `*_secret_*`, `password_file_*`). `orq atualizar --forcar` passa por cima de uma suspensão anterior, mas uma recusa na própria execução interrompe as chamadas seguintes da ferramenta. A suspensão aparece em `fontes.<fonte>.erro`.

O snapshot não traz os tokens de sidebar. O daemon publica, com nomes próprios, `orq` no pane do coordenador e `orq_mrs` no workspace, e nunca toca token de outro produtor (README, "Daemon e enriquecedores").

## Esquema

```text
{
  "versao": 1,
  "gerado_em": data,
  "coordenadores": [Coordenador],
  "projetos": [ProjetoTom],                # índice de tom de cada projeto, na ordem de chegada
  "pendencias_abertas": [Pendencia],       # todas as abertas, de todos os coordenadores
  "fontes": {"herdr": Fonte, "mr": Fonte, "taiga": Fonte},
  "maquinas": [Maquina]                    # as que quem pede vê: as próprias; o Gerente, as de todos; por dono e nome
}

Maquina {
  "id": int,
  "nome": string,                          # o hostname no registro; troca com orq maquina renomear ou pela web
  "hostname": string,
  "dono": {"id": string, "nome": string},
  "online": bool,                          # último heartbeat há menos de ORQ_OFFLINE_APOS (1 min) e sem erro recente de versão da API
  "ultimo_heartbeat": data|null,           # nulo sem heartbeat, ou depois da revogação do token dela
  "criada_em": data,
  "esta": bool,                            # é a máquina de quem pede
  "motivo_offline": "api_desatualizada"|"timeout"|null,  # nulo quando online
  "api_cliente": int|null,                 # versão da API falada pelo cliente quando motivo_offline é "api_desatualizada" (nulo quando online)
  "api_servidor": int|null,                # versão da API do servidor quando motivo_offline é "api_desatualizada" (nulo quando online)
  "compatibilidade_api": {                 # opcional (US #151): diagnóstico de compatibilidade por componente frente à janela do servidor
    "situacao": "atual"|"atualizacao_recomendada"|"incompativel_cliente"|"incompativel_servidor"|"desconhecida",
    "versao_servidor": int,
    "faixa_min": int,
    "faixa_max": int,
    "daemon": {"versao": int, "situacao": string, "encerra_em": int, "observado_em": data, "acao": string}|null,
    "cli": {"versao": int, "situacao": string, "encerra_em": int, "observado_em": data, "acao": string}|null
  }|null
}

ProjetoTom {                               # o TUI pinta o título da onda com paleta[indice % len(paleta)]
  "projeto": string,
  "indice": int                            # 0, 1, 2…: dado na 1ª vez que o projeto aparece, nunca muda nem se repete
}

Fonte {
  "consultado_em": data|null,              # última consulta, boa ou não
  "atualizado_em": data|null,              # último valor bom
  "erro": Erro|null                        # o que vale para a fonte inteira: falha do Herdr ou ferramenta suspensa
}

Erro {
  "codigo": "binario_ausente"|"autenticacao"|"nao_encontrado"|"tempo_esgotado"|"falha_comando"|"resposta_invalida",
  "mensagem": string,                      # da ferramenta, cortada
  "em": data                               # na fonte, o início da suspensão
}

Herdr {                                    # estado vivo de um pane
  "status": "idle"|"working"|"blocked"|"done"|"unknown"|"ausente"|null,
                                           # unknown: pane sem agente; ausente: o Herdr respondeu e o pane não existe;
                                           # null: o Herdr nunca respondeu
  "agente": string|null,                   # "claude", "codex"
  "nome": string|null,                     # nome do agente no Herdr
  "workspace_id": string|null,
  "referencia": string|null,               # o pane como a pessoa o acha: "workspace/pane (id)", "workspace/tab (id)" sem nome no pane, só o id se o Herdr não deu nome; nulo sem sessão do Herdr e com o pane ausente (status "ausente": o Herdr não o tem, não há nome a citar) (campo novo, aditivo: não sobe `versao`)
  "atualizado_em": data|null,
  "erro": Erro|null                        # a última consulta ao Herdr falhou: o resto é o último valor bom
}

Coordenador {
  "nome": string,
  "pane_id": string|null,                  # pane do Herdr do coordenador
  "workspace_id": string|null,
  "projeto_padrao": string|null,           # slug do Taiga usado em TG-<n> sem projeto
  "modelo": string|null,                   # id do modelo do coordenador ("claude-opus-4-6"); nulo se não informado
  "esforco": string|null,                  # esforço do coordenador ("high"); nulo se não informado
  "registrado_em": data,                   # último registro
  "herdr": Herdr|null,                     # nulo sem pane_id
  "ondas": [Onda]
}

Onda {
  "id": int,
  "coordenador": string,
  "dono": {"id": string, "nome": string}|null,   # quem criou a onda (US #57); nulo só em onda anterior a qualquer usuário
  "maquina": Maquina|null,                 # onde a onda executa: a máquina do orq onda criar; nulo em onda anterior ou criada sem máquina
  "titulo": string,
  "nome": string,                          # nome da onda no pane do coordenador (orq onda criar --nome); "" numa onda antiga cujo título não começa por um nome válido (campo novo, aditivo: não sobe `versao`)
  "autorizacao_ate": "plano"|"mr-pronta"|"merge",
  "ordem": "estrita"|"livre",
  "modelo": string|null,                   # id do modelo do coordenador da onda (ou herdado do coordenador registrado)
  "esforco": string|null,                  # esforço do coordenador da onda
  "criada_em": data,
  "encerrada_em": data|null,
  "pausada_em": data|null,                 # opcional (US #194): quando a onda foi pausada via orq onda pausar
  "pausa_motivo": string|null,             # opcional (US #194): motivo informado em --motivo
  "pausada_por": string|null,              # opcional (US #194): quem pausou a onda
  "ultima_atividade_em": data|null,        # opcional (US #194): última atividade real registrada na onda
  "inatividade": InatividadeOnda|null,     # US #194: estado do monitoramento de inatividade (nulo em ondas encerradas)
  "us": [US],
  "mensagens": [Mensagem]                  # mensagens enviadas pela web ao coordenador, em ordem decrescente de envio
}

InatividadeOnda {
  "estado": "ativa"|"parada"|"pausada"|"suprimida",
  "motivo": "sem_atualizacoes"|"onda_pausada"|"espera_humana"|"onda_pronta"|"maquina_offline"|null,
  "parada_desde": data|null,               # referência da última atividade quando estado == "parada"
  "patamar_atual": string|null,            # ex.: "1h", "2h"
  "patamar_indice": int,                   # 0 quando não parada; 1, 2… conforme patamar atingido
  "aviso_coord_estado": "nao_aplicavel"|"pendente"|"enviado"|"falhou",
  "aviso_coord_em": data|null,
  "aviso_coord_erro": string|null
}

Mensagem {
  "id": int,
  "onda_id": int,
  "coordenador": string,
  "texto": string,                         # texto livre da pessoa (até 8 KiB)
  "enviada_por": string,                   # identificador do usuário no Keycloak (US #56; antes, o usuário do proxy ou "local")
  "enviada_por_nome": string|null,         # nome legível dele; null se não for um usuário conhecido
  "enviada_em": data,
  "avisada_em": data|null,                 # quando o daemon entregou o aviso ao coordenador
  "aviso_falhou_em": data|null,            # quando o aviso falhou (ex.: coordenador ausente)
  "resposta": string|null,                 # resposta única do coordenador (markdown, até 64 KiB)
  "respondida_por": string|null,
  "respondida_em": data|null,
  "sem_coordenador": bool                  # sem resposta e o aviso falhou porque o coordenador sumiu
}

US {
  "id": string,                            # exibição curta, "TG-215"
  "chave": string,                         # chave única, "colaboradados/215"
  "projeto": string,                       # slug do Taiga
  "ref": int,
  "onda_id": int,
  "posicao": int,                          # 1, 2… dentro da onda
  "depende_de": [string],                  # chaves das US de que esta depende
  "status": "wait"|"plan"|"exec"|"rev"|"done",
  "ciclo": int,                            # começa em 1; sobe ao reabrir de done com --forcar (preserva histórico do ciclo anterior)
  "pane_id": string|null,                  # pane que conduz a US agora
  "papel": "planejamento"|"implementacao"|"revisao"|null,
  "rodada": int|null,
  "modelo": string|null,                   # id do modelo do pane ("claude-fable-5-2"); nulo até o status vir com --modelo; sob controle 2E, segue a identidade efetiva da tentativa (nulo se desconhecida) na troca de produtor ou de pane
  "esforco": string|null,                  # esforço do pane ("medium"); nulo se não informado (mesma regra sob controle 2E)
  "modelo_executor": string|null,          # id do modelo do executor (implementacao); mantido ao passar para revisão
  "esforco_executor": string|null,         # esforço do executor
  "modelo_revisor": string|null,           # id do modelo do revisor (revisao)
  "esforco_revisor": string|null,          # esforço do revisor
  "espera_motivo": string|null,            # por que a US espera (bloqueio externo), registrado por `orq us espera`; nulo sem motivo
  "spec": Spec|null,                       # a spec registrada (`orq spec registrar`); nulo sem registro
  "atualizado_em": data,
  "mrs": [MR],
  "pendencias": [Pendencia],               # abertas e resolvidas
  "revisoes": [RevisaoRodada],             # rodadas de revisão registradas (por ciclo e rodada); [] quando vazio
  "telemetria": [EventoTelemetria],        # marcos idempotentes de tempos e causas; [] quando vazio
  "herdr": Herdr|null,                     # nulo sem pane_id
  "taiga": {
    "titulo": string|null,
    "status": string|null,                 # nome do status no Taiga, "In progress"
    "url": string|null,
    "epicos": [{"ref": int, "titulo": string, "url": string}],  # ausente sem épico ou sem resposta do Taiga
    "atualizado_em": data|null,
    "erro": Erro|null
  }
}

Spec {
  "caminho": string,                       # pasta da spec, relativa à raiz do repositório da MR
  "mr_url": string,                        # a MR da spec (ligada à US pelo mesmo comando)
  "estado": "registrada"|"em_validacao"|"aprovada"|"mudou"|"mesclada",
  # mesclada: a MR da spec está mesclada. Senão, vale a última pendência `validacao`: aberta e sem resposta é
  # em_validacao; respondida com Aprovar é aprovada (ou mudou, se a conferência do daemon achou mudança além do
  # decisoes.md); qualquer outra (nenhuma, Pedir ajustes) é registrada.
  "registrada_em": data,
  "atualizada_em": data,                    # último registro ou --substituir
  "versao": int,                           # 1 no registro inicial, +1 a cada --substituir (campo novo, aditivo: não sobe `versao` do snapshot)
  "validacao": string|null,                # id da última `validacao` ("TG-59#P1")
  "sha_validacao": string|null,            # cabeça da MR da spec que o orq gravou ao importá-la
  "sha_aprovado": string|null,             # o mesmo SHA, quando essa validação foi aprovada
  "sha_cabeca": string|null,               # cabeça da MR na última conferência do daemon (do mesmo sha_aprovado)
  "conferencia": {                         # nulo até o daemon conferir
    "sha_aprovado": string, "sha_cabeca": string,
    "pode_mesclar": bool,                  # nada mudou na pasta da spec além de decisoes.md
    "mudou_na_pasta": [string],            # arquivos da pasta (relativos a ela) que mudaram, sem o decisoes.md
    "fora_da_pasta": [string],             # sinal à parte: a forja aponta estes arquivos fora da pasta ("a MR não é só da spec"); não reprova a spec
    "fora_da_pasta_erro": string           # ausente; a falha de ler esse sinal
  }|null,
  "conferida_em": data|null,
  "conferencia_erro": Erro|null            # a última conferência falhou (forja fora do ar); a conferência acima é a última boa
}

MR {
  "url": string,                           # normalizada, sem query, fragmento ou subpágina
  "projeto_path": string,                  # "basis/iac/plataforma" ou "BasisTI/orq"
  "iid": int,
  "iac": bool,                             # projeto sob basis/iac/
  "estado": "draft"|"aberta"|"pronta"|"mesclada"|"fechada"|null,   # nulo até a primeira consulta boa
  "precondicao": string|null,              # "Mesclar depois de …": o que falta para a MR em Draft sair dele; só vale com estado "draft"
  "adicionada_em": data,
  "atualizado_em": data|null,              # última consulta boa à forja
  "erro": Erro|null,                       # última consulta, se falhou
  "pipeline": "sucesso"|"falhou"|"rodando"|"pendente"|"sem"|null,
                                           # do último valor bom; "sem": a MR não tem pipeline nem check;
                                           # null: a forja não disse (nunca consultada, forja antiga, ou a consulta extra falhou sem valor anterior)
  "aprovacao": "aprovada"|"pendente"|"nao_exigida"|null
                                           # null: como em pipeline (o consumidor lê como desconhecida)
  "situacao_em": data|null,                # quando pipeline e aprovação foram lidos da forja (nulo se nunca)
  "situacao_erro": Erro|null               # a consulta extra do GitHub falhou e pipeline/aprovação são os de situacao_em
}

Pendencia {
  "id": string,                            # "TG-215#P2"
  "us": string,                            # chave da US
  "numero": int,                           # sequencial por US, nunca reaproveitado
  "tipo": "duvida"|"autorizacao"|"decisao",
  "texto": string,
  "pane_origem": string|null,              # pane que abriu
  "aberta": bool,
  "resposta": string|null,                 # texto livre da pessoa; vira a resposta final ao resolver
  "aberta_em": data,
  "resolvida_em": data|null,
  "onda_id": int,                          # onda atual da US
  "coordenador": string,                   # dono dessa onda
  "chave": string,                         # "projeto/215#P2": o que orq pend ver aceita sem ambiguidade
  "estado": "aberta"|"respondida"|"resolvida",   # respondida: aberta = true e respondida_em preenchido
  "tem_detalhe": bool,                     # false nas pendências antigas, que só têm o título
  "opcoes": [Opcao],                       # [] sem opções
  "slug": string|null,                     # origem da importação (o arquivo <slug>.md)
  "arquivo": string|null,                  # caminho do arquivo importado
  "autor": string|null,                    # agente que abriu
  "resposta_opcao": int|null,              # id da opção que a pessoa escolheu
  "respondida_em": data|null,
  "respondida_por": string|null,           # identificador do usuário no Keycloak (US #56) ou "chat"; registro antigo pode ter o usuário do proxy ou "local"
  "respondida_por_nome": string|null,      # nome legível do usuário; null para "chat" e registro antigo
  "avisada_em": data|null,                 # quando o coordenador recebeu o aviso da resposta
  "resposta_versao": int,                  # sobe a cada troca de resposta; o aviso confirma esta versão
  "arquivo_alterado": bool,                # o arquivo mudou depois do registro; a pendência não mudou
  "sem_coordenador": bool                  # respondida, e o aviso falhou porque o coordenador sumiu
}

Opcao {"id": int, "titulo": string, "descricao": string, "recomendada": bool}

RevisaoRodada {                            # rodada de revisão da US (US #87 / 2B)
  "id": int,
  "projeto": string,
  "ref": int,
  "us": string,                            # chave "projeto/ref"
  "onda_id": int,
  "ciclo": int,                            # ciclo da US (1, 2…); reabrir de done abre novo ciclo
  "rodada": int,                           # 1, 2…; único por (projeto, ref, ciclo, rodada)
  "sha": string|null,                      # commit revisado (hex lowercase)
  "resultado": "aprovada"|"devolvida"|"bloqueada"|"falhou",
  "modelo": string|null,                   # modelo efetivo do revisor
  "esforco": string|null,                  # esforço do revisor
  "familia": string|null,                  # família derivada de modelo (ou explícita); null se desconhecida
  "achados": {                             # null = informação ausente; {0,0,0} = zero achados confirmados
    "bloqueante": int,
    "serio": int,
    "menor": int
  }|null,
  "causa_retorno": "codigo"|"ci"|"rebase"|"evidencia_insuficiente"|"escopo"|"spec"|"outro"|null,
  "observacao": string|null,
  "registrada_em": data,
  "atualizada_em": data
}

EventoTelemetria {                         # marco idempotente de tempo/causa (US #87 / 2B)
  "id": int,
  "projeto": string,
  "ref": int,
  "us": string,
  "onda_id": int,
  "ciclo": int,
  "rodada": int|null,
  "tipo": "elegivel"|"despacho"|"relatorio_disponivel"|"revisao_inicio"|"revisao_fim"|"bloqueio"|"resposta"|"retomada",
  "chave": string,                         # chave de idempotência; única por (projeto, ref, tipo, chave)
  "origem_em": data|null,                  # horário real do evento (nunca inventado quando ausente)
  "observado_em": data,                    # horário em que o orq observou/registrou o evento
  "papel": "planejamento"|"implementacao"|"revisao"|null,
  "modelo": string|null,
  "esforco": string|null,
  "familia": string|null,
  "sha": string|null,
  "referencia": string|null,               # ex. "TG-87#P1" para parear bloqueio, resposta e retomada
  "causa": string|null,
  "observacao": string|null
}
```

## Consultas prontas de revisão e telemetria (US #87 / 2B)

Comando nativo (consulta o banco via API, respeitando o recorte do usuário e usando união de intervalos por ciclo para o caminho crítico):

```bash
# Achados por modelo, projeto, período, rodadas até aprovação e tempos por ciclo
orq metricas --projeto orq --de 2026-12-01 --ate 2026-12-31 --output json

# Filtrar por modelo ou família
orq metricas --modelo gpt-6.3-astra --output json
orq metricas --familia gpt --projeto orq
```

Exemplos de `jq` sobre `orq snapshot --incluir-encerradas` (quando se quer inspecionar direto do snapshot):

```bash
# Achados por modelo/família (ignorando rodadas com achados ausentes, mantendo zero achados)
orq snapshot --incluir-encerradas | jq '
  [.coordenadores[].ondas[].us[].revisoes[]]
  | group_by([.familia, .modelo, .esforco])
  | map({
      familia: .[0].familia,
      modelo: .[0].modelo,
      esforco: .[0].esforco,
      rodadas: length,
      aprovadas_zero: ([.[] | select(.resultado=="aprovada" and .achados != null and (.achados.bloqueante+.achados.serio+.achados.menor)==0)] | length),
      achados_ausentes: ([.[] | select(.achados == null)] | length),
      bloqueante: ([.[] | select(.achados != null) | .achados.bloqueante] | add // 0),
      serio: ([.[] | select(.achados != null) | .achados.serio] | add // 0),
      menor: ([.[] | select(.achados != null) | .achados.menor] | add // 0)
    })'

# Quantas rodadas cada US levou até a aprovação (por projeto, ciclo e período)
orq snapshot --incluir-encerradas | jq --arg proj "orq" --arg de "2026-12-01T00:00:00Z" '
  [.coordenadores[].ondas[].us[] | select(.projeto == $proj)
   | .chave as $us
   | [.revisoes[] | select(.registrada_em >= $de)]
   | group_by(.ciclo)[]
   | {
       us: $us,
       ciclo: .[0].ciclo,
       rodadas: length,
       aprovada_na_rodada: ([.[] | select(.resultado == "aprovada") | .rodada] | min)
     }]'
```

`texto`, `titulo` e `resposta` vêm de agentes e podem trazer qualquer caractere; quem desenha no terminal deve escapar controles (a CLI faz isso no modo texto).

## Exemplo

```json
{
  "versao": 1,
  "gerado_em": "2026-10-11T14:10:00Z",
  "coordenadores": [
    {
      "nome": "colaboradados",
      "pane_id": "wB:p1",
      "workspace_id": null,
      "projeto_padrao": "colaboradados",
      "registrado_em": "2026-10-11T14:00:00Z",
      "herdr": {
        "status": "working",
        "agente": "claude",
        "nome": null,
        "workspace_id": "wB",
        "atualizado_em": "2026-10-11T14:09:58Z",
        "erro": null
      },
      "ondas": [
        {
          "id": 1,
          "coordenador": "colaboradados",
          "dono": {"id": "9f1c2a7e-sub-do-keycloak", "nome": "Ana Souza"},
          "titulo": "Melhorias da noite",
          "nome": "melhorias-noite",
          "autorizacao_ate": "mr-pronta",
          "ordem": "estrita",
          "criada_em": "2026-10-11T14:00:01Z",
          "encerrada_em": null,
          "us": [
            {
              "id": "TG-215",
              "chave": "colaboradados/215",
              "projeto": "colaboradados",
              "ref": 215,
              "onda_id": 1,
              "posicao": 1,
              "depende_de": [],
              "status": "exec",
              "pane_id": "wB:p3",
              "papel": "implementacao",
              "rodada": 1,
              "atualizado_em": "2026-10-11T14:02:00Z",
              "mrs": [
                {
                  "url": "https://gitlab.basis.com.br/basis/colaboradados/api/-/merge_requests/41",
                  "projeto_path": "basis/colaboradados/api",
                  "iid": 41,
                  "iac": false,
                  "estado": "pronta",
                  "adicionada_em": "2026-10-11T14:05:00Z",
                  "atualizado_em": "2026-10-11T14:09:30Z",
                  "erro": null
                }
              ],
              "pendencias": [
                {
                  "id": "TG-215#P1",
                  "us": "colaboradados/215",
                  "numero": 1,
                  "tipo": "autorizacao",
                  "texto": "aplicar a migration no banco de homologação",
                  "pane_origem": "wB:p3",
                  "aberta": true,
                  "resposta": null,
                  "aberta_em": "2026-10-11T14:04:00Z",
                  "resolvida_em": null,
                  "onda_id": 1,
                  "coordenador": "colaboradados"
                }
              ],
              "herdr": {
                "status": "blocked",
                "agente": "claude",
                "nome": "tg215-exec",
                "workspace_id": "wB",
                "atualizado_em": "2026-10-11T14:09:58Z",
                "erro": null
              },
              "taiga": {
                "titulo": "Exportar a folha em CSV",
                "status": "In progress",
                "url": "https://agile.basis.com.br/project/colaboradados/us/215",
                "atualizado_em": "2026-10-11T14:06:00Z",
                "erro": null
              }
            }
          ]
        }
      ]
    }
  ],
  "projetos": [
    {"projeto": "colaboradados", "indice": 0}
  ],
  "pendencias_abertas": [
    {
      "id": "TG-215#P1",
      "us": "colaboradados/215",
      "numero": 1,
      "tipo": "autorizacao",
      "texto": "aplicar a migration no banco de homologação",
      "pane_origem": "wB:p3",
      "aberta": true,
      "resposta": null,
      "aberta_em": "2026-10-11T14:04:00Z",
      "resolvida_em": null,
      "onda_id": 1,
      "coordenador": "colaboradados"
    }
  ],
  "fontes": {
    "herdr": {"consultado_em": "2026-10-11T14:09:58Z", "atualizado_em": "2026-10-11T14:09:58Z", "erro": null},
    "mr": {"consultado_em": "2026-10-11T14:09:30Z", "atualizado_em": "2026-10-11T14:09:30Z", "erro": null},
    "taiga": {
      "consultado_em": "2026-10-11T14:06:00Z",
      "atualizado_em": "2026-10-11T14:06:00Z",
      "erro": {"codigo": "autenticacao", "mensagem": "taiga suspenso: taiga: session_expired", "em": "2026-10-11T14:08:00Z"}
    }
  }
}
```

### Tempos automáticos por onda (orq #171)

O snapshot mantém o formato anterior de `telemetria`. A API v24 de `orq metricas --output json` acrescenta `ciclos[].tempos_por_onda[]`. Cada entrada identifica a onda e lista os marcos da US e do ciclo com papel, rodada, referência, origem, primeira observação e, quando disponíveis, mtime estimado e conclusão da transição. A consulta de telemetria usa o dono da onda do fato. A transferência da US preserva a regra anterior das revisões.

Cada medida traz `segundos`, `estimativa_s`, `pares` e `lacunas`. Use os segundos comprovados para comparar ondas. Zero indica extremos coincidentes. Nulo indica ausência de pares daquela qualidade. A data de modificação do arquivo é uma estimativa de disponibilidade, separada de `origem_em`. O relógio de observação não completa uma duração automática sem origem. Não some as duas colunas de qualidade.

Execução e planejamento vão do despacho ao relatório, separados por papel. Revisão vai de início a fim. Espera reúne fila até despacho e bloqueio até retomada. Entrega até transição usa a conclusão persistida da mesma PR. A união de intervalos em cada categoria evita contar sobreposições duas vezes. O decorrido da passagem na #165 continua dependendo da entrada e do término da US. Não se obtém o decorrido somando categorias. O detalhe guarda lacunas de pares incompletos, ambíguos ou invertidos.
