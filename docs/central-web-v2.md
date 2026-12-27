# Central web v2 (spec da implementação)

> Desde as US #123 e #124 a web é servida pelo `orq servidor`, sobre PostgreSQL, e o daemon não serve nada. As menções abaixo a `orq daemon --web`, `--web-publico`, `--web-cabecalho` e ao SQLite são do desenho original; veja o README, "Servidor central".

Spec da US #21. Ela diz como implementar, em `internal/web`, o que o protótipo aprovado mostra. O que a tela é, para quem e por quê está em [`PRODUCT.md`](../PRODUCT.md); o tema, os componentes e as regras de selo e de cor, em [`DESIGN.md`](../DESIGN.md); os dados, em [`docs/snapshot.md`](snapshot.md); as rotas e a segurança de hoje, no README (seções "Pendências com contexto e resposta pela web" e "Central pela web"). Este documento só registra o que muda.

- **Protótipo aprovado:** `https://cedagente-orq.basisti.com.br/prototipo/` (atrás de login). Aprovado como composição em 2026-10-22. Ele é descartável e **não** entra no repositório; seus dados são sintéticos.
- **Origem das decisões:** cada decisão abaixo traz a origem entre parênteses: `P` é o retorno da pessoa sobre o protótipo (2026-10-22), `R` é o README, `S` é o `docs/snapshot.md`, `H` é o código do htmx 2.0.6 lido para esta spec.
- **Revisada** por revisão independente (r1, sobre o head `cc04725`); as correções desta versão estão no relatório da rodada r3. Os achados citados abaixo como B/S/M são os dessa revisão.
- Estado atual conferido no `main` (`9e811b6`): rotas em `internal/web/web.go`, modelos em `internal/web/tmpl/`, um `estilo.css` único embutido, CSP `default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'`, sem JS.

## 1. O que muda, em uma tela

A web deixa de ter "pendências" como página inicial e a Central como página à parte. Passa a ter uma Central só, com abas (a troca de rotas é feita por último, §2.2):

- **Todos** e **uma aba por projeto** (slug do Taiga): as ondas abertas em accordion, e dentro delas as US em accordion, com MRs e pendências.
- **Pendências**: unificada em duas abas internas — **Atuais** (padrão, somente não respondidas em `aberta_em DESC, id DESC`, com filtros em cascata projeto → coordenador → onda e usuário para Gerente) e **Histórico** (`?aba=historico`, todos os status com filtros Projeto e Onda só dígitos), paginadas de 20 em 20 no SQL. A faixa superior inclui também o item **Ondas** (`/ondas`, sem contador) junto de **Pendências**.
- **Responder** passa a ser feito no lugar (na US ou na aba Pendências), sem trocar de página, por `hx-post`. A página `/p/…` continua para link direto e para quem está sem JS.

A web continua somente leitura, **exceto** pela resposta às pendências (R). Merge, status, encerramento e despacho não ganham botão (P).

## 2. Arquitetura em `internal/web`

### 2.1 Regra central: a tela sai do snapshot

**A tela é montada a partir do `central.Snapshot`, nunca de consultas ao banco feitas pelo handler.** O projeto multi-máquina (fora do escopo, §9) vai trocar a fonte do snapshot; a tela não pode precisar ser refeita. Isso vira três regras de código:

1. **Uma função pura por tela:** `vistaCentral(snap central.Snapshot, agora time.Time, f Filtro) Central`. Não abre banco, não chama ferramenta, não lê relógio (recebe `agora`). Os testes alimentam um `Snapshot` montado à mão (§8).
2. **Uma interface de leitura**, no pacote `web`, em vez de `*central.Store` espalhado:

   ```go
   type Fonte interface {
       Snapshot(ctx context.Context, incluirEncerradas bool) (central.Snapshot, error)
       VerPendencia(ctx context.Context, coord *central.Coordenador, p refs.Pend) (central.Pendencia, error)
       HistoricoRespostas(ctx context.Context, p refs.Pend) ([]central.RespostaRegistrada, error)
       LerUS(ctx context.Context, u refs.US) (central.US, error)
       ListarPendencias(ctx context.Context, f central.FiltroPendencias) ([]central.Pendencia, error)
       ContarPendencias(ctx context.Context, f central.FiltroPendencias) (int, error)
       Diario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) ([]central.Evento, error)
       ContarDiario(ctx context.Context, coord *central.Coordenador, f central.FiltroDiario) (int, error)
   }
   ```

   `*central.Store` a implementa; **os nomes e assinaturas acima são os do `Store` no `main` (`9e811b6`)**: `VerPendencia`, `HistoricoRespostas`, `LerUS`, `ListarPendencias`, `ContarPendencias`, `Diario` e `ContarDiario` existem hoje e são os que o `internal/web` já chama. A story 2 só confere se algum mudou até lá. A **escrita** continua pelo `Store` (`ResponderPendencia`), e é a única (R).
3. **O snapshot é lido uma vez por requisição** e o resultado serve a página inteira. Dois handlers na mesma requisição não podem ver instantes diferentes.

### 2.2 Rotas

A troca de `/` e de `/central` é **a última** a acontecer (story 3, §11): até lá, a web nunca fica sem a lista de pendências. A tabela mostra o **estado final**; a coluna "Story" diz onde cada linha entra.

| Rota | Antes | Depois | Story |
|---|---|---|---|
| `GET /central` | Central | **a Central nova** (aba Todos) até a story 3; depois, `308` para `/` | 2 (nova), 3 (308) |
| `GET /` | pendências abertas | lista de pendências **atual**, no visual novo, até a story 3; depois, **Central, aba Todos**. Com `coord`, `projeto` ou `onda` na query (os filtros da página antiga), `308` para `/pendencias` com a mesma query | 3 |
| `GET /projeto/{slug}` | não existe | aba de um projeto; as ondas com ao menos uma US dele; 404 se o slug não tem onda aberta | 2 |
| `GET /pendencias` | não existe | aba Pendências unificada (Atuais padrão e `?aba=historico`), paginação 20/20 no SQL e filtros por aba; com `HX-Request`, só o fragmento `#pend-conteudo` (exceção abaixo) | 3 / #182 |
| `GET /p/{projeto}/{ref}/{n}` | detalhe | **continua**, no visual novo: link direto, sem accordion | 3 |
| `GET /p/{projeto}/{ref}/{n}/corpo` | não existe | **fragmento** do corpo da pendência (contexto, opções, formulário); carregado na primeira abertura do accordion | 3 |
| `POST /p/{projeto}/{ref}/{n}/responder` | grava e redireciona | **mesmo contrato** (§5.3); com `HX-Request` devolve fragmento, sem ele continua redirecionando (post/redirect/get) | 3 |
| `GET /vivo` | não existe | **fragmento** da atualização de 30 s (§6) | 2 |
| `GET /ondas` | não existe | histórico de ondas, com item **Ondas** (sem badge) na barra superior (`nav.abas`) | #165 / #182 |
| `GET /onda/{id}` | diário | continua, no visual novo (abas US da Onda e Diário) | 4 |
| `GET /historico` | resolvidas | `308 Permanent Redirect` para `/pendencias?aba=historico` (preservando `pagina>=2` e `projeto` válidos); sem link no rodapé | #182 |
| `GET /saude` | saúde | continua, sem mudança | – |
| `GET /estatico/{arquivo}` | `GET /estilo.css` | **novo**: CSS, `htmx.min.js`, `app.js`, fontes e imagens embutidos (§4); `/estilo.css` é removido | 1 |

