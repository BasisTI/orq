// Teste de navegador R5 (go test -tags=browser): prova a matriz vinculante F1-F5 da fila de envios
// em Atuais (snapshot imutavel + emissor estavel fora de #pend-atuais-sec + tratamento visivel de 409).
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, ctrl] = process.argv.slice(2);
const problemas = [];
const falha = (m) => problemas.push(m);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

const ESPERADOS_409 = /^console\.error: (htmx:(afterRequest|responseError)$|Response Status Error Code 409)|Failed to load resource.*409/;

async function abrir(opts = {}) {
  const ctx = await navegador.newContext({ viewport: { width: 1280, height: 800 }, reducedMotion: 'reduce' });
  const pagina = await ctx.newPage();
  const consoles = [];
  pagina.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') consoles.push(`console.${m.type()}: ${m.text()}`); });
  pagina.on('pageerror', (e) => consoles.push(`pageerror: ${e.message}`));
  await pagina.addInitScript(() => {
    window.__csp = []; window.__htmx = [];
    document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
    for (const ev of ['htmx:oobErrorNoTarget', 'htmx:targetError', 'htmx:swapError']) document.addEventListener(ev, () => window.__htmx.push(ev));
  });
  if (opts.clock) await pagina.clock.install();
  return { ctx, pagina, consoles };
}

const abrirItem = async (pagina, id) => {
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${id} > summary`)]);
  await pagina.waitForSelector(`#${id} form`);
};

const checarSaude = async (c, onde, permite409 = false) => {
  const e = await c.pagina.evaluate(() => {
    const ids = [...document.querySelectorAll('#lista-esp > details.pend')].map((p) => p.id);
    return {
      csp: window.__csp,
      htmx: window.__htmx,
      duplicados: ids.length !== new Set(ids).size,
      busy: document.querySelector('#principal')?.hasAttribute('aria-busy') || false,
      espera: document.querySelector('#espera')?.textContent.trim() || '',
      botoesTravados: document.querySelectorAll('form.resposta button[type=submit]:disabled').length,
    };
  });
  if (e.csp.length) falha(`${onde}: CSP ${JSON.stringify(e.csp)}`);
  if (e.htmx.length) falha(`${onde}: htmx ${JSON.stringify(e.htmx)}`);
  if (e.duplicados) falha(`${onde}: IDs duplicados no DOM`);
  if (e.busy || e.espera || e.botoesTravados) falha(`${onde}: UI travada ${JSON.stringify(e)}`);
  for (const m of c.consoles) {
    if (permite409 && ESPERADOS_409.test(m)) continue;
    falha(`${onde}: ${m}`);
  }
};

const verEstadoBanco = async (proj, ref, n) => {
  const r = await fetch(`${ctrl}/estado?proj=${proj}&ref=${ref}&n=${n}`);
  if (!r.ok) throw new Error(`estado ${proj}/${ref}/${n}: ${r.status}`);
  return r.json();
};

const segurarPrimeiroPost = async (pagina) => {
  const posts = [];
  let soltar;
  const portao = new Promise((r) => { soltar = r; });
  let pronto;
  const primeiroChegou = new Promise((r) => { pronto = r; });
  await pagina.route('**/responder', async (rota) => {
    const url = rota.request().url();
    const idx = posts.length;
    posts.push(url);
    const resp = await rota.fetch();
    if (idx === 0) { pronto(); await portao; }
    await rota.fulfill({ response: resp });
  });
  return { posts, soltar, primeiroChegou };
};

// ---- F1: P10 e P1 preenchidos; chegam P21 e P22 empurrando P1 para pag 2; clica Enviar em P10 (segura 200) e P1 -> ambos gravam.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=f1', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-f1-10-10');
  await pagina.fill('#pend-f1-10-10 textarea', 'resp f1 p10');
  await abrirItem(pagina, 'pend-f1-10-1');
  await pagina.fill('#pend-f1-10-1 textarea', 'resp f1 p1');
  await fetch(`${ctrl}/nova?proj=f1&ref=10&qtd=2`);
  const g = await segurarPrimeiroPost(pagina);
  await pagina.click('#pend-f1-10-10 button[type=submit]');
  await g.primeiroChegou;
  await pagina.click('#pend-f1-10-1 button[type=submit]');
  const travadoP1 = await pagina.evaluate(() => document.querySelector('#pend-f1-10-1 button[type=submit]')?.disabled);
  if (!travadoP1) falha('F1: botao de P1 nao ficou desabilitado na fila');
  g.soltar();
  await pagina.waitForFunction(() => document.querySelector('#grupo-n-esp')?.textContent.trim() === '20', null, { timeout: 8000 });
  await pagina.waitForTimeout(300);
  if (g.posts.length !== 2) falha(`F1: esperava 2 POSTs, chegaram ${g.posts.length}: ${g.posts.join(',')}`);
  const st10 = await verEstadoBanco('f1', 10, 10);
  const st1 = await verEstadoBanco('f1', 10, 1);
  if (st10.estado !== 'respondida' || st1.estado !== 'respondida') falha(`F1 banco: p10=${JSON.stringify(st10)} p1=${JSON.stringify(st1)}`);
  await checarSaude(c, 'F1');
  // Navegacao para Historico funciona imediatamente.
  await Promise.all([pagina.waitForURL('**/pendencias?aba=historico*'), pagina.click('.pend-abas a[href*="aba=historico"]')]);
  await c.ctx.close();
}

