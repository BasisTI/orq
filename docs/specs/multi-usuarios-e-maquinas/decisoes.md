# Decisões — épico "Operar o orq com vários usuários e várias máquinas"

As falas abaixo respondem às perguntas da conversa de planejamento; a decisão de cada seção diz qual opção foi escolhida. Todas foram confirmadas em conjunto no fechamento da conversa ("Confirmo", 2026-12-02).

## D1 — Servidor central único
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** uma Central só (banco e web) num servidor sempre ligado; o daemon de cada máquina envia o estado e os eventos para ele, e login e papéis valem só nele.
- **Fala:** "opção a"

## D2 — A CLI fala direto com o servidor
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a CLI usa a API do servidor; sem rede, os comandos de escrita falham com erro claro. Não há banco local com sincronização.
- **Fala:** "opção a"

## D3 — Login OIDC por device flow e token de máquina
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** `orq login` por *device flow* no uso normal, atrelado ao usuário e à máquina e renovado sozinho; token de máquina gerado e revogado na web para servidor sem interação.
- **Fala:** "opção c"

## D4 — O orq fala OIDC com o Keycloak da Basis
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o próprio `orq` faz o OIDC na web (redirect e callback) e na CLI, com o Keycloak já usado nas aplicações da Basis; o proxy da frente fica só com o TLS.
- **Fala:** "opção a / Já temos o keycloak que usamos em todas as aplicações"

## D5 — Papéis Gerente e Desenvolvedor
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o Gerente vê as ondas de todos os usuários; o Desenvolvedor vê só as que ele mesmo criou.
- **Fala:** "opção a"

## D6 — O que o Gerente pode fazer nas ondas dos outros
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o Gerente responde pendências e envia mensagens ao coordenador de qualquer onda. Nas ondas dos outros não cria, não adiciona US, não muda status e não encerra; as próprias ondas ele opera como um Desenvolvedor.
- **Fala:** "O Gerente pode responder às pendências, mas não abra onda, não atualiza status" e, esclarecendo, "opção a / Sim, o Gerente pode mandar uma mensagem ao coordenador. É mais um papel de comunicação."

## D7 — O papel de Gerente vem do Keycloak
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** um *client role* no client do `orq` no Keycloak define o Gerente; quem não o tem é Desenvolvedor.
- **Fala:** "Pergunta 7: opção a"

## D8 — Kubernetes da Basis com PostgreSQL
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o servidor é o mesmo binário `orq` empacotado como imagem, publicado no Kubernetes da Basis pelo ArgoCD, com PostgreSQL do operador.
- **Fala:** "opção b"

## D9 — O SQLite sai
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** só existe o modo servidor; para uso individual sobe-se um servidor local. A store e os testes passam a usar Postgres.
- **Fala:** "opção a"

## D10 — Importar todo o central.db atual
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** um comando de importação leva todo o histórico do `central.db` do `cedagente` para o Postgres, atribuído ao responsável e à máquina `cedagente`.
- **Fala:** "opção a"

## D11 — Máquina, online e onde a onda executa
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a máquina é registrada pelo daemon ao se autenticar, com o nome do `hostname`, que pode ser trocado. Fica online enquanto o daemon envia *heartbeat* (a cada 15 s); depois de 1 min sem ele fica offline e o estado vindo dela aparece `vencido`. A onda executa na máquina do coordenador que a criou.
- **Fala:** "sim, bate"

## D12 — Selo de máquina e lista no cabeçalho
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** cada onda mostra a máquina em que roda, com online ou offline; o cabeçalho mostra a lista compacta das máquinas do usuário. As abas não mudam.
- **Fala:** "opção a"

## D13 — Selo e filtro de usuário para o Gerente
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** selo de usuário na onda e filtro por usuário em Todos e Pendências, guardado no endereço; para o Gerente, a lista de máquinas do cabeçalho mostra as de todos, agrupadas por usuário.
- **Fala:** "opção a"

## D14 — O daemon local consulta forjas, Taiga e Herdr
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o daemon de cada máquina continua consultando forjas, Taiga e Herdr com as credenciais do usuário e envia o resultado ao servidor, que não guarda credencial de ninguém.
- **Fala:** "opção a"

## D15 — Conexão de saída do daemon para as ações
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o daemon mantém uma conexão de saída com o servidor e recebe por ela avisos ao coordenador, limpeza depois do merge e nome do pane. O servidor nunca abre conexão para as máquinas; ação para máquina offline fica guardada até o daemon voltar.
- **Fala:** "sim, bate"

## D16 — Recorte em seis US
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** Servidor central em Postgres → CLI e daemon falando com o servidor → #56 → #57 → #58 → Importar o `central.db` e publicar no Kubernetes. Nada é publicado antes da #56.
- **Fala:** "sim, serve"

## D17 — Onde ficam as specs das US novas
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** o desenho completo, com as seis US, fica no `README.md` do épico; agora saem só as pastas de #56, #57 e #58, e as das US novas são criadas quando elas tiverem ref no Taiga.
- **Fala:** "opção a"

## D18 — Critérios de aceite das US novas
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** os critérios de aceite das três US novas são os do `README.md` do épico.
- **Fala:** "Aprovado"

## D19 — Operação fora do repositório e decisões técnicas no plano
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** client do Keycloak, DNS, certificado e segredo ficam com quem opera. Protocolo da conexão do daemon, formato da API e biblioteca OIDC são escolhidos no plano de cada US; só volta ao responsável o que mudar algo que ele vê ou usa.
- **Fala:** "Aprovado"

## D20 — Specs lidas pelo daemon, sem conta de serviço
- **Data:** 2026-12-02
- **Origem:** conversa de planejamento (r1)
- **Decisão:** a leitura das specs segue a D14: o daemon do dono da onda lê a spec pela forja, com as credenciais do usuário, e envia o conteúdo ao servidor, que mostra a cópia guardada na web e na página pública. Não há conta de serviço do GitLab nem do GitHub; com a máquina offline, a spec fica na última versão lida, marcada `vencido`.
- **Fala:** "opção a"