- **Por que essa ordem (S1).** O fluxo real é mesclar a story e rodar `orq upgrade` no daemon real (R: "Atualização"); a pessoa responde pendências pelo celular. Se a story 2 trocasse `/` pela Central, a pessoa ficaria sem lista de pendências até a story 3 (a Central nova ainda não tem pendência nas US). Por isso a story 2 entrega a Central nova em **`/central`** (a rota que já existe e que a pessoa e a skill do coordenador já usam), e as abas dela apontam: Todos → `/central`, projeto → `/projeto/{slug}`, Pendências → `/` (a lista atual). A story 3 inverte: `/` vira a Central, `/central` vira 308 e a aba Pendências aponta para `/pendencias`. **A cada merge a web tem os dois caminhos funcionando.**
- **Só `GET` e o `POST` de resposta.** `POST` nas demais, `PUT`, `DELETE` e `PATCH` continuam `405` (o que a #16 garante, R). O `/vivo` e os `/corpo` são `GET` e não gravam.
- **O que é fragmento htmx e o que é página:** são fragmentos `/vivo`, `/p/…/corpo`, a resposta do `POST` com `HX-Request` e `/pendencias` com `HX-Request`. Tudo o mais é página inteira. **Página inteira funciona sem JS** (a lista das ondas, os accordions por `<details>` e o `POST` por formulário); o JS só melhora (P: "fácil de entender").
- **Exceção: restauração do histórico (B3).** O htmx, ao restaurar a página no botão Voltar com `historyCacheSize:0`, pede a URL de novo e **troca o `<body>` pela resposta**. Com `HX-Request: true` o servidor devolveria só o fragmento e a página viraria o fragmento (provado no Chromium). Duas defesas, as duas obrigatórias: (1) a meta do htmx traz `"historyRestoreAsHxRequest":false`, e o pedido de restauração sai **sem** `HX-Request`; (2) o servidor trata `HX-History-Restore-Request: true` como página inteira, **mesmo que `HX-Request` venha**. A regra "com `HX-Request`, só o fragmento" vale **só quando não há `HX-History-Restore-Request`**. O `HX-Replace-Url` funciona com cache 0 (provado).
- **Mudanças de comportamento a avisar (M16):** (a) `/` deixa de ser a lista de pendências; o aviso que o daemon manda ao coordenador, o `registrada.json`, o `orq pend ver` e o TUI usam `/p/…` (`refs.URLPendencia`), que **não muda**; (b) os filtros `GET /?coord=&projeto=&onda=` da página atual passam a `308` para `/pendencias` com a mesma query, em vez de serem ignorados em silêncio pela aba Todos; (c) `/central` e `/onda/<id>` aparecem no README (tabela de rotas, "Central pela web") e na skill `orquestrador` (`references/central.md`, que manda o coordenador enviar `<ORQ_WEB_URL>/central` à pessoa); o `308` os mantém vivos, mas o **README é atualizado na story 3** e a **skill é atualizada pelo coordenador** depois do merge dela (§11); (d) `/estilo.css` some (só o `base.html` e o README o citam). `ORQ_WEB_URL` não é afetado. A regra por caminho no Caddy (operação, fora do `orq`) não foi lida: se existir para `/` ou `/estilo.css`, é preciso conferir.
- **Modelos:** `html/template` como hoje, embutidos. Um `base` (cabeçalho, abas, rodapé, `<link rel="icon">`) e um modelo por tela; os fragmentos são `define`s reaproveitados pela página inteira e pelo `/vivo`, para o mesmo HTML nunca existir duas vezes (§5.2).

### 2.3 O que sai do `Store.Snapshot` e o que precisa de consulta nova

O snapshot já traz tudo o que as abas, as barras e as linhas precisam. **Nenhuma consulta nova ao banco é necessária para as telas.**

| Elemento da tela | Origem no snapshot |
|---|---|
| contagem de ondas por aba (Todos, projeto) | `coordenadores[].ondas[]` (só abertas, o padrão do snapshot); projeto de uma onda = conjunto de `us[].projeto` |
| contagem da aba Pendências | `pendencias_abertas[]` com `estado == "aberta"` |
| barra da onda | `Onda` (`id`, `titulo`, `autorizacao_ate`, `ordem`), `Coordenador.nome`, `us[].status` (prontas/total) |
| pendências abertas da onda | `Pendencia.onda_id` e `estado` |
| sinal agregado das MRs | `MR.estado`, `pipeline` das MRs não `mesclada` nem `fechada` |
| selo `concluída` | a regra de [Encerrar a onda](../README.md#encerrar-a-onda), já usada pelo TUI e por `/central` (`central.EncerramentoDe(o).Pronta`) |
| estado do agente, `vencido` | `US.herdr.status` e `central.Vencido("herdr", …)`; **nome, pane e workspace nunca chegam ao modelo** (R) |
| status no Taiga, link | `US.taiga` |
| MR: estado, pipeline, aprovação, `vencido`, "consulta extra falhou" | `MR.*`, `situacao_em`, `situacao_erro` (US #16 e #19, S) |
| idade das fontes | `fontes.*` |
| cor do projeto | `projetos[].indice` (4 tons no protótipo; o TUI tem 8) |
| opções da cascata | do snapshot (§7), **não** das pendências como hoje |
| cabeçalho "quem sou" | `usuarioDe(r)` |

**O que continua precisando de consulta além do snapshot:**

- **O detalhe da pendência** (até 64 KiB cada, S: "o `detalhe` não vai no snapshot"). Por isso o accordion da pendência traz só o resumo na página e busca o corpo em `/p/…/corpo` na primeira abertura (`hx-trigger="toggle once"`). Uma Central com 20 pendências não carrega 20 detalhes por padrão. Usa `VerPendencia` e `HistoricoRespostas`, que o `detalhe` já usa.
- **O histórico de respostas** (`HistoricoRespostas`), que só a página `/p/…` e o corpo mostram.
- **O Taiga e as MRs de uma US** na página `/p/…` (`LerUS`).
- **Regra do accordion de pendência (M6):** o servidor **nunca serve `<details open>` em pendência**. Um `<details>` servido aberto não dispara `toggle` (0 pedidos de corpo na carga) e o primeiro fechamento consome o `once`: o corpo nunca carregaria. Aberto só por clique, ou por `app.js` ao seguir `#hash` (isso dispara `toggle`, provado).
- **O diário da onda**, como hoje.

Resultado: o custo de uma página das abas é o de **um `Snapshot`** (uma transação de leitura, sem consulta externa: a leitura é do cache que o daemon grava, S).

### 2.4 Estados que a vista deriva (sem gravar nada)

- **Ordem das ondas: por atenção** (P, decisão 1), depois por id: 3 = tem pendência esperando; 2 = tem MR aberta com pipeline `falhou`; 1 = tem MR `pronta`; 0 = o resto. Uma nota na página diz a ordem. É a única ordem diferente da do snapshot (S: "ondas por id"); a vista reordena.
- **Selo de MR depende do limite da onda:** em onda `até merge`, MR `pronta` é `espera merge`; em `até mr-pronta` e `até plano`, é `pronta` (o merge não está autorizado ali).
- **"Esperam você"** conta pendências `aberta` (sem resposta). A **respondida sai** dessa contagem, mas **segura o `concluída`** até o coordenador resolver (P, decisão 2; R: "a respondida continua contando como aberta para encerrar a onda"). A tela mostra as duas coisas sem contradição: o selo some e o `concluída` só aparece quando não há pendência aberta nem respondida.
- **Estados do agente em português**, com o código do snapshot no `title` (P, decisão 3): `working` trabalhando, `idle` ocioso, `done` concluído, `blocked` bloqueado, `unknown` sem agente, `ausente` pane ausente, nulo "sem resposta".
- **Dado vencido nunca finge ser atual** (R): a regra de hoje (`central.Vencido`, 3 × o TTL) vale para o agente, o Taiga, a MR e a fonte, e a linha de situação avisa quando alguma fonte está vencida.

## 3. Marcação e acessibilidade (o que a implementação reproduz do protótipo)

- **Accordions são `<details>/<summary>`.** Funcionam sem JS, o teclado e o leitor de tela já os entendem, e o estado aberto é do navegador. O endereço com `#pend-…`, `#us-…` ou `#onda-…` abre a cadeia de ancestrais (a única necessidade de JS próprio, §4.3).
- **Aba ativa por `aria-current="page"`**, nunca por classe; o CSS desenha a partir do atributo.
- **Estado de selo nunca só por cor:** texto sempre, ícone quando cabe; `desconhecido` e `sem estado` em contorno tracejado. Ícones em SVG inline de um sprite (um `<svg>` com `<symbol>`), com traço único.
- **Confirmação da resposta** por região `role="status"` (§5.3), não por modal.
- **Movimento só para estado:** o ponto do agente `trabalhando` pulsa e o item recém-respondido pisca uma vez; ambos desligam em `prefers-reduced-motion`.
- **Alvos de toque ≥ 44 px** nos botões e nas abas; as abas rolam na horizontal no celular.
- **Títulos longos** truncam em duas linhas na barra fechada e aparecem inteiros quando a onda abre.

## 4. Build do frontend

### 4.1 Pilha e versões exatas

Versões **exatas**, sem `^` nem `~`, travadas por `package-lock.json`:

| Pacote | Versão | Para quê |
|---|---|---|
| `tailwindcss` | `4.1.12` | utilitários |
| `@tailwindcss/cli` | `4.1.12` | compilar o CSS |
| `daisyui` | `5.0.46` | componentes, plugin `daisyui` e `daisyui/theme` |
| `htmx.org` | `2.0.6` | só o `dist/htmx.min.js` |
| `@fontsource/carlito` | `5.2.5` | Carlito 400 e 700, latin |
| `@fontsource/inter-tight` | `5.2.6` | Inter Tight 600 e 700, latin |

São as versões do protótipo (`@tailwindcss/browser@4.1.12`, `htmx.org@2.0.6`, `css/daisyui.css` idêntico ao `daisyui@5.0.46`). A skill `basis-web-frontend` fixa só as **fontes** (`tema-interno.md`); o `frontend-build.md` dela usa faixas (`^`), e aqui as versões são exatas de propósito. As seis existem no registro do npm. Subir versão é uma mudança de código com a regeneração do CSS (§4.4) no mesmo commit.

### 4.2 Estrutura

```text
internal/web/
  frontend/                 # só para quem regenera; NÃO vai para o binário
    package.json            # versões exatas
    package-lock.json
    input.css               # @import "tailwindcss" source(none); @plugin daisyui; tema basis-interno; @font-face
  estatico/                 # versionado e embutido por go:embed
    app.css                 # compilado e minificado
    htmx.min.js             # cópia de htmx.org@2.0.6/dist/htmx.min.js
    app.js                  # comportamento no navegador (§4.3)
    fontes/*.woff2          # as 4 fontes
    orq-icon-64.png         # cabeçalho e favicon (arte fornecida pela pessoa)
    orq-banner-light.png    # ver §10
  tmpl/*.html
scripts/build-frontend.sh   # o único ponto de regeneração
```

- **`//go:embed estatico`** (a **forma de diretório**, não `estatico/*`): a lista com `*` embute arquivos que começam com `.` ou `_` (`.DS_Store`, `_x`), a forma de diretório não. O teste (§8.1) lista o `embed.FS` e compara com uma **lista fechada** de arquivos; arquivo a mais ou a menos falha. **`go install` e `scripts/build-plugin.sh` seguem sem Node:** o `build-plugin.sh` só roda `go build` (R, "Plugin do Herdr") e passa a ter o CSS pronto no repositório. Node é dependência **só de quem edita o frontend**, e o `AGENTS.md` ganha essa linha.
- **O `input.css` usa `source(none)` com `@source "../tmpl/**/*.html"`.** O Tailwind trata como classe qualquer palavra do que varre, comentário inclusive; sem isso, classe citada em `docs/` ou em skill entraria no CSS (`tema-interno.md`). O `@source` aponta só para os modelos (e para o `app.js`, se usar classe).
- **Tema:** `@plugin "daisyui" { themes: false; }` e `@plugin "daisyui/theme"` com o `basis-interno` (valores no `DESIGN.md`), `default: true`. As sobrescritas do daisyUI que esmaecem texto vão em `@layer utilities` e **acompanham o seletor que o daisyUI 5.0.46 gera, não o de `tema-interno.md`** (S2): aquele arquivo traz o seletor da aba do 5.5.19 (`… [aria-current="true"], [aria-current="page"]`), e o 5.0.46 gera `.tab:not(:checked, label:has(:checked), :hover, .tab-active, [aria-selected="true"])` a 50%. **A tela não usa `.tab` do daisyUI** (as abas são `.abas-in a`, com `aria-current`), então a sobrescrita da aba **não entra** no `input.css`; se um modelo passar a usar `.tab`, o teste de contraste (§8.1) reprova até a sobrescrita, escrita para a versão travada, existir. Entram as de `.label`, `thead`/`tfoot`, `.stat-*` e `.menu-title` se o build as gerar (o teste diz), o botão sem variante, e duas medidas no protótipo: o `placeholder` (3,07:1 no daisyUI, vai a `#5B6B7A`, 5,48:1) e o contorno de `.radio`, `.select` e `.textarea` (`--input-color: #66768A`, 4,64:1; o do daisyUI dá 1,48:1).
- **Fontes servidas pelo binário, sem Google Fonts em produção** (CSP `font-src 'self'`). Os `.woff2` vêm do `@fontsource` (licença OFL; o texto da licença vai em `estatico/fontes/LICENSE-*.txt`). `font-display: swap`.
- **Imagens:** o ícone (64 px) e o banner (880×440) são a arte da pessoa, reduzidos; a procedência está no relatório da US #21 r1.

### 4.3 O JS próprio

O arquivo externo `estatico/app.js` abre os ancestrais da âncora, acompanha a faixa de abas e coordena envios, retenção de rascunhos e consultas. O servidor mantém os filtros, as contagens e o recorte autorizado. A atualização manual lê a página inteira porque a composição pode ter mudado. O ciclo de `/vivo` continua incremental.

#### Consultas manuais (orq #157)

Para ligar uma nova lista ou detalhe, use um link HTML comum com o endereço final no `href`. A delegação de clique em `consultas` reconhece os caminhos privados `/`, `/projeto/{slug}`, `/pendencias`, `/historico`, `/ondas`, `/onda/{id}` e `/p/{slug}/{ref}/{n ou spec}`, inclusive com filtros e paginação. Links para esses caminhos funcionam também quando inseridos depois da carga. O seletor `form[action="/ondas"]` reconhece o filtro GET por projeto e período da lista de ondas, inclusive em páginas sem a faixa de abas. Um destino novo exige incluir a rota em `rota`, nomear a ação em `rotulo` e servir o template privado completo com recorte, título, cabeçalho, abas e rodapé. Marque com `data-nativa` um link que precise carregar outro documento. Conta, downloads, links externos, âncoras locais e cliques modificados continuam nativos. Sem JS os links e o formulário GET de filtros seguem disponíveis.

Na integração com a #165, o link “Histórico de ondas” aponta para `/ondas` e o formulário GET envia `projeto`, `inicio` e `fim`. A lista e a paginação devem manter os parâmetros gerados pelo servidor. Exemplo de detalhe com retorno à segunda página da lista é `/onda/1?origem=ondas&projeto=catalogo&pagina_lista=2`. O parâmetro `pagina` pertence ao diário. O link de volta deve apontar para `/ondas?projeto=catalogo&pagina_lista=2`. Use links internos comuns, fora de `.detalhe`, sem `target`, `data-nativa` ou `download`. O teste `TestNavegadorListaDeOndas` simula a lista sem depender da branch da #165. Ao integrar, repetir o percurso com a lista real, conferir a volta pelo link e pelo navegador e regenerar os estáticos.

O GET de página usa `X-Orq-Pagina: 1` para receber 401 se faltar sessão. Um marcador derivado da conta e do papel permite detectar troca de contexto antes de aplicar o resultado. A autorização continua no servidor. O htmx processa o conteúdo e mantém os GETs de filtros e de corpo. Página e filtro disputam a mesma região, cada corpo tem a sua. Uma nova seleção invalida a anterior inclusive quando o transporte já entregou o corpo. Só a consulta vigente pode alterar DOM, endereço, foco e aviso. O histórico usa entradas do htmx sem cache de HTML e restauração pelo mesmo fluxo de leitura.

O estado ocupado começa ao enviar. O texto aparece após 200 ms. Escape ou Interromper libera a região e a espera tem limite de 20 s. Após uma falha ou interrupção da primeira carga, reabrir a pendência repete o GET mesmo que o aviso tenha sido dispensado. O status de página fica no fluxo abaixo das abas e anuncia a interrupção explícita. As atualizações na mesma vista reencontram o resumo pelo identificador da pendência, seção de mensagens ou evento. A renovação automática não envia o foco ao título se o evento desaparecer. Um envio em curso adia a substituição da vista. Também se preserva o formulário com erro de envio quando os valores não mudaram. Uma edição incompatível exige decisão explícita antes de descartá-la. O diário mantém a cadência de 30 s por temporizador enquanto montado e por meta refresh sem JS. Para verificar os fluxos com rede controlada, rode `TestNavegadorConsultas` com a tag `browser` e as variáveis de §8.1. Com `ORQ_CAPTURAS`, o teste grava capturas e `consultas.json` com tempos, destinos e estados da interface.

### 4.4 Como regenerar

```bash
scripts/build-frontend.sh                    # npm ci, compila, copia htmx e fontes para internal/web/estatico
git add -N internal/web/estatico && git diff --exit-code -- internal/web/estatico   # vazio se nada mudou
```

O script faz, nesta ordem, a partir da raiz do repositório (**S4: o comando precisa rodar de dentro de `frontend/`**, onde está o `node_modules`):

```bash
cd internal/web/frontend
npm ci --no-audit --no-fund                  # nunca `npm install`
npx --no-install tailwindcss -i input.css -o ../estatico/app.css --minify
cp node_modules/htmx.org/dist/htmx.min.js ../estatico/
cp node_modules/@fontsource/…/files/….woff2 ../estatico/fontes/   # as 4 fontes
```

- O `@tailwindcss/cli` instala o binário `tailwindcss`; o pacote `tailwindcss` v4 **não tem `bin`**, então um `npx tailwindcss` rodado **fora** de `frontend/` vai ao registro, não acha executável (`could not determine executable to run`) e, num terminal interativo, ofereceria instalar uma versão **não travada**. `--no-install` e o `cd` evitam as duas coisas.
- **Node 24 LTS**, de propósito (M10): é o que a máquina de desenvolvimento tem e o que o `frontend-build.md` da skill usa (`v24.14.0`). A versão fica em `frontend/.nvmrc` e o CI usa o mesmo arquivo. **O determinismo do build foi provado só no Node 24** (três builds, `rm -rf node_modules && npm ci`, cópia em outro diretório: mesmo hash); em outro Node não foi testado, por isso a versão é fixa. O `package-lock.json` traz as 12 entradas `@tailwindcss/oxide-*` e o `npm ci` roda em `ubuntu-latest`.
- Quem mexe em modelo ou `input.css` roda o script e commita o resultado.

### 4.5 Job de CI

Um job novo, `frontend`, ao lado do `unit` em `.github/workflows/ci.yml`:

1. `actions/setup-node` com a versão do `frontend/.nvmrc` e cache do `npm`;
2. `scripts/build-frontend.sh`;
3. **arquivo novo também conta (S5):** `git add -N internal/web/estatico` e `git diff --exit-code -- internal/web/estatico` (ou, equivalente, `test -z "$(git status --porcelain -- internal/web/estatico)"`). O `git diff` sozinho **não vê arquivo não rastreado**: uma fonte, uma licença ou um PNG gerados e esquecidos passariam no job e o `main` ficaria sem eles no binário (provado: `exit 0`). **Falha se o CSS, o `htmx.min.js`, as fontes ou qualquer arquivo de `estatico/` versionado não bate com o gerado**, com a mensagem "rode scripts/build-frontend.sh e commite internal/web/estatico";
4. **o teste de contraste do tema** (S3), `npm run contraste` em `frontend/`: compila o CSS **sem `--minify`** num diretório temporário (esse arquivo **não** é versionado nem embutido) e confere, com um porte do `ContrasteDoTemaTest.java` da skill, que nenhum texto ativo fica abaixo de 70% sem sobrescrita de mesmo seletor. O teste da skill lê o CSS **linha a linha**: no CSS minificado ele acha **zero** regras e passa vazio, e por isso roda sobre o não minificado. O teste tem o guarda de "achou regras" (falha se não encontra nenhuma) e se testa com CSS sintético, como o original.

O job `unit` **não instala Node**: se alguém depender dele, o `go test` quebra no CI, que é o que se quer provar. O `go test` confere só o que não precisa de Node (§8.1).

## 5. CSP, segurança e a resposta pela web

### 5.1 CSP

```text
default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self';
connect-src 'self'; form-action 'self' <origem do Keycloak>; base-uri 'none'; frame-ancestors 'none'
```

- **Login (US #56).** A origem do Keycloak entra no `form-action` porque o **Sair** e o formulário enviado com a sessão vencida terminam nele. Rotas novas: `GET /auth/entrar`, `GET /auth/callback`, `POST /auth/sair`, `GET /auth/saiu`, `GET /tokens`, `POST /tokens` e `POST /tokens/{id}/revogar`; na API, `POST /api/v1/auth/device`, `/api/v1/auth/token` e `/api/v1/auth/renovar`. O cabeçalho do proxy e o `--web-cabecalho` deixaram de existir.

- **Sem `unsafe-inline` e sem `unsafe-eval`.** Nenhum `<script>` e **nenhum atributo `style=""`** nas páginas (M4). O protótipo tem 10 `style=` na Central (25 nas páginas todas): a **barra de progresso** (`style="width:67%"`) e o **sprite de ícones** (`<svg style="position:absolute">`); os dois violam `style-src 'self'` (`style-src-attr`, com `console.error` por atributo, provado). Na implementação a barra vira o elemento nativo `<progress value max>` e o sprite vira `<svg class="sprite" …>` com a classe no `app.css`. O htmx em si não viola nada: com `includeIndicatorStyles:false` ele não injeta `<style>`, e as mutações dele são só de `class` e `disabled`.
- **O que o htmx 2.0.6 exige (H, lido no `htmx.js` e provado no Chromium):** o `eval` e o `new Function` (4 pontos) estão todos dentro de `maybeEval`, que respeita `htmx.config.allowEval`; com `false`, ele dispara `htmx:evalDisallowedError` e **não executa**. **Alcance exato (M5):** isso corta `hx-on:*` e `hx-vals="js:…"`. **Não corta o filtro de gatilho** (`every 30s [cond]`): com `allowEval:false` a condição vira **sempre verdadeira** (o pedido é feito, mais o evento de erro). A tela não usa nenhum dos três. `allowScriptTags:false` impede que um `<script>` de um fragmento seja executado (**M7**: não remove atributos de evento inline como `<img onerror>`; quem barra esses é a CSP, pelo `script-src` sem `unsafe-inline`; é defesa em profundidade, o fragmento já sai de `html/template`). `historyCacheSize:0` impede o htmx de guardar páginas, mas **o cache de histórico dele é `sessionStorage`, não `localStorage`** (M8); com 0 a chave de páginas nunca aparece, e só `htmx-current-path-for-history` (a URL) continua gravada.

  ```html
  <meta name="htmx-config" content='{"allowEval":false,"allowScriptTags":false,"includeIndicatorStyles":false,"historyCacheSize":0,"historyRestoreAsHxRequest":false,"attributesToSettle":["class","width","height"],"responseHandling":[{"code":"204","swap":false},{"code":"[23]..","swap":true},{"code":"[45]..","swap":true,"error":true}]}'>
  ```

  `selfRequestsOnly` já é o padrão. A meta não é script, então a CSP não a barra (provado). `historyRestoreAsHxRequest:false` é do **B3** (§2.2). `attributesToSettle` sem `style` (r2): o padrão do htmx (`class, style, width, height`) recopia, ao trocar elementos de mesmo `id`, o `style` do elemento antigo para o novo, e isso é `setAttribute('style')`, barrado pela CSP quando o navegador deixa um `style=""` num campo; a página nunca usa `style=`.
- **`error:true` tem custo (S6):** cada resposta 4xx/5xx gera **dois** `console.error` (o do navegador, "Failed to load resource", e o do htmx, "Response Status Error Code"). O teste de navegador (§8.1) aceita esses dois **só nos pedidos de erro que ele mesmo provoca**, por uma lista de permissões, e continua falhando em qualquer outra mensagem. A story 1 também põe `<link rel="icon" href="/estatico/orq-icon-64.png">` no `base`: sem ele, toda carga pede `/favicon.ico`, recebe 404 e gera um erro de console.
- Cabeçalhos que já existem seguem: `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`.
- **Cache, decidido (M3, M12):** páginas, fragmentos e `/vivo`: `Cache-Control: no-store`. Estáticos: **nunca `public`**. A web fica atrás de `basic_auth`, e `public` é o que autoriza um cache compartilhado a guardar resposta a pedido com `Authorization` (RFC 9111 §3.5); o dano seria nulo hoje (só CSS, fontes e htmx), mas não há razão para abrir a porta. Dois grupos: (a) `/estatico/app.css?v=<hash>`, `/estatico/htmx.min.js?v=<hash>` e `/estatico/app.js?v=<hash>` (o hash do conteúdo embutido, calculado na partida): `Cache-Control: private, max-age=31536000, immutable`; (b) fontes e imagens, que o Tailwind deixa **sem hash** dentro do `app.css` (`url(/estatico/fontes/….woff2)`): `Cache-Control: private, max-age=86400`. O custo é uma revalidação por dia; o ganho é não precisar reescrever as `url()` do CSS. Não testado em Caddy.

### 5.2 O que continua igual

- **`CrossOriginProtection`** em volta de tudo (R): `POST` de outra origem recusado (403). O `hx-post` do htmx é da mesma origem, então passa. Nada de token CSRF novo.
- **Quem responde:** o usuário da sessão criada pelo login no Keycloak (US #56, que substituiu o cabeçalho do proxy e o `local` desta spec). Sem sessão, página vai ao login (303) e fragmento, `/vivo` e `/corpo` recebem 401; `Host` conferido (421). Veja o README, "Login".
- **Escape:** tudo vem de `html/template`; o markdown do detalhe continua pelo goldmark **sem `WithUnsafe`** (HTML bruto escapado, só `http`, `https`, `mailto`, âncora e relativo viram link, imagem perde o endereço). **Texto de agente, título de onda e de US e resposta da pessoa nunca são `template.HTML`.** A vista não tem campo `template.HTML` além do detalhe renderizado.
- **Nada de pane no diário** (R, #16): a lista `camposDoDiario` e o `[pane]` dos textos seguem como estão. O diário novo reaproveita a função, não a reescreve.
- **Limites do POST:** corpo até 16 KiB (413), resposta até 8 KiB (413), controles recusados (400), `Content-Type` `application/x-www-form-urlencoded` (415). O `hx-post` envia exatamente isso.
- **Métodos recusados:** só `GET` e o `POST` de resposta (405 nos demais); `OPTIONS` e `HEAD` seguem o comportamento do `net/http`.
- **Log:** **padrão da rota e status** (`web <rota> <status>`, como `comLog` faz hoje; **sem o método**; o README descreve o mesmo, e a story 3 o corrige). As rotas novas entram com o padrão (`/p/{projeto}/{ref}/{n}/corpo`, `/vivo`), nunca com o caminho nem a query.

### 5.3 A resposta por `hx-post`

**Contrato do pedido (não muda):** `POST /p/{projeto}/{ref}/{n}/responder`, `application/x-www-form-urlencoded`, campos `opcao` (opcional, inteiro ≥ 1) e `texto`. O formulário do protótipo usa `comentario`; **na implementação o nome é `texto`**, o do contrato de hoje (`r.PostForm.Get("texto")`).

**O formulário** carrega `action` e `method="post"` (funciona sem JS) e `hx-post` para o mesmo endereço. **Todo elemento com `hx-get` ou `hx-post` declara o seu `hx-target` e o seu `hx-swap`** (M9): o `hx-swap` é **herdado** dos ancestrais, e um `<details hx-get=… hx-trigger="toggle once">` sem `hx-swap` sob um elemento com `hx-swap="none"` pede o corpo e **não o troca** (provado). O formulário declara `hx-target="closest .pend"` e `hx-swap="outerHTML"`. Marcas do protótipo que a implementação mantém: opção obrigatória quando há opções (`required` no rádio), comentário obrigatório quando não há. O formulário tem um espaço reservado `<div class="erro" role="alert"></div>` (vazio) para o erro (abaixo).

**A resposta do servidor (200, `HX-Request: true`):**
1. **na US** e **na aba Histórico**: o **item atualizado e fechado** é a resposta principal, que o `outerHTML` do `closest .pend` troca no lugar.
2. **na aba Atuais (redesenho A1, US #182):** a resposta principal é vazia (`Principal: false`) e o servidor devolve a **seção única `#pend-atuais-sec`** inteira por `hx-swap-oob="outerHTML"` a partir da leitura fresca de `PaginaPendenciasWeb` (englobando `#grupo-n-esp`, `#lista-esp` na ordem SQL `aberta_em DESC, id DESC`, `#vazio-esp` e `#pend-pager`), sem `HX-Retarget` nem `HX-Reswap` de conteúdo. Antes do swap OOB dessa seção, `app.js` (`htmx:oobBeforeSwap`) transplanta para o fragmento cada `<details>` vivo existente cujo `id`, `data-versao` e `data-estado` coincidam (preservando estado aberto, edição local e foco, sem veto de retenção nem duplicação); itens deslocados para outra página ou cuja versão mudou recebem o estado do servidor. Quando a URL/página efetiva muda (ex.: página 2 clampada para página 1), a resposta envia `HX-Replace-Url` com a URL canônica e `#vivo` por OOB.
3. **grupo vazio e paginador:** `#lista-esp` (Atuais, dentro de `#pend-atuais-sec`) e `#lista-hist` (Histórico) existem sempre; a frase "Nenhuma pendência…" (`#vazio-esp` / `#vazio-hist`) e o paginador `#pend-pager` acompanham a lista em cada aba.
4. **contagens por oob `true` com `id` estável:** a aba Pendências (`#aba-n-pendencias`, nunca alterando `Ondas`), o selo `esperam você` da barra da onda e o da linha da US, a linha de situação.
5. `<div id="aviso" role="status" hx-swap-oob="true">` com "Resposta enviada: TG-78 P1. O coordenador é avisado." (ou "Resposta parcial enviada…" para lote parcial).

**Composição da aba Pendências (S1, M1 — atualizado na US #182 R4).** O campo `<input type="hidden" id="comp" name="comp">` (dentro do `#pend-conteudo`) carrega `a:<atuais|historico>;p:<pagina>;i:<anchor:estado:versao,...>`, e o `hx-vals` estático do `#vivo` carrega o `v` (hash da aba, página, filtro, opções e abas com contador). O `#vivo` e o formulário declaram `hx-include="#comp"`, e o `app.js` (`htmx:configRequest` no `#vivo`) preenche o parâmetro `comp` a partir do **DOM real** (`composicaoPendenciasDoDom()`, lendo os `<details>` presentes na lista visível com `id`, `data-estado` e `data-versao` no mesmo formato de `Pendencias.Composicao()`). O POST atualiza `#comp` por OOB para compatibilidade com a fila de envios, enquanto o `/vivo` confere sempre o DOM real (detectando tanto itens residuais quanto mudanças externas de versão). `comp` inválido ou acima de 8 KiB é ignorado. Fora da aba Pendências, as contagens (aba, situação, onda, US) são as do servidor e idempotentes, também na troca de resposta.

**Envios serializados (M3 e S1, story 28).** Cada handler parte da composição que o POST trouxe e devolve `#comp` e os contadores por substituição integral. Dois envios em voo na mesma aba levariam o mesmo `comp`, e a última resposta apagaria a movimentação da outra (contador 4/2 com 3/3 linhas e um "A lista mudou" espúrio). Por isso o formulário declara `hx-sync="closest #principal:queue all"`: o `<main id="principal">` não é trocado por nenhuma resposta e é o ancestral comum de todos os formulários, e a estratégia `queue all` guarda **todos** os envios na ordem (`queue last`, `replace` e `drop` descartariam uma resposta da pessoa). O segundo POST só sai depois de a primeira resposta ser aplicada, e o htmx avalia o `hx-include="#comp"` quando o pedido sai da fila, então ele leva o `#comp` já atualizado. Na US dentro da Central não há `comp`, mas as contagens são do snapshot do servidor: com os dois pedidos em voo, a resposta tirada antes da outra gravação podia chegar por último e deixar "1 espera você" com tudo respondido (provado), então o mesmo `hx-sync` vale lá. Sem JS o formulário segue o POST comum. O custo é a latência: o segundo envio espera o primeiro.

**A fila não sobrevive à troca da página (S1).** A fila do htmx guarda funções presas ao **formulário** original, e o pedido que sai dela com o formulário já fora do `<body>` é descartado em silêncio (`issueAjaxRequest`: `!bodyContains(elt)`), junto com os que vêm depois. Filtrar (a cascata troca o `#pend-conteudo`) e o Voltar (o histórico troca o conteúdo) fariam isso. Escolhemos **não deixar a página trocar enquanto há envio em voo ou na fila**; o `app.js` guarda os **formulários** com envio aberto (entram no `submit`, saem no `htmx:afterRequest` do próprio formulário) e, enquanto o conjunto não está vazio:
- o `htmx:confirm` de um filtro (qualquer elemento dentro de `.filtros`) é cancelado e guardado; o último filtro escolhido sai quando a fila esvazia (o `<select>` já mostra a escolha, e o texto dos formulários ainda não enviados fica até lá);
- o `htmx:historyCacheMiss` (o Voltar, com `historyCacheSize` 0) é cancelado e o `XMLHttpRequest` do histórico, já montado pelo htmx, é enviado quando a fila esvazia;
- o `beforeunload` pede confirmação (sair de vez da página, por link ou recarga, também mataria a fila).

**A espera é dita (M2).** Enquanto um filtro ou o Voltar esperam, `#espera` (`role="status"`, `aria-live="polite"`, no topo do conteúdo de toda página) diz "Aguardando o envio das respostas…" e o `<main id="principal">` ganha `aria-busy="true"`; os dois saem quando a fila esvazia.

**Um envio por formulário (S2).** O `submit` é tratado em captura, antes do htmx: o segundo `submit` de um formulário com envio aberto é ignorado (`preventDefault` e `stopImmediatePropagation`), e o botão fica desabilitado enquanto espera. Sem isso o toque repetido entrava na fila do htmx, e o pedido repetido, com o formulário já trocado pela primeira resposta, era descartado antes do `htmx:confirm` e do `htmx:afterRequest`: o conjunto nunca esvaziava e os filtros e o Voltar ficavam presos para sempre. Como defesa a mais, o conjunto só conta formulário ainda no `<body>` (`isConnected`): um envio que o htmx abandona e que nunca dispara `afterRequest` não segura a página. Se a requisição falha (409, 413, rede), o `afterRequest` do formulário que continua na página o libera e destrava os campos.

**O que foi enviado é o que foi clicado (M2).** O `submit` guarda a opção marcada e o texto, o `htmx:configRequest` os põe no pedido quando ele sai da fila, e até a resposta o `<textarea>` fica `readonly` e as opções `disabled` (o valor vem do que foi guardado, então campo desabilitado não se perde). O `#comp` continua sendo lido tarde, quando o pedido sai (necessário para o M3).

Nenhum envio é cancelado por isso, então nenhuma resposta some. Foram recusados: tirar a serialização e conciliar no servidor (o POST calcula as contagens do estado gravado mais o `comp` do pedido) porque, com as respostas chegando fora de ordem, a última a chegar pode ser a calculada antes da outra gravação (o caso `concorrente na Central` com a resposta velha por último), e só um número de sequência no cliente resolveria; e um `hx-sync` compartilhado com os filtros, porque o Voltar não passa por ele. Prova: `testdata/composicao.mjs`, casos `concorrente`, `concorrente na Central`, `cascata`, `voltar`, `vivo no meio da fila`, `toque repetido`, `envio abandonado` e `campos fixados`, com a rota do Playwright segurando a primeira resposta.

**Envio que falha sem resposta HTTP (story 29).** Rede que cai (`htmx:sendError`), pedido abortado (`htmx:sendAbort`) e timeout (`htmx:timeout`) não trazem resposta, então o `HX-Retarget` do servidor não os alcança. O `app.js` escuta os três e escreve no `.erro` do **próprio formulário** (`role="alert"`) "Não foi possível confirmar o envio. Confira se a resposta já aparece como respondida antes de enviar de novo. O texto continua aqui.". O htmx dispara `htmx:afterRequest` antes dos três (e só então libera a fila), então o formulário já está solto (campos editáveis, botão ativo, `aria-busy` fora), o texto está onde a pessoa deixou, `#espera` e `aria-busy` do `#principal` saem quando o último envio acaba e o próximo da fila sai. **O texto não afirma que a resposta não saiu:** em timeout, aborto ou queda da conexão o servidor pode já ter gravado, e só a volta se perdeu. Um texto só para os três eventos, porque nenhum deles prova o que o servidor fez (nem o `sendError`, que também pode ocorrer depois do envio); distinguir não daria à pessoa informação a mais nem outra ação. Ela confere se a pendência já aparece como respondida e, se não, reenvia pelo mesmo botão; o `.erro` é limpo no `submit` seguinte. 4xx/5xx não passam por aqui (são `htmx:responseError`), então a mensagem do servidor nunca ganha um segundo aviso.

**Timeout de 20 s, só nos envios de resposta (story 29).** O formulário declara `hx-request='{"timeout":20000}'` (o `XMLHttpRequest.timeout`, que conta do envio até a resposta completa). O corpo do POST tem até 16 KiB e o servidor grava em uma transação curta de SQLite; 20 s cobre com folga uma rede móvel ruim e ainda deixa a pessoa de volta ao formulário em menos de meio minuto. Sem timeout o envio pendurado prendia a fila e os filtros para sempre, e a única saída era recarregar e perder o texto (`beforeunload`). **Não vale para `/vivo` nem para os filtros, de propósito:** (a) `htmx.config.timeout` na meta valeria para todos e mudaria o que a #24 e a #28 provaram; (b) o filtro tem `hx-sync="closest form:replace"`, então escolher de novo aborta o pendurado e a pessoa já tem a saída; (c) o `/vivo` não segura nada (`hx-swap="none"`, sem campo travado, repetido a cada 30 s) e a falha dele é benigna. Custo conhecido: o timeout não cancela o que o servidor já gravou. Se a resposta tinha sido gravada e só a volta se perdeu, o reenvio grava de novo (`pend.responder` duplicado, com a mesma resposta, até a pendência ser resolvida); por isso a mensagem manda verificar e reenviar, e não reenvia sozinha (reenvio automático está fora do escopo).

Prova: `testdata/rede.mjs`, casos `rede` (P1 retido, P2 e P3 na fila, a conexão cai em P2), `rede-primeiro` (cai em P1), `pendurado` (a resposta nunca chega; o teste troca o `hx-request` por 1,5 s, o resto é o caminho de produção), `pendurado com filtro` (a faixa `#espera` some com o timeout e o filtro passa) e `409 sem aviso duplicado`. Em todos: mensagem visível no `.erro`, nada preso, reenvio grava (nos casos em que o envio não tinha chegado ao servidor), recarregar não pede confirmação, console sem violação de CSP nem erro de htmx fora os do próprio evento provocado.

**O aviso "A lista mudou" não fica preso (M1, story 28).** Um `/vivo` no meio da fila vê a gravação que o `#comp` ainda não tem e avisa. Quando o ciclo seguinte encontra a composição igual, o `/vivo` devolve `#aviso-lista` vazio por oob, e o aviso sai. Se a lista continua diferente, o aviso fica.

**Por que `hx-swap-oob` e não evento:** o servidor sabe todas as contagens (ele tem o snapshot) e o navegador não precisa saber onde cada uma está; um evento (`HX-Trigger`) obrigaria o JS próprio a buscar os números. O servidor decide **quais** ids incluir pela aba, lida do `HX-Current-URL` (que o htmx envia sempre, provado), com a função `abaDe(url)` que reconhece `/central`, `/` (e, depois da story 3, só `/`), `/projeto/{slug}` e `/pendencias`.

**Erros (B2): o 4xx não pode substituir o formulário.** Com o `responseHandling` da §5.1 (`swap:true` para 4xx/5xx), a resposta de erro seria trocada **no alvo do pedido** (`closest .pend`, `outerHTML`): o `<p role="alert">` ocuparia o lugar do item, o formulário sumiria e **o texto digitado se perderia** (provado: `formExiste:false`, `texto:null`). A correção é feita **pela resposta**, que já sabe que é erro: todo 4xx/5xx de fragmento devolve os cabeçalhos

```text
HX-Retarget: find .erro
HX-Reswap: innerHTML
```

e o corpo `<p>…</p>` com a mensagem. O `.erro` (`role="alert"`) é o espaço reservado do formulário; o formulário e o texto ficam. **Os dois cabeçalhos juntos:** só o `HX-Retarget` não basta, porque o `outerHTML` herdado do formulário apagaria o espaço reservado na primeira falha (provado). O servidor tem **uma função só** (`erroFragmento(w, status, alvo)`) para isso, usada pelos handlers de fragmento. A alternativa, `target` e `swapOverride` na entrada do `responseHandling` da meta, **foi recusada**: `target` é relativo ao disparador e um 4xx do `hx-get` do `/corpo` (que não tem `.erro` por perto) daria `htmx:targetError` e deixaria o accordion em "carregando…" (provado). **O `/corpo` não manda `HX-Retarget` nem `HX-Reswap` (S8).** O pedido dele já declara `hx-target="find .pend-corpo"` e `hx-swap="innerHTML"` (§5.3, M9), e o `responseHandling` da §5.1 já manda trocar o 4xx/5xx: o erro entra no `.pend-corpo` e o `<summary>` fica. `HX-Retarget: this` seria o próprio `<details>`, e `innerHTML` apagaria **todos** os filhos dele, o `<summary>` e o `.pend-corpo` (provado: `temSummary: false`, `temPendCorpo: false`; o accordion fica sem título e sem lugar para recarregar o corpo). `HX-Retarget: find .pend-corpo` dá o mesmo resultado que não mandar nada, então é dispensado. Por isso `erroFragmento(w, status, alvo)` **com `alvo` vazio omite os dois cabeçalhos**, e o `/corpo` o chama com alvo vazio. O `/vivo` não precisa disso: o elemento dele tem `hx-swap="none"`, e erro dele não troca nada (§6). Efeito de `error:true`: dois `console.error` por 4xx (S6, §5.1).

Status devolvidos, como hoje: 400, 409 `pendencia_resolvida`, 413, 415, 503.

**Trocar a resposta** (R: "a resposta pode ser trocada até a pendência ser resolvida"): o botão do item respondido faz `hx-get` do `/corpo?trocar=1` (com `hx-target` e `hx-swap` próprios), que devolve o formulário com a resposta atual indicada; a nova resposta gera um `pend.responder` e zera o aviso ao coordenador, como hoje. **Trocar não muda as contagens** (já saiu do "esperam você").

**O que não muda:** `central.ResponderPendencia`, o evento `pend.responder` no diário, o aviso ao coordenador pelo `Avisador`, e a regra "worker e revisor nunca respondem".

## 6. Atualização automática de 30 s

- **Elemento dedicado, com `hx-swap="none"` (B1).** O disparo **não** vai no `<body>`:

  ```html
  <div id="vivo" hx-get="/vivo" hx-vals='{"v":"<hash>","o":"61,62","u":"us-nuvem-78,…","a":"aba-n-todos,…"}' hx-include=".us-corpo input[name=pi]" hx-trigger="every 30s, vivo-agora" hx-swap="none" hidden></div>
  ```

  Sem `hx-swap`, o htmx faz `innerHTML` no próprio alvo: um `/vivo` no `<body>`, cuja resposta só tem oob, **apagaria a página inteira no primeiro ciclo** (provado: `bodyChildren: 0`, `htmx:oobErrorNoTarget` nos ciclos seguintes; resposta vazia ou só espaço dá o mesmo). Com `hx-swap="none"` os oob são aplicados e `<details open>` e `<textarea>` sobrevivem (provado). **`hx-swap` é herdado (M9)**, e é por isso que o `none` fica num elemento **sem filhos** e nada na página depende dele: nenhum descendente herda. Todo outro `hx-get`/`hx-post` declara o próprio `hx-swap` (§5.3).
- **O que é consultado:** `GET /vivo?v=<hash>&o=<ondas>&u=<US>&a=<abas>&pi=<anchor:estado>…`, um por página aberta. Os quatro primeiros vêm do `hx-vals` **estático** do `#vivo` (JSON puro, sem `js:` e sem JS inline): o hash da lista e a **composição que a página renderizou** (ids das ondas na ordem, âncoras das US, ids das contagens de aba); o `pi` (repetido) vem do `hx-include` e diz, item a item, as pendências que a Central tem (`anchor:estado`, um `<input type="hidden" name="pi">` dentro de cada item da US). Valor fora da forma esperada é ignorado. O servidor só manda oob para esses ids, então uma página desatualizada nunca recebe alvo que não tem (`htmx:oobErrorNoTarget`). A resposta é só `hx-swap-oob`:
  - a linha de situação e as contagens das abas;
  - a lista "Idade dos dados";
  - **as barras das ondas e as linhas das US**, trocando **só o `<summary>`** de cada uma (`<summary id="onda-61-barra">`), **nunca o `<details>` da onda nem o da US**. Provado: o oob em `<summary>` troca só o `<summary>`, preserva o `open` e o `<textarea>` digitado dentro, também na US aninhada;
  - **o corpo de cada US que a página tem** (US #41): o status do Taiga (`dd#us-…-taiga`), as MRs (`div#us-…-mrs`), o "Nenhuma pendência." (`p#us-…-vazio`) e a lista de pendências (`div#us-…-pend`), esta por diferença contra o `pi` (item novo: `beforeend:#us-…-pend`; item que mudou de estado: o próprio `<details class="pend">` por oob; item que saiu: `hx-swap-oob="delete"`);
  - na aba Pendências, os contadores dos grupos;
  - o `#vivo` **não** é trocado: o `hx-vals` é estático (a composição que a página tem não muda até ela recarregar) e o temporizador do htmx segue no mesmo elemento;
- **O que nunca é trocado:** o `<details>` da onda e da US (e portanto se está aberto), o corpo de uma pendência, o formulário e o que foi digitado nele. **Mudança de 2026-11-08 (US #41):** a resposta do `/vivo` passa a trazer, para a pendência **nova** ou que **mudou de estado**, o item resumido (`<details class="pend">` com `<summary>`, o `.pend-corpo` de "Abra para ler…" e o `<input type="hidden" name="pi">`); nunca `<form>` nem `<textarea>`, nem o corpo carregado. A frase antiga ("nada com `<input>` ou `.pend-corpo`") valia enquanto o `/vivo` só trocava `<summary>`, e deixava o corpo da US velho: o título dizia "1 espera você" sobre uma lista vazia. **Teste:** um teste de `httptest` garante que a resposta sem mudança não traz `<details>`, `<input>` nem `.pend-corpo`, e que com mudança traz só o item que mudou (§8.1).
- **Item em edição é retido (US #41, r2 e r3).** Uma pendência com formulário **aberto**, ou com **texto digitado**, **não é trocada nem removida** pelo `/vivo`, mesmo que outra pessoa a responda ou o coordenador a resolva (fluxo comum). O `app.js` trata `htmx:oobBeforeSwap` no alvo `details.pend`: se `emEdicao`, cancela a troca (`shouldSwap = false`) e marca o item. **A marca é visível com o item fechado** (r3): um selo "mudou: respondida|resolvida" no `<summary>` e, no corpo, o aviso, com texto conforme o estado (respondida: o envio troca a resposta anterior; resolvida: já não aceita resposta, o envio dá 409 e o texto fica para copiar). Como o `pi` do item continua o velho, todo ciclo repete a mudança e ela é retida de novo; marca e aviso não se duplicam.
- **Saída de toda retenção.** Fechar o item **sem texto digitado** dispara um `/vivo` na hora (evento `vivo-agora` no `#vivo`) e a mudança entra; enviar a resposta troca o item pelo POST (item resolvido: 409, o texto fica). Fechado **com** texto digitado, o item segue retido, com o selo, e o texto não se perde. **A opção marcada (rádio) conta como edição só com o item aberto**: fechado, a escolha é refeita com um clique, e reter por ela não teria saída (o rádio não se desmarca ao fechar); o texto, ao contrário, se perde e por isso é protegido. Estados em que um item pode ficar retido: aberto com formulário; fechado com texto; os dois com a mudança respondida ou resolvida. Todos têm selo no `<summary>` e saída (apagar o texto e fechar, ou enviar).
- **"Nenhuma pendência." acompanha a lista (r3).** O retido ainda é item da lista: o `app.js` recalcula `hidden` de `p#us-…-vazio` ao fim de cada `/vivo` (`htmx:afterRequest` no `#vivo`; não por oob, que o htmx dispara O(n²) vezes), então o texto nunca aparece com item na lista, inclusive quando o servidor, que não conhece a retenção, o manda visível.
- **Contagem e lista enquanto há item retido.** "Contagem do título e lista sempre concordam" vale para tudo que a tela mostra como atual. O item retido é a **única** exceção, e é explícita: o título (e a situação, as abas) seguem a verdade do servidor, e o item retido ainda mostra o estado antigo **com o aviso de desatualizado dentro dele**; a divergência dura enquanto a pessoa edita. Decidido assim, e não retendo também a barra, porque a barra é o que diz à pessoa que há trabalho esperando, e atrasá-la esconderia o que mudou; o aviso no item explica a diferença. O teste de navegador (`retencao.mjs`) confere a concordância em todas as US e, nas com item marcado `data-desatualizada`, confere que o item tem o selo no `<summary>` e que "Nenhuma pendência." não aparece.
- **Aba Pendências:** o `/vivo` compara o `v` e o `comp` (os dois que a página mandou) com os do servidor; diferentes, não troca os contadores dos grupos e avisa; iguais, atualiza os contadores.
- **Mudança de composição (onda nova, onda encerrada, ordem por atenção que muda depois de uma resposta):** o hash do servidor (ids e ordem das ondas, US de cada uma e abas; **as pendências saíram do hash** em 2026-11-08, porque o `/vivo` as atualiza no lugar) difere do `v` da página. Aí o `/vivo` **não insere, remove nem reordena nada** e continua atualizando **no lugar** só os alvos que a página tem (barras das ondas e linhas das US de `o`/`u`, contagens de `a`, situação, idade dos dados), e acrescenta `<div id="aviso-lista" hx-swap-oob="true">A lista mudou. <a href="">Atualizar</a></div>`. A pessoa decide quando recarregar (aprovado em 2026-10-22; para a lista de pendências dentro de uma US essa decisão foi substituída em 2026-11-08, pela US #41: o item entra no lugar sem recarregar, sem mexer no que está em edição). **A tela nunca reordena sozinha embaixo da mão de quem está lendo, e nunca fica parada: o que está na página segue vivo.** Provado no navegador (`vivo.mjs`, `usvivo.mjs`, `retencao.mjs`): prioridade que muda após resposta, onda nova e onda encerrada (accordion aberto e texto digitado intactos, zero erro de console). `v` inválido/ausente vale como lista diferente; listas inválidas, como vazias.
- **Aba em segundo plano:** o navegador já reduz os temporizadores a cerca de 1 por minuto; a spec **não** usa filtro de gatilho de visibilidade, porque, com `allowEval:false`, a condição vira sempre verdadeira (§5.1).
- **Temporizador e benchmark (M17).** Como o `#vivo` não é trocado, o ciclo é de 30 s de relógio (o temporizador é rearmado após cada disparo; a spec não promete intervalo exato entre pedidos sob resposta lenta, fila ou redução de temporizadores pelo navegador). O `BenchmarkVivo` da story 2 mede a duração de **uma** resposta do `/vivo` (o `Snapshot` mais a renderização) e o tamanho dela, não ciclos por relógio de parede.
- **Custo no daemon:** o `/vivo` roda no processo do daemon (`orq daemon --web`) e custa **um `Snapshot`**: uma transação de leitura do SQLite (WAL) sobre o cache que o daemon já gravou, sem chamar Herdr, forja nem Taiga (S). Uma pessoa por máquina (P) e algumas abas abertas dão uma leitura a cada 30 s por aba. A story 2 mede o tempo do `Snapshot` com a Central do protótipo (9 ondas) num `BenchmarkVivo` e registra o número no relatório; se passar de 50 ms, o `/vivo` ganha um cache de 5 s por processo (a chave é a versão do banco). **Isso é uma proposta de limite, não uma medição.**
- **Diário e erros** não fazem `/vivo`; o diário de hoje recarrega por `<meta refresh>`, e o v2 o troca pelo `/vivo` da onda só se a story 4 provar que a lista de eventos cabe num oob; senão fica sem recarga automática e o README é atualizado.

## 7. Filtros em cascata (aba Pendências)

**Regra:** projeto → coordenador → onda, nessa ordem.

**Por usuário (US #57, só o Gerente).** Antes do projeto vem o filtro de **usuário** (o dono da onda, `?usuario=<sub>`), com os donos de onda aberta; usuário que não vale descarta todos os filtros, e o filtro pedido por Desenvolvedor sai sozinho (ele já só vê as próprias). Na aba **Todos** o mesmo filtro é uma fileira de links (`/?usuario=<sub>`), sem JS; o valor que não vale faz 303 para `/`, e o `/vivo` e a resposta por `hx-post` o leem do `HX-Current-URL`. Cada onda mostra o selo do dono, na Central e na página dela. As abas de projeto não têm o filtro.

- O filtro de **coordenador** lista só quem tem **onda com US do projeto escolhido**; sem projeto, todos os coordenadores com onda aberta.
- O filtro de **onda** lista só as **ondas desse coordenador com US desse projeto**; sem coordenador, as ondas do projeto; sem projeto, todas.
- **Trocar um filtro de cima limpa os de baixo.** Cada um começa em "todos". **Nenhuma combinação impossível pode ser montada** (P).
- **De onde saem as opções:** do **snapshot** (as ondas abertas e o projeto das US), e **não** das pendências, que é como a página de hoje faz. Assim uma onda sem pendência continua escolhível e dá a lista vazia, em vez de sumir do filtro. As opções são calculadas pela vista (`opcoesCascata(snap, filtro)`), uma função pura.
- **A URL guarda o filtro:** `/pendencias?projeto=nuvem&coord=cais&onda=65`, com `hx-push-url="true"` no formulário: o link é compartilhável, o botão Voltar funciona e a recarga mantém o filtro. Sem JS, o formulário é `method="get"` com um botão "Filtrar".
- **Validação no servidor:** o servidor recebe `projeto`, `coord` e `onda` como vieram. Percorre de cima para baixo; no primeiro valor que não existe naquela combinação, **descarta esse e os de baixo** e devolve o fragmento já normalizado, com `HX-Replace-Url` para a URL corrigida. Valor que nem é id (`onda=abc`) também é descartado, nunca é 400: o link velho de uma onda encerrada abre a lista sem o filtro. Quem monta a URL à mão não consegue uma combinação impossível: ela é normalizada.
- **O `hx-get` do formulário** manda os três campos (`hx-trigger="change"`, `hx-target="#pend-conteudo"`, `hx-swap="outerHTML"`), e o `id` dos `<select>` é estável para o htmx devolver o foco depois da troca (teclado). O fragmento devolvido traz os três filtros de novo (com as opções certas) e os dois grupos.
- **Atuais e Histórico (US #182):** `/pendencias` unifica as pendências em duas abas internas (`Atuais` como padrão, com apenas não respondidas em `aberta_em DESC, id DESC`, e `Histórico` em `?aba=historico` com todos os estados — abertas, respondidas e resolvidas — mais filtros Projeto e Onda só dígitos), paginadas de 20 em 20 no SQL. `/historico` responde redirect permanente `308` para `/pendencias?aba=historico`, e o menu superior (`nav.abas`) expõe `Ondas` (`/ondas`, sem badge) junto de `Pendências` num único `<li class="abas-fim">` (`flex-wrap: nowrap`), alinhado à direita no desktop (`>= 760px`) e em `position: static` no fluxo horizontal no mobile (`<= 759px`), evitando que contadores de 3 dígitos (`100+`) cubram a aba ativa em 360 px.

## 8. Testes

### 8.1 O que muda em `internal/web`

- **`central_test.go`, `central_regressao_test.go`, `situacao_vencida_test.go`, `web_test.go`:** hoje conferem HTML da Central (`/central`) e da lista de pendências (`/`). Passam a conferir as rotas novas, **na ordem das stories** (§2.2): `/central` é a Central nova a partir da story 2 e vira 308 na 3. Os **casos de regressão da #16 e #19 não saem**: cada um ganha o equivalente na vista nova (nada de pane no diário, `vencido`, `desconhecido` por extenso, "consulta extra falhou", escape de HTML hostil, métodos recusados, 401 sem cabeçalho, 421 por `Host`).
- **Vista pura (`vista_test.go`, novo):** alimenta `vistaCentral` e `opcoesCascata` com `central.Snapshot` montados à mão, **sem banco e sem `httptest`**. É o que mantém a regra da §2.1 verdadeira. Cobre: ordem por atenção, sinal de MR por limite da onda, "esperam você" sem a respondida, `concluída` com respondida aberta, onda em duas abas, projeto padrão diferente do projeto das US, todas as combinações da cascata (nenhuma impossível), título de 200 caracteres, texto com `<script>`.
- **`httptest`:** prova o que é de rede e de cabeçalho: a CSP exata (§5.1) em página, fragmento e estático; `/vivo` nunca com `<form>` nem `<textarea>`, e, sem mudança nas pendências, sem `<details>`, `<input>` nem `.pend-corpo` (com mudança, só o item resumido que mudou); `/vivo?v=` com hash velho traz o aviso de lista; `POST` com `HX-Request` devolve a resposta e os `hx-swap-oob` esperados (na US e no Histórico, o item; na aba Atuais, resposta principal vazia com OOB `outerHTML` da seção única `#pend-atuais-sec` + `#comp`/`#aba-n-pendencias`/`#aviso`, sem `HX-Retarget` nem `HX-Reswap`, e com `HX-Replace-Url` + `#vivo` OOB quando a página efetiva ajusta, §5.3), e **sem** `HX-Request` redireciona (303); **4xx de fragmento traz `HX-Retarget: find .erro` e `HX-Reswap: innerHTML`** (e o 4xx do `/corpo` **não traz nenhum dos dois cabeçalhos**: o teste confere a ausência de `HX-Retarget` e de `HX-Reswap`, e que o `<summary>` e o `.pend-corpo` continuam no navegador); **`/pendencias` com `HX-Request` devolve só o fragmento, mas com `HX-History-Restore-Request: true` devolve a página inteira, com ou sem `HX-Request` (B3)**; nenhum fragmento de pendência com `<details open>` (M6); o `Cache-Control` de cada grupo da §5.1 e nenhum `public`; `/central` dá 308 (só depois da story 3); `/historico` dá 308 para `/pendencias?aba=historico` (#182); `/?coord=…` dá 308 para `/pendencias` (story 3); `/estilo.css` dá 404; `/estatico/` não lista diretório nem sai do `embed`; `POST` em `/` é 405.
- **Estático (`estatico_test.go`):** **não depende de Node e não lê o CSS para medir contraste** (S3, §4.5). Confere: o `embed.FS` tem **exatamente a lista fechada** de arquivos (M11); o `app.css` embutido contém o tema `basis-interno` (`data-theme`) e as quatro `@font-face`; as quatro fontes existem; o hash da URL muda quando o arquivo muda. O **contraste** é do job `frontend` do CI (`npm run contraste`, sobre o CSS não minificado).
- **Navegador:** um teste opcional (`-tags=browser`, fora do `go test` padrão e do CI de PR) sobe o servidor em loopback, abre cada tela no Chromium e **falha em qualquer violação de CSP e em qualquer erro de console que não esteja numa lista de permissões** (S6): a lista admite só os dois `console.error` de cada 4xx que o próprio teste provoca ("Failed to load resource" e "Response Status Error Code") e nada mais; o `<link rel="icon">` evita o 404 de `/favicon.ico`. Cobre também o que só o navegador prova: o `/vivo` preserva `<details open>` e o texto digitado, o erro 4xx **não** remove o formulário nem o texto, e **Voltar depois de dois filtros mantém a página inteira** (B3). Rodar como parte da revisão das stories de tela; fora do CI obrigatório para não pôr navegador no job `unit`.
- **Concorrência e daemon:** o que sobe daemon continua parando-o no `t.Cleanup` e usando `ORQ_STATE_DIR` e `ORQ_TRABALHO_DIR` temporários (`AGENTS.md`).

### 8.2 Capturas como evidência

**Cada story de tela** (2, 3, 4, 5) anexa ao PR capturas em **390 px e 1440 px** (no celular, 2x), das telas que mexeu, **aberto e fechado**, mais os estados vazio e erro quando couberem. Regras: de `127.0.0.1`, com a animação desligada, a partir do topo do documento, cada arquivo aberto uma vez para conferir que mostra o que o nome diz. As capturas **não são versionadas** (ficam no PR e no relatório da rodada). O revisor independente da story abre as capturas e confere contra o protótipo aprovado.

## 9. Fora do escopo

- **Multi-máquina e multiusuário** (outro projeto, depois, inspirado no ai-memory). A tela mostra quem respondeu (`respondida_por`); conta e papéis vieram depois (US #56 e #57, README "Papéis"), e as máquinas são a US #58. A regra da §2.1 existe para esse projeto não precisar refazer a tela. (P, decisão 7: "a decidir".)
- **Notificação fora da página** (push, e-mail, mensagem). O aviso ao coordenador continua o do `Avisador`; o aviso à pessoa continua sendo a própria Central aberta.
- **Merge, mudança de status, encerramento de onda e despacho pela web.** Continuam com o coordenador e com a pessoa no chat.
- **Tema escuro.** A pessoa escolheu só o claro (R, `PRODUCT.md`).
- **JSON da web.** A web não serve JSON nem o `snapshot` (R); o htmx recebe HTML.
- **Caddy, relay e credencial** (R: operação fora do `orq`).

## 10. O banner

A arte do `orq-banner-light.png` é a refeita pela pessoa (880×440 depois da redução), com o fundo esfumado até **`#EDF1F5` (`base-200`)** nas bordas. Regra vigente:

- **O banner vai direto sobre a página, sem cartão**, na tela vazia ("nenhuma onda aberta") e nas páginas de erro (401, 404). O fundo cinza-frio da arte e o da página têm de ser o mesmo token.
- O cartão creme provisório (`#FEFAF2`) foi removido na story 5 (#26).
- O banner escuro (`orq-banner.png`) **não entra** (P, tema só claro).

## 11. Proposta de stories

Cada uma cabe numa rodada de executor e tem revisão independente. Títulos no infinitivo. **A proposta fica aqui; quem cria as stories no Taiga é o coordenador, depois da aprovação da pessoa.** A ordem respeita a regra da §2.2: **a cada merge a web continua com a lista de pendências funcionando** (S1).

**1. Montar o build do frontend e a base visual da web.** *(sem dependência; a primeira)*
- `internal/web/frontend/` (`package.json` com as versões da §4.1, `package-lock.json`, `.nvmrc` do Node 24, `input.css` com o tema `basis-interno`), `scripts/build-frontend.sh` (§4.4), `internal/web/estatico/` versionado e embutido por `//go:embed estatico` (§4.2); rota `/estatico/*` com os dois grupos de cache da §5.1; `/estilo.css` removido.
- CSP nova da §5.1 e `<meta name="htmx-config">` completa (inclui `historyRestoreAsHxRequest:false`), base (cabeçalho, abas, rodapé, `<link rel="icon">`, sprite com classe, sem `style=`) e as páginas atuais passando a usar o `app.css`. **As rotas não mudam nesta story.**
- Job `frontend` no CI com `git add -N` (§4.5) e o `npm run contraste`, linha do Node no `AGENTS.md`.
- **Aceite:** `go build` e `go install` sem Node; o job passa e **falha de propósito** em dois commits (um muda o `input.css` sem regenerar; outro acrescenta um arquivo novo em `estatico/` sem rastrear); a página carrega sob a CSP sem violação (teste de navegador); `go test -race ./...` verde; capturas 390/1440 do cabeçalho com abas.

**2. Mostrar a Central com abas, ondas e US em accordion, atualizando sozinha.** *(depende da 1)*
- `vistaCentral` pura, `Fonte`, a **Central nova em `/central`** (as abas: Todos → `/central`, projeto → `/projeto/{slug}`, Pendências → `/`, a lista atual), `/projeto/{slug}`, `/vivo` com o `#vivo` dedicado e `hx-swap="none"` (§6); barra da onda, linha da US, MRs, selos, linha de situação, idade das fontes e a nota da ordem por atenção; estados vazio e vencido. **`/` continua a lista atual.**
- **Itens abertos da revisão final do protótipo viram critério de aceite (M15):** (a) título de onda longo: decidir e registrar entre 3 linhas ou corte com o título inteiro ao abrir; (b) a coluna "limite · ordem" não quebra a 1440 px (`até mr-pronta · estrita` em uma linha); (c) o link "N pendências esperam você" da situação tem indício visual de link (sublinhado); (d) a faixa de abas no celular indica que rola (borda esmaecida) e rola a aba ativa para a vista; (e) a barra de progresso é `<progress>`, sem `style=`.
- **Aceite:** o que o protótipo mostra, com os dados do snapshot; `vista_test.go` sem banco; `/vivo` sem formulário e **sem apagar a página** (teste de navegador); hash de lista; `BenchmarkVivo` registrado (duração de uma resposta, não ciclos por relógio de parede, §6); os cinco itens acima; capturas 390/1440, aberto e fechado, da aba Todos, de um projeto (a onda com US de dois projetos aparece nas duas abas) e da onda de dados vencidos. Nada de pane na página. **A lista de pendências em `/` segue respondendo.**

**3. Responder as pendências no lugar, filtrar em cascata e trocar a página inicial.** *(depende da 2)*
- Aba `/pendencias` (Atuais e Histórico), `/p/…/corpo`, o `hx-post` com a resposta e os oob (§5.3), os erros por `HX-Retarget`/`HX-Reswap`, "trocar a resposta", a cascata e a URL com o filtro (§7), a pendência dentro da US e na aba (o mesmo `define`), o estado sem detalhe, `/p/…`, `/historico` como redirect `308` para `/pendencias?aba=historico`, a exceção do histórico (§2.2).
- **A troca de rotas acontece aqui, e só aqui (S1):** `/` passa a ser a Central, `/central` responde 308, `/?coord=&projeto=&onda=` responde 308 para `/pendencias`, a aba Pendências aponta para `/pendencias`.
- **README (M16):** atualizar a tabela de rotas, "Central pela web", o log (sem o método) e os avisos de mudança da §2.2. **O coordenador atualiza a skill `orquestrador` (`references/central.md`) depois do merge desta story.**
- **Aceite:** `POST` com `HX-Request` devolve o item e as contagens; sem `HX-Request` redireciona; 401 sem cabeçalho no socket Unix; 413, 415, 409 viram alerta **dentro do formulário, sem perder o texto** (teste de navegador); combinação impossível na URL é normalizada; o `/vivo` não toca o corpo aberto; **Voltar depois de dois filtros mantém a página inteira**; o item muda de grupo e o grupo vazio mostra a frase; capturas 390/1440 da cascata em uso e de uma pendência respondida (contagens atualizadas).

**4. Redesenhar o diário da onda e as páginas de erro.** *(depende da 1; pode andar junto da 2 ou da 3)*
- `/onda/{id}` em lista, com o paginador e a regra de nada de pane; vazio, 401 e 404 com o banner (§10); mensagens de erro do `falha` no visual novo.
- **Aceite:** os testes da #16 do diário passam sem mudar a lista `camposDoDiario`; 404 para onda inexistente e id mal formado; capturas 390/1440 do diário, do vazio e dos erros.

**5. Trocar o banner pela arte nova, sem o cartão creme.** *(depende da 4 e da arte da pessoa)*
- Substitui `orq-banner-light.png` pela arte nova, remove o cartão provisório, confere que o fundo da arte é o `base-200`. Atualiza o `DESIGN.md` e o `PRODUCT.md` (regra do banner: de "provisório" para "vigente").
- **Aceite:** capturas 390/1440 da tela vazia e do 404 sem emenda visível entre a arte e a página; o peso da imagem ≤ 400 KB.

**Ordem:** 1 → 2 → 3, com a 4 em paralelo à 2 ou à 3, e a 5 por último e só com a arte. **Revisão independente em todas.** A story 1 é a de maior risco (CSP e CI do frontend); se a revisão achar que o build não é determinístico entre máquinas, a 2 espera. **Ações fora do repositório, do coordenador:** atualizar a skill `orquestrador` depois da story 3; conferir a regra por caminho do Caddy para `/` e `/estilo.css`, se existir.

## 12. Pendências da revisão final do protótipo

O finish reviewer (duas rodadas) fechou o protótipo com `fix`. O que sobrou é pequeno e **virou critério de aceite da story 2** (M15, §11); a seção "Em aberto" do `DESIGN.md` tem a mesma lista:

- Títulos de onda longos ainda truncam na barra fechada (2 linhas a partir de 760 px, 3 no celular).
- A coluna "limite · ordem" quebra em duas linhas a 1440 px para `até mr-pronta · estrita`.
- O link "N pendências esperam você" da linha de situação não tem sublinhado nem outro indício de link.
- A faixa de abas no celular corta "Faturamento" sem indicar que rola.
- O `style="width:…"` da barra de progresso e o `style=` do sprite não valem sob a CSP (§5.1).
- Não se rodou o `concept-seed`: o brief traz `seed: none (unavailable)` por pedido do coordenador (estrutura fixada pela pessoa), e o reviewer anotou que a máquina consegue rodá-lo. É só nota.

## 13. Riscos e o que não foi verificado

A revisão independente (r1) **provou no Chromium 153 com o htmx 2.0.6** os pontos B1, B2, B3, S7 e M5 a M9, e a r3 os **reproduziu** nos scripts da revisão (`t1`, `t4`, `t8`, `t9`, `t10`). A r2 provou, com a meta e a CSP exatas desta spec (`r2-delta.mjs`, reexecutado na r4): **o `#vivo` rearmado por oob a cada ciclo** (os pedidos saem com `v=h0, h1, h2, h3`, um só `#vivo` no DOM, `<details open>` e texto digitado preservados; sem rearmar o `v` fica fixo), **um 503 num ciclo do `/vivo` sem efeito** (`hx-swap="none"`: nada é trocado, a página fica intacta e o poll continua), **a regra do histórico** (Voltar com a meta real e só com a defesa do servidor devolve a página inteira) e o erro do POST com os dois cabeçalhos. O erro do `/corpo` **sem** cabeçalho de retarget também foi provado (S8). O que continua sem prova:

- **O build Node em outro Node ou outro SO.** O determinismo foi provado no Node 24 (três builds, `rm -rf node_modules && npm ci`, outro diretório). Node 22 e macOS não foram testados; por isso a versão é fixa (§4.4).
- **Caddy:** cabeçalhos de cache e regra por caminho não foram lidos nem testados.
- **O custo do `/vivo`** não foi medido (§6).
- **Hospedagem do protótipo no Artifact** não foi testada nas telas; ela não afeta a implementação.

## 14. A spec na Central (US #60)

A página da spec e a spec dentro da pendência de validação (orq #60; desenho em `docs/specs/publicar-e-revisar-especificacoes/`). Esta seção só registra o que toca a web; o resto está no README ("Specs").

- **Fonte.** O servidor desenha a partir do cache do daemon (`Fonte.LerSpecCache`), nunca da forja nem do disco. Falha de leitura vira aviso sobre o último conteúdo guardado, com SHA e hora.
- **Rotas.** `GET /p/{projeto}/{ref}/spec` (a spec atual; `?aba=<arquivo>` escolhe a aba) e, na página da pendência `validacao`, o mesmo painel pelo SHA da pendência (`?aba=…#spec`). O padrão literal `spec` convive com `/p/{projeto}/{ref}/{n}` (o Go escolhe o mais específico).
- **Abas por link, sem script.** Cada aba é um `<a href="?aba=…">` e a página inteira é pedida de novo; o botão Voltar funciona sem o htmx. O htmx não entra: o arquivo é grande e a troca de aba é rara.
- **Links relativos.** `RenderizarSpec(src, LinksSpec{Base, Destino})` (`internal/web/render.go`) é a transformação compartilhada com a TG-61: link relativo normalizado que `Destino` aceita vira o endereço que ele devolver (aba aqui; âncora na página pública na TG-61), o resto vira texto. Esquema `http`, `https` e `mailto` e âncora da própria página ficam; HTML cru, `javascript:` e imagem seguem como no `RenderizarMarkdown`, que não muda.
- **CSP.** Não muda: nenhum `<script>` nem `style=` novo.
- **Layout.** A pendência `validacao` usa a largura toda e duas colunas (spec 3/5, opções 2/5) a partir de 1100 px; abaixo disso, empilhadas.

## 15. O link público da spec (US #61)

A página que o usuário final abre pelo link da spec (orq #61; desenho na Parte 3 de `docs/specs/publicar-e-revisar-especificacoes/README.md`). O uso, o código, os estados da faixa e a configuração do proxy estão no README ("Link público da spec"); aqui só o que toca a web.

- **Outro servidor, outro socket.** `web.Publico` (`internal/web/publico.go`) tem o próprio mux e o próprio `Handler`; ele não é uma rota do `Servidor` da Central. O daemon o abre com `--web-publico` e nunca no mesmo socket que `--web`. Rotas: `GET /s/{codigo}` e `GET /estatico/{caminho...}` (só `app.css`, `orq-icon-64.png` e as fontes `.woff2`; o resto dá o 404 único); o resto, de qualquer método, cai no `/` do mux e dá o mesmo 404 do código que não abre (`publico-404`, um corpo só).
- **Interface mínima.** O handler recebe `web.FontePublica`: `SpecPorHash(hash)` e `MarcarAcesso(hash)`. `central.SpecPublica` é tudo o que ele sabe (título, estado simplificado, versão e data da substituição, os arquivos do cache e a hora da leitura): não há campo para ref, projeto, SHA, MR, pasta registrada, pendência ou pane, então a página não tem como mostrá-los. Código com forma errada (`central.CodigoLinkValido`) é 404 sem consultar o banco.
- **Modelo e CSS.** `tmpl/publico.html` não usa o `topo` da Central (sem navegação, usuário, sprite nem script) e só referencia `/estatico/…` e âncoras da própria página; o `href` de conteúdo é o do autor da spec (links externos) ou âncora. `RenderizarSpec` é o da seção 14, com `Destino` apontando `#us-…`/`#epico-…` e, nesse caminho, imagem vira o texto alternativo (sem `<img src="">`).
- **Ordem e âncoras.** As seções seguem a ordem do cache (Spec, Plano, Decisões, os outros `.md` da pasta da US, README do épico, specs compartilhadas). `ancorasPublicas` dá `us-spec`, `us-plano`, `us-decisoes`, `us-extra-N`, `epico-readme` e `epico-compartilhada-N`: único por construção e sem nada do nome do arquivo.
- **Cabeçalhos.** Todas as respostas levam a CSP da Central, `Referrer-Policy: no-referrer`, `Cache-Control: no-store` e `X-Robots-Tag: noindex`. O log registra o padrão da rota (`/s/{codigo}`), nunca o caminho pedido.
- **Aviso de versão na Central.** A faixa de `/p/{projeto}/{ref}/spec` (e o painel da pendência `validacao`) mostra "Versão N — substituída em …" a partir da versão 2 (`SpecPainel.AvisoVersao`).

## 16. Máquinas (US #58)

- **Cabeçalho:** `Máquinas online/total` abre, por `<details>`, a lista com o estado de cada uma; ao Gerente, agrupada por usuário. O `/vivo` troca só `#maq-n` e `#maq-lista` por `hx-swap-oob`, sem fechar o painel. No estreito, o painel ocupa a largura do cabeçalho.
- **Onda:** a máquina aparece na barra da Central como marcador compacto (ícone, ponto e nome; `<máquina> · offline` por extenso quando está fora, com o motivo no `title`), porque a linha de situação já destaca a onda em máquina offline (US #137); o selo inteiro `<máquina> · online|offline` fica no diário, no corpo e na página da pendência. Offline, o agente, o Taiga, as MRs e a spec das US levam o selo `vencido`, qualquer que seja a idade do cache. O resumo do topo não conta pipeline nem MR dessas ondas: diz quantas ondas estão em máquina offline.
- **Link público:** com a máquina da onda offline, a faixa de `GET /s/<código>` leva o selo `vencido` (D20 do épico), sem nome de máquina.
- **Rotas:** `GET /maquinas` e `POST /maquinas/{id}/nome` (303 de volta; 409 nome em uso, 400 nome inválido, 403 Gerente em máquina alheia, 404 máquina alheia ao Desenvolvedor).
- Nome de máquina e de usuário podem aparecer; pane e workspace do Herdr, não.


## 17. Diário legível e operação de Máquinas, Tokens e Pendências (US #138)

- **Diário (`GET /onda/{id}`).** Cada evento tem título em português (`titulosDoDiario`, um por tipo de `camposDoDiario`; há teste), uma frase e dados curtos com rótulo (transição de status com papel, rodada e modelo; estado e pré-condição da MR; pendência aberta, respondida e resolvida; mensagem; onda criada, US adicionadas, encerramento; motivo da espera; limpeza), o texto longo como citação e a MR como link de referência curta (`repo#29`, `repo!32`). O tipo técnico e o JSON ficam num `<details class="d-bruto">` servido fechado ("Ver dados brutos"). O resumo e o bruto saem do mesmo mapa (`camposPermitidos` em `diario.go`): só os campos da lista do tipo, com o id de pane mascarado; tipo desconhecido mostra o próprio tipo e "detalhe omitido". Tipo novo entra em `camposDoDiario` e em `titulosDoDiario`.
- **Máquinas (`GET /maquinas`).** Cada máquina lista as ondas abertas que executam nela (as que quem pede enxerga), com link para o diário; sem nenhuma, diz isso. O renomear fica num `<details class="maq-renomear">` fechado, à direita, com Salvar e Cancelar. Offline por API desatualizada, a linha traz a orientação com o comando `orq upgrade` e o botão Copiar.
- **Copiar.** `{{template "copiar" "<id>"}}` (em `tokens.html`) entrega um botão `data-copiar="<id>"` com `hidden` e um `role="status"` ao lado. O `app.js` tira o `hidden` quando há `navigator.clipboard` (contexto seguro), copia o `textContent` do elemento de id dado e escreve "Copiado." ou o pedido de cópia à mão. Sem script inline; sem JavaScript o botão não aparece e o texto continua selecionável. Usos: o token recém-gerado em `/tokens` e o `orq upgrade` em `/maquinas`.
- **Cancelar a troca de resposta.** O formulário aberto por "Trocar a resposta" (no lugar, `?trocar=1`) ganha `Cancelar`: um `hx-get` do `/corpo` (com `hx-params="none"`) em `closest .pend-corpo`, que devolve a resposta atual sem recarregar. Herda o `hx-sync` do formulário, então não atropela um envio em voo. A página `/p/…` (sem htmx) não o mostra.
