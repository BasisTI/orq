// Teste de navegador da experiência no celular (US #136; go test -tags=browser). Em 390×844 confere o
// cabeçalho em uma linha com o menu da conta, a aba Pendências sempre à vista, os alvos de toque de
// 44 px, a idade da pendência, a barra da US e as abas e os blocos largos da spec; em 1280 confere que
// o cabeçalho do desktop segue em linha, sem o menu.
// Uso: node celular.mjs <base-url> <caminho-da-spec>; env: ORQ_PLAYWRIGHT, ORQ_CHROMIUM, ORQ_CAPTURAS.
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync } from 'node:fs';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, caminhoSpec] = process.argv.slice(2);
const capturas = process.env.ORQ_CAPTURAS;
if (capturas) mkdirSync(capturas, { recursive: true });
const problemas = [];
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

async function abrir(ctx, caminho, nome) {
  const pagina = await ctx.newPage();
  const falha = (m) => problemas.push(`${caminho}@${nome}: ${m}`);
  pagina.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') falha(`console.${m.type()}: ${m.text()}`); });
  pagina.on('pageerror', (e) => falha(`pageerror: ${e.message}`));
  await pagina.addInitScript(() => {
    window.__csp = [];
    document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
  });
  const resp = await pagina.goto(base + caminho, { waitUntil: 'networkidle' });
  if (resp.status() !== 200) falha(`status ${resp.status()}`);
  await pagina.evaluate(() => document.fonts.ready);
  return { pagina, falha };
}

// O que vale em toda página no celular: uma linha de cabeçalho, Pendências à vista, alvos de 44 px,
// nada de style=, de CSP violada nem de rolagem horizontal da página.
async function comum(pagina, falha) {
  const m = await pagina.evaluate(() => {
    const visivel = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden'; };
    const cab = document.querySelector('.cab-in').getBoundingClientRect();
    const pend = document.querySelector('.abas-fim a[href="/pendencias"]');
    const ondas = document.querySelector('.abas-fim a[href="/ondas"]');
    const n = document.querySelector('#aba-n-pendencias');
    const rP = pend?.getBoundingClientRect(), rO = ondas?.getBoundingClientRect(), rN = n?.getBoundingClientRect();
    const alvos = [...document.querySelectorAll('.btn, .input, .select, .abas-in a, .pend-abas a, .spec-abas a, .spec-mr, .pend-onda, .cab-conta-sum, .cab-maq-alerta, .voltar a')].filter(visivel);
    return {
      cab: cab.height,
      largura: document.documentElement.clientWidth,
      rola: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      pend: rP ? { esq: rP.left, dir: rP.right } : null,
      ondas: rO ? { esq: rO.left, dir: rO.right } : null,
      contador: rN ? { esq: rN.left, dir: rN.right, larg: rN.width } : null,
      baixos: alvos.filter((e) => e.getBoundingClientRect().height < 44).map((e) => `${e.className || e.tagName} (${Math.round(e.getBoundingClientRect().height)}px)`),
      alvos: alvos.length,
      comStyle: document.querySelectorAll('[style]').length,
      csp: window.__csp,
    };
  });
  if (m.cab > 60) falha(`cabeçalho com ${m.cab}px: mais de uma linha (3.5rem)`);
  if (m.rola > 0) falha(`rolagem horizontal da página: ${m.rola}px`);
  if (m.pend && (m.pend.esq < 0 || m.pend.dir > m.largura + 1)) falha(`aba Pendências fora da vista: ${JSON.stringify(m.pend)}`);
  if (m.ondas && (m.ondas.esq < 0 || m.ondas.dir > m.largura + 1)) falha(`aba Ondas fora da vista: ${JSON.stringify(m.ondas)}`);
  if (m.ondas && m.pend && m.ondas.dir > m.pend.esq + 0.5) falha(`abas Ondas e Pendências se sobrepõem: ${JSON.stringify({ ondas: m.ondas, pend: m.pend })}`);
  if (m.pend && (!m.contador || m.contador.larg === 0 || m.contador.dir > m.largura + 1)) falha(`contador de Pendências fora da vista: ${JSON.stringify(m.contador)}`);
  if (m.baixos.length) falha(`alvo de toque menor que 44px: ${m.baixos.join('; ')}`);
  if (m.comStyle) falha(`${m.comStyle} elemento(s) com style=`);
  if (m.csp.length) falha(`violação de CSP: ${m.csp.join('; ')}`);
  return m;
}