// ---- F2: 3 envios (P10, P1 que sai da pagina, P8 que permanece) -> 3 POSTs, 3 gravadas, P8 e navegacao livres.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=f2', { waitUntil: 'networkidle' });
  for (const n of [10, 1, 8]) {
    await abrirItem(pagina, `pend-f2-20-${n}`);
    await pagina.fill(`#pend-f2-20-${n} textarea`, `resp f2 p${n}`);
  }
  await fetch(`${ctrl}/nova?proj=f2&ref=20&qtd=2`);
  const g = await segurarPrimeiroPost(pagina);
  await pagina.click('#pend-f2-20-10 button[type=submit]');
  await g.primeiroChegou;
  await pagina.click('#pend-f2-20-1 button[type=submit]');
  await pagina.click('#pend-f2-20-8 button[type=submit]');
  g.soltar();
  await pagina.waitForFunction(() => document.querySelector('#grupo-n-esp')?.textContent.trim() === '19', null, { timeout: 8000 });
  await pagina.waitForTimeout(300);
  if (g.posts.length !== 3) falha(`F2: esperava 3 POSTs, chegaram ${g.posts.length}`);
  for (const n of [10, 1, 8]) {
    const st = await verEstadoBanco('f2', 20, n);
    if (st.estado !== 'respondida') falha(`F2 banco p${n}: ${JSON.stringify(st)}`);
  }
  await checarSaude(c, 'F2');
  await Promise.all([pagina.waitForURL('**/pendencias?aba=historico*'), pagina.click('.pend-abas a[href*="aba=historico"]')]);
  await c.ctx.close();
}

// ---- F3a: conflito real na mesma decisao disputada (escopo_a: A v0 vs B v1) em lote P2 durante fila de A (P1 + P2) ->
// POST de P2 sai, recebe 409, erro visivel em #pend-aviso com link /p/f3/30/2, fila libera e
// ao abrir P2 a escolha C e comentario de A estao pre-preenchidos para revisao (sem sobrescrever A de B).
{
  const a = await abrir();
  const b = await abrir();
  await a.pagina.goto(base + '/pendencias?projeto=f3', { waitUntil: 'networkidle' });
  await b.pagina.goto(base + '/pendencias?projeto=f3', { waitUntil: 'networkidle' });
  await abrirItem(a.pagina, 'pend-f3-30-1');
  await a.pagina.fill('#pend-f3-30-1 textarea', 'ok f3 p1');
  await abrirItem(a.pagina, 'pend-f3-30-2');
  await a.pagina.check('#pend-f3-30-2 input[name="item_escopo_a"][value="2"]');
  await a.pagina.check('#pend-f3-30-2 input[name="item_negocio_c"][value="2"]');
  await a.pagina.fill('#pend-f3-30-2 input[name="texto_negocio_c"]', 'comentario de A para C');
  // B responde item A do lote P2 (v0 -> v1).
  await abrirItem(b.pagina, 'pend-f3-30-2');
  await b.pagina.check('#pend-f3-30-2 input[name="item_escopo_a"][value="1"]');
  await Promise.all([b.pagina.waitForResponse((r) => r.url().includes('/responder')), b.pagina.click('#pend-f3-30-2 button[type=submit]')]);
  await b.pagina.waitForTimeout(200);
  // A envia P1 (segura 200) e clica Enviar em P2 (ainda v0 no form de A).
  const g = await segurarPrimeiroPost(a.pagina);
  await a.pagina.click('#pend-f3-30-1 button[type=submit]');
  await g.primeiroChegou;
  await a.pagina.click('#pend-f3-30-2 button[type=submit]');
  g.soltar();
  await a.pagina.waitForSelector('#pend-aviso [data-erro-fila="/p/f3/30/2"]', { timeout: 8000 });
  await a.pagina.waitForTimeout(300);
  if (g.posts.length !== 2) falha(`F3: esperava 2 POSTs, chegaram ${g.posts.length}`);
  const alerta = await a.pagina.evaluate(() => {
    const el = document.querySelector('#pend-aviso [data-erro-fila="/p/f3/30/2"]');
    const link = el?.querySelector('a');
    return { texto: el?.textContent.trim() || '', href: link?.getAttribute('href') || '' };
  });
  if (!alerta.texto.includes('TG-30#P2') || alerta.href !== '/p/f3/30/2') falha(`F3 alerta invalido: ${JSON.stringify(alerta)}`);
  const st1 = await verEstadoBanco('f3', 30, 1);
  if (st1.estado !== 'respondida') falha(`F3 P1 nao gravou: ${JSON.stringify(st1)}`);
  await checarSaude(a, 'F3', true);
  // Ao abrir P2 (agora v1), escolha C e comentario de A sao restaurados para revisao sem sobrescrever A de B.
  await abrirItem(a.pagina, 'pend-f3-30-2');
  const rec = await a.pagina.evaluate(() => ({
    aviso: document.querySelector('#pend-f3-30-2 [data-aviso-tentativa]')?.textContent.trim() || '',
    cChecked: document.querySelector('#pend-f3-30-2 input[name="item_negocio_c"][value="2"]')?.checked || false,
    cTexto: document.querySelector('#pend-f3-30-2 input[name="texto_negocio_c"]')?.value || '',
    aLegend: [...document.querySelectorAll('#pend-f3-30-2 legend')].map((l) => l.textContent.trim()).find((t) => t.includes('escopo_a')) || '',
  }));
  if (!rec.aviso || !rec.cChecked || rec.cTexto !== 'comentario de A para C' || !rec.aLegend.includes('respondido v1')) {
    falha(`F3 recuperacao de tentativa falhou: ${JSON.stringify(rec)}`);
  }
  await b.ctx.close();
  await a.ctx.close();
}

