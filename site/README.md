# Site GitHub Pages do `orq`

Este diretório contém o site estático de divulgação do **`orq`** (Apache 2.0), publicado via GitHub Actions em `https://basisti.github.io/orq/` (e compatível com domínio customizado por usar apenas caminhos relativos).

## Stack

- **HTML5 semântico + CSS3 responsivo + JS mínimo progressivo** (`index.html`, `styles.css`, `app.js`), sem geradores pesados nem dependência de Node/Ruby no workflow do GitHub Pages.
- **Paleta coerente com `DESIGN.md`** (`basis-interno`: navy `#071A2E`, primária `#0A2E5C`, superfície `#EDF1F5`, laranja `#F68B1F` reservado à marca e foco), com alternância opcional para tema escuro.
- **Diagramas em SVG inline** e assets estáticos em `site/assets/`.
- **`.nojekyll`** na raiz de `site/` para publicação direta sem processamento Jekyll.

## Preview local

A partir da raiz do repositório, sirva `site/` em loopback (`127.0.0.1`):

```bash
python3 -m http.server 8080 --bind 127.0.0.1 --directory site
```

Abra `http://127.0.0.1:8080/` no navegador. Pressione `Ctrl+C` para encerrar o servidor ao terminar.

## Validação automatizada (links, assets e subcaminho `/orq/`)

O mesmo script executado no workflow `.github/workflows/pages.yml` pode ser rodado localmente:

```bash
python3 scripts/validar-site.py
```

Ele verifica:

1. Estrutura HTML essencial (`lang`, `<title>`, viewport, landmarks, `alt` em imagens);
2. Links internos e assets relativos (recusando caminhos absolutos que quebrariam sob `/orq/`), existência dos arquivos e das âncoras `#id`;
3. Simulação HTTP real em `127.0.0.1` servindo `site/` sob o prefixo `/orq/` (verificando HTTP 200 para `/orq/` e todos os assets referenciados);
4. Ausência de URLs ou nomes de hosts internos privados no conteúdo publicado.

## Como habilitar GitHub Pages no repositório

O workflow [`.github/workflows/pages.yml`](../.github/workflows/pages.yml) possui os seguintes gatilhos:

- **`pull_request` (com filtro de caminhos):** executa apenas o job `validate` quando o PR altera arquivos em `site/**`, `scripts/validar-site.py` ou `.github/workflows/pages.yml` (o job `deploy` é ignorado em PRs);
- **`push` na branch `main` (com o mesmo filtro de caminhos):** executa `validate` e, em seguida, publica automaticamente no GitHub Pages via job `deploy`;
- **`workflow_dispatch`:** permite disparar `validate` e `deploy` manualmente em **Actions → pages → Run workflow**, mesmo sem alteração nesses caminhos.

Para ativar a publicação nas configurações do repositório `BasisTI/orq`:

1. Acesse **Settings → Pages** no repositório `BasisTI/orq`;
2. Em **Build and deployment → Source**, selecione **GitHub Actions**;
3. Faça merge para `main` (ou dispare o workflow **pages** manualmente em **Actions → pages → Run workflow**);
4. Ao concluir o job `deploy`, o site ficará disponível em `https://basisti.github.io/orq/`.