// A primeira linha da barra de cada pendência à vista: chave, tipo e idade não se tocam nem saem da
// barra; a idade fica à direita do tipo ou, sem espaço, desce inteira para a linha de baixo.
async function barrasDePendencia(pagina, falha, onde) {
  const ps = await pagina.evaluate(() => [...document.querySelectorAll('details.pend > summary')].filter((s) => s.checkVisibility()).map((s) => {
    const cx = (sel) => { const r = s.querySelector(sel).getBoundingClientRect(); return { e: r.left, d: r.right, t: r.top, b: r.bottom, l: r.width }; };
    const c = cx('.pend-chave'), t = cx('.selo-tipo'), i = cx('.pend-idade'), r = s.getBoundingClientRect();
    const toca = (a, b) => a.e < b.d - 0.5 && b.e < a.d - 0.5 && a.t < b.b - 0.5 && b.t < a.b - 0.5;
    return {
      chave: s.querySelector('.pend-chave').textContent.trim(), tipo: s.querySelector('.selo-tipo').textContent.trim(), idade: s.querySelector('.pend-idade').textContent.trim(),
      larg: i.l, sobre: toca(c, t) || toca(t, i) || toca(c, i), fora: [c, t, i].some((x) => x.d > r.right + 0.5 || x.e < r.left - 0.5) || s.scrollWidth > s.clientWidth + 1,
      mesmaLinha: Math.abs((i.t + i.b) / 2 - (t.t + t.b) / 2) < 8, depois: i.e >= t.d - 0.5, abaixo: i.t >= t.b - 0.5,
    };
  }));
  if (!ps.length) falha(`${onde}: nenhuma pendência à vista`);
  for (const p of ps) {
    const quem = `${onde}: ${p.chave} · ${p.tipo} · ${p.idade}`;
    if (!p.larg || !p.idade) falha(`${quem}: idade da pendência não aparece`);
    if (p.sobre) falha(`${quem}: chave, tipo e idade se sobrepõem`);
    if (p.fora) falha(`${quem}: conteúdo para fora da barra`);
    if (!(p.mesmaLinha && p.depois) && !p.abaixo) falha(`${quem}: idade fora da primeira linha e sem descer para a de baixo`);
  }
  return ps;
}

// A US de chave longa (TG-1234#P12, autorizacao, "há 59 min") aberta dentro da onda: o caso mais apertado.
async function pendenciasNaUSAberta(ctx, nome) {
  const { pagina, falha } = await abrir(ctx, '/', nome);
  await pagina.evaluate(() => {
    for (const u of document.querySelectorAll('details.us')) {
      if (!u.querySelector('.us-id')?.textContent.includes('1234')) continue;
      u.closest('details.onda').open = true;
      u.open = true;
    }
  });
  const ps = await barrasDePendencia(pagina, falha, 'US aberta');
  if (!ps.some((p) => p.chave.endsWith('1234#P12') && p.idade === 'há 59 min')) falha(`US aberta: sem a pendência TG-1234#P12 de "há 59 min": ${JSON.stringify(ps.map((p) => [p.chave, p.idade]))}`);
  const rola = await pagina.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  if (rola > 0) falha(`US aberta: rolagem horizontal da página: ${rola}px`);
  if (capturas) await pagina.locator('details.us[open]').first().screenshot({ path: join(capturas, `celular-us-aberta-${nome}.png`) });
  await pagina.close();
}

// ---- 360×844: o Android estreito, só para a barra da pendência
{
  const ctx = await navegador.newContext({ viewport: { width: 360, height: 844 }, deviceScaleFactor: 2, reducedMotion: 'reduce', hasTouch: true, isMobile: true });
  await pendenciasNaUSAberta(ctx, '360');
  const { pagina, falha } = await abrir(ctx, '/pendencias', '360');
  await comum(pagina, falha);
  await barrasDePendencia(pagina, falha, 'lista');
  if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-pendencias-360.png'), fullPage: true });
  await pagina.close();
  await ctx.close();
}