// ---- F4: B resolve P2 antes do POST enfileirado de A (fila: P1 -> P2 -> P3) ->
// P2 recebe 409 com alerta visivel em #pend-aviso, fila NAO trava e P3 grava normalmente.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=f4', { waitUntil: 'networkidle' });
  for (const n of [1, 2, 3]) {
    await abrirItem(pagina, `pend-f4-40-${n}`);
    await pagina.fill(`#pend-f4-40-${n} textarea`, `resp f4 p${n}`);
  }
  await fetch(`${ctrl}/resolver?proj=f4&ref=40&n=2`);
  const g = await segurarPrimeiroPost(pagina);
  await pagina.click('#pend-f4-40-1 button[type=submit]');
  await g.primeiroChegou;
  await pagina.click('#pend-f4-40-2 button[type=submit]');
  await pagina.click('#pend-f4-40-3 button[type=submit]');
  g.soltar();
  await pagina.waitForFunction(() => document.querySelector('#grupo-n-esp')?.textContent.trim() === '0', null, { timeout: 8000 });
  await pagina.waitForSelector('#pend-aviso [data-erro-fila="/p/f4/40/2"]', { timeout: 8000 });
  await pagina.waitForTimeout(300);
  if (g.posts.length !== 3) falha(`F4: esperava 3 POSTs, chegaram ${g.posts.length}`);
  const st1 = await verEstadoBanco('f4', 40, 1);
  const st3 = await verEstadoBanco('f4', 40, 3);
  if (st1.estado !== 'respondida' || st3.estado !== 'respondida') falha(`F4 banco: p1=${JSON.stringify(st1)} p3=${JSON.stringify(st3)}`);
  await checarSaude(c, 'F4', true);
  await c.ctx.close();
}

// ---- F5: controle sem concorrencia (3 envios rapidos em sequencia) -> 3 POSTs, 3 gravadas, /vivo coerente.
{
  const c = await abrir({ clock: true });
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=f5', { waitUntil: 'networkidle' });
  for (const n of [1, 2, 3]) {
    await abrirItem(pagina, `pend-f5-50-${n}`);
    await pagina.fill(`#pend-f5-50-${n} textarea`, `resp f5 p${n}`);
  }
  const g = await segurarPrimeiroPost(pagina);
  await pagina.click('#pend-f5-50-1 button[type=submit]');
  await g.primeiroChegou;
  await pagina.click('#pend-f5-50-2 button[type=submit]');
  await pagina.click('#pend-f5-50-3 button[type=submit]');
  g.soltar();
  await pagina.waitForFunction(() => document.querySelector('#grupo-n-esp')?.textContent.trim() === '0', null, { timeout: 8000 });
  await pagina.waitForTimeout(300);
  if (g.posts.length !== 3) falha(`F5: esperava 3 POSTs, chegaram ${g.posts.length}`);
  for (const n of [1, 2, 3]) {
    const st = await verEstadoBanco('f5', 50, n);
    if (st.estado !== 'respondida') falha(`F5 banco p${n}: ${JSON.stringify(st)}`);
  }
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/vivo')), pagina.clock.runFor(30200)]);
  await pagina.waitForTimeout(200);
  const aviso = await pagina.evaluate(() => document.querySelector('#aviso-lista')?.textContent.trim() || '');
  if (aviso) falha(`F5 aviso falso no /vivo: ${aviso}`);
  await checarSaude(c, 'F5');
  await c.ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