// ---- 390×844
{
  const ctx = await navegador.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, reducedMotion: 'reduce', hasTouch: true, isMobile: true });

  // Central: cabeçalho, menu da conta, faixa de abas e barra da US.
  {
    const { pagina, falha } = await abrir(ctx, '/', '390');
    const m = await comum(pagina, falha);
    if (!m.pend) falha('sem a aba Pendências');
    const antes = await pagina.evaluate(() => {
      // checkVisibility: o conteúdo de um <details> fechado tem caixa, mas não é desenhado.
      const v = (s) => { const e = document.querySelector(s); return e ? e.checkVisibility({ contentVisibilityAuto: true, visibilityProperty: true }) : null; };
      const fim = document.querySelector('.abas-fim'), faixa = document.querySelector('.abas-in');
      return {
        menu: v('.cab-conta-sum'), sair: v('.cab-sair .btn'), tokens: v('a.cab-link[href="/tokens"]'), alerta: v('.cab-maq-alerta'), sub: v('.marca-sub'),
        presa: getComputedStyle(fim).position, rola: faixa.scrollWidth > faixa.clientWidth + 1, dir: faixa.hasAttribute('data-dir'),
        indica: getComputedStyle(fim, '::before').backgroundImage,
      };
    });
    if (!antes.menu) falha('sem o menu da conta no cabeçalho');
    if (antes.sair || antes.tokens) falha('ações da conta à mostra com o menu fechado');
    if (!antes.alerta) falha('máquina offline e o indicador compacto não aparece');
    if (antes.presa !== 'sticky') falha(`aba Pendências não fica presa (position: ${antes.presa})`);
    if (!antes.rola) falha('a faixa de abas deveria rolar com 8 projetos em 390 px');
    if (antes.rola && (!antes.dir || !antes.indica.includes('gradient'))) falha('a faixa rola e a aba Pendências não indica o que há atrás dela');
    if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-central-390.png'), fullPage: true });

    await pagina.locator('.cab-conta-sum').click();
    const itens = await pagina.evaluate(() => [...document.querySelectorAll('.cab-conta-painel > *, .cab-conta-painel .cab-sair .btn')].filter((e) => e.checkVisibility() && !e.matches('form')).map((e) => {
      const r = e.getBoundingClientRect(), cs = getComputedStyle(e);
      return { texto: e.textContent.trim(), alt: r.height, esq: r.left, dir: r.right, cor: cs.color, fundo: cs.backgroundColor };
    }));
    const textos = itens.map((i) => i.texto);
    for (const quer of ['Máquinas', 'Tokens de máquina', 'Sair']) if (!textos.includes(quer)) falha(`menu da conta sem "${quer}": ${JSON.stringify(textos)}`);
    for (const i of itens) {
      if (i.alt < 44) falha(`item do menu "${i.texto}" com ${Math.round(i.alt)}px`);
      if (i.esq < 0 || i.dir > 391) falha(`item do menu "${i.texto}" fora da tela`);
      if (i.cor === 'rgb(255, 255, 255)' && i.fundo === 'rgb(255, 255, 255)') falha(`item do menu "${i.texto}" branco sobre branco`);
    }
    if ((await pagina.evaluate(() => document.querySelector('.cab-in').getBoundingClientRect().height)) > 60) falha('o menu aberto aumenta o cabeçalho');
    if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-menu-390.png') });
    await pagina.locator('.cab-conta-sum').click();

    // A aba ativa de um projeto do fim da lista não fica atrás da aba Pendências presa.
    await pagina.evaluate(() => { const o = document.querySelector('details.onda'); if (o) o.open = true; });
    const us = await pagina.evaluate(() => [...document.querySelectorAll('.us-sum')].filter((b) => b.getBoundingClientRect().width > 0).map((b) => {
      const t = b.querySelector('.us-titulo').getBoundingClientRect(), c = b.querySelector('.conta-wrap').getBoundingClientRect(), s = b.getBoundingClientRect();
      return { id: b.id, livre: s.right - t.right, contaAbaixo: c.width === 0 || c.top >= t.bottom - 1, fora: c.right > s.right + 1 };
    }));
    if (!us.length) falha('nenhuma barra de US na onda aberta');
    for (const u of us) {
      if (u.livre > 24) falha(`${u.id}: título da US não ocupa a largura (sobram ${Math.round(u.livre)}px à direita)`);
      if (!u.contaAbaixo) falha(`${u.id}: o selo "espera você" divide a linha com o título`);
      if (u.fora) falha(`${u.id}: selo "espera você" fora da barra`);
    }
    if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-onda-aberta-390.png'), fullPage: true });
    await pagina.close();
  }
  {
    const { pagina, falha } = await abrir(ctx, '/projeto/trabalhe-conosco', '390');
    await comum(pagina, falha);
    const a = await pagina.evaluate(() => {
      const at = document.querySelector('.abas-in a[aria-current="page"]').getBoundingClientRect(), fim = document.querySelector('.abas-fim').getBoundingClientRect();
      return { dir: at.right, esq: at.left, fim: fim.left };
    });
    if (a.esq < -1 || a.dir > a.fim + 1) falha(`aba ativa escondida atrás da aba Pendências: ${JSON.stringify(a)}`);
    if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-projeto-390.png'), clip: { x: 0, y: 0, width: 390, height: 160 } });
    await pagina.close();
  }

  // Pendências: a idade na primeira linha, à direita do tipo.
  {
    const { pagina, falha } = await abrir(ctx, '/pendencias', '390');
    await comum(pagina, falha);
    const ps = await barrasDePendencia(pagina, falha, 'lista');
    // Com espaço (chave curta, "agora"), a idade fica mesmo na primeira linha.
    for (const p of ps.filter((x) => x.chave.endsWith('107#P1'))) if (!p.mesmaLinha) falha(`lista: ${p.chave}: a idade "${p.idade}" cabia na primeira linha e desceu`);
    // A aba Pendências ativa já está presa à vista: a faixa não rola sozinha e Todos segue à esquerda.
    const f = await pagina.evaluate(() => {
      const faixa = document.querySelector('.abas-in'), todos = faixa.querySelector('li:first-child a').getBoundingClientRect();
      return { rola: faixa.scrollWidth > faixa.clientWidth + 1, scrollLeft: faixa.scrollLeft, esq: faixa.hasAttribute('data-esq'), todosEsq: todos.left, todosDir: todos.right, ativa: faixa.querySelector('a[aria-current="page"]').textContent.trim() };
    });
    if (!f.rola || !f.ativa.startsWith('Pendências')) falha(`cenário errado para a faixa em /pendencias: ${JSON.stringify(f)}`);
    if (f.scrollLeft !== 0 || f.esq) falha(`a faixa de abas rolou sozinha em /pendencias: ${JSON.stringify(f)}`);
    if (f.todosEsq < 0 || f.todosDir > 390) falha(`aba Todos fora da vista em /pendencias: ${JSON.stringify(f)}`);
    if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-pendencias-390.png'), fullPage: true });
    await pagina.close();
  }

  await pendenciasNaUSAberta(ctx, '390');

  // Máquinas, tokens, ondas e histórico de pendências: os alvos de toque e o cabeçalho.
  for (const caminho of ['/maquinas', '/tokens', '/ondas', '/pendencias?aba=historico']) {
    const { pagina, falha } = await abrir(ctx, caminho, '390');
    await comum(pagina, falha);
    if (capturas) await pagina.screenshot({ path: join(capturas, `celular${caminho.replace(/[/?=]/g, '-')}-390.png`), fullPage: true });
    await pagina.close();
  }

  // Spec: abas em uma linha que rola, com a ativa à vista e sublinhada sobre o filete; tabela e bloco largos indicam a rolagem.
  for (const aba of ['', '?aba=epico%3Aref.md']) {
    const { pagina, falha } = await abrir(ctx, caminhoSpec + aba, '390');
    await comum(pagina, falha);
    const s = await pagina.evaluate(() => {
      const ul = document.querySelector('.spec-abas ul'), lis = [...ul.querySelectorAll('li')];
      const at = ul.querySelector('a[aria-current="page"]').getBoundingClientRect(), r = ul.getBoundingClientRect();
      const mr = document.querySelector('.spec-mr');
      const largos = [...document.querySelectorAll('.detalhe pre, .detalhe table')].map((e) => ({ tag: e.tagName, rola: e.scrollWidth > e.clientWidth + 1, fundo: getComputedStyle(e).backgroundImage, anexo: getComputedStyle(e).backgroundAttachment, cabe: e.getBoundingClientRect().right <= document.documentElement.clientWidth }));
      return {
        linhas: new Set(lis.map((l) => Math.round(l.getBoundingClientRect().top))).size, rola: ul.scrollWidth > ul.clientWidth + 1,
        marcas: ul.hasAttribute('data-dir') || ul.hasAttribute('data-esq'), mascara: getComputedStyle(ul).maskImage,
        ativaNaVista: at.left >= r.left - 1 && at.right <= r.right + 1, ativaNoFilete: Math.abs(at.bottom - (r.bottom - 1)) <= 2 || Math.abs(at.bottom - r.bottom) <= 2, largos, mr: mr ? mr.getBoundingClientRect().height : null,
      };
    });
    if (s.mr === null || s.mr < 44) falha(`link "MR da spec" com ${s.mr}px de altura`);
    if (s.linhas !== 1) falha(`abas da spec em ${s.linhas} linhas`);
    if (!s.rola) falha('as abas da spec deveriam rolar em 390 px com cinco arquivos');
    if (s.rola && (!s.marcas || s.mascara === 'none')) falha('as abas da spec rolam e não indicam');
    if (!s.ativaNaVista) falha('aba ativa da spec fora da vista');
    if (!s.ativaNoFilete) falha('sublinhado da aba ativa da spec desconectado do filete');
    if (aba === '') {
      if (s.largos.filter((l) => l.rola).length < 2) falha(`esperava tabela e bloco de código largos: ${JSON.stringify(s.largos.map((l) => [l.tag, l.rola]))}`);
      for (const l of s.largos) {
        if (!l.cabe) falha(`${l.tag} largo para fora da página`);
        if (l.rola && (!l.fundo.includes('gradient') || !l.anexo.includes('local'))) falha(`${l.tag} rola na horizontal e não indica`);
      }
    }
    if (capturas) await pagina.screenshot({ path: join(capturas, `celular-spec${aba ? '-ultima-aba' : ''}-390.png`), fullPage: true });
    await pagina.close();
  }
  await ctx.close();
}

// ---- 1280: o cabeçalho do desktop segue em linha
{
  const ctx = await navegador.newContext({ viewport: { width: 1280, height: 900 }, reducedMotion: 'reduce' });
  const { pagina, falha } = await abrir(ctx, '/', '1280');
  const d = await pagina.evaluate(() => {
    const r = (s) => { const e = document.querySelector(s); if (!e) return null; const b = e.getBoundingClientRect(); return e.checkVisibility({ contentVisibilityAuto: true, visibilityProperty: true }) && b.width > 0 && b.height > 0 ? { esq: Math.round(b.left), dir: Math.round(b.right), topo: Math.round(b.top), alt: Math.round(b.height) } : null; };
    const cab = document.querySelector('.cab-in').getBoundingClientRect();
    return {
      cab: cab.height, dirCab: Math.round(cab.right), menu: r('.cab-conta-sum'), alerta: r('.cab-maq-alerta'), linkMaq: r('.cab-maq-link'),
      usuario: r('.cab-conta-painel .cab-user'), maquinas: r('.cab-maquinas > summary'), tokens: r('a.cab-link[href="/tokens"]'), sair: r('.cab-sair .btn'),
      corSair: getComputedStyle(document.querySelector('.cab-sair .btn')).color, fundoSair: getComputedStyle(document.querySelector('.cab-sair .btn')).backgroundColor,
      fim: getComputedStyle(document.querySelector('.abas-fim')).position, rola: document.querySelector('.abas-in').scrollWidth > document.querySelector('.abas-in').clientWidth + 1,
    };
  });
  if (Math.abs(d.cab - 59.5) > 1) falha(`cabeçalho com ${d.cab}px`);
  if (d.menu || d.alerta || d.linkMaq) falha(`elemento só do celular à mostra no desktop: ${JSON.stringify({ menu: d.menu, alerta: d.alerta, linkMaq: d.linkMaq })}`);
  if (!d.usuario || !d.maquinas || !d.tokens || !d.sair) falha(`cabeçalho do desktop incompleto: ${JSON.stringify(d)}`);
  else {
    if (!(d.usuario.dir <= d.maquinas.esq && d.maquinas.dir <= d.tokens.esq && d.tokens.dir <= d.sair.esq)) falha(`ordem do cabeçalho mudou: ${JSON.stringify(d)}`);
    if (d.dirCab - d.sair.dir > 40) falha('Sair fora da borda direita');
    if (new Set([d.maquinas.topo, d.tokens.topo, d.sair.topo]).size !== 1) falha('ações do cabeçalho desalinhadas');
  }
  if (d.corSair !== 'rgb(255, 255, 255)' || d.fundoSair !== 'rgba(0, 0, 0, 0)') falha(`botão Sair fora do estilo do cabeçalho: ${d.corSair} sobre ${d.fundoSair}`);
  if (d.fim === 'sticky' || d.rola) falha('faixa de abas do desktop mudou (presa ou rolando)');
  // O painel de máquinas continua abrindo no desktop.
  await pagina.locator('.cab-maquinas > summary').click();
  if (!(await pagina.locator('.maq-painel').isVisible())) falha('o painel de máquinas não abre no desktop');
  if (capturas) await pagina.screenshot({ path: join(capturas, 'celular-desktop-1280.png'), clip: { x: 0, y: 0, width: 1280, height: 320 } });
  await ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ resumo: [], problemas }));
process.exit(problemas.length ? 1 : 0);
