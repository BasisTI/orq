// Teste de navegador R2 (go test -tags=browser): lote parcial/completo em Atuais e paginação
// 21->20 (página 1 e página 2) + 1->0, validando DOM, total, paginador, URL e /vivo sem aviso falso.
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base] = process.argv.slice(2);
const problemas = [];
const falha = (m) => problemas.push(m);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

async function abrir() {
  const ctx = await navegador.newContext({ viewport: { width: 1280, height: 800 } });
  const pagina = await ctx.newPage();
  pagina.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') falha(`console.${m.type()}: ${m.text()}`); });
  pagina.on('pageerror', (e) => falha(`pageerror: ${e.message}`));
  await pagina.addInitScript(() => {
    window.__csp = []; window.__htmx = [];
    document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
    for (const ev of ['htmx:oobErrorNoTarget', 'htmx:targetError', 'htmx:swapError']) document.addEventListener(ev, () => window.__htmx.push(ev));
  });
  await pagina.clock.install();
  return { ctx, pagina };
}

const ciclo = async (pagina) => {
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/vivo')), pagina.clock.runFor(30500)]);
  await pagina.waitForTimeout(200);
};

const foto = (pagina) => pagina.evaluate(() => ({
  url: location.pathname + location.search,
  itens: document.querySelectorAll('#lista-esp .pend').length,
  ids: [...document.querySelectorAll('#lista-esp .pend')].map((p) => p.id),
  nEsp: document.querySelector('#grupo-n-esp')?.textContent.trim(),
  vazio: !document.querySelector('#vazio-esp')?.hidden,
  pager: document.querySelector('#pend-pager')?.textContent.replace(/\s+/g, ' ').trim(),
  temMaisAntigas: !!document.querySelector('#pend-pager a[href*="pagina="]'),
  aviso: document.querySelector('#aviso-lista')?.textContent.trim(),
  csp: window.__csp,
  htmx: window.__htmx,
}));

// 1) Lote parcial -> permanece em Atuais + /vivo coerente; depois completa -> sai de Atuais + /vivo coerente.
{
  const { ctx, pagina } = await abrir();
  await pagina.goto(base + '/pendencias?projeto=lote', { waitUntil: 'networkidle' });
  const idLote = '#pend-lote-15-2';
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`${idLote} > summary`)]);
  await pagina.waitForSelector(`${idLote} input[name="item_escopo_a"]`);
  await pagina.check(`${idLote} input[name="item_escopo_a"][value="1"]`);
  await pagina.check(`${idLote} input[name="item_risco_b"][value="2"]`);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`${idLote} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  let f = await foto(pagina);
  if (!f.ids.includes('pend-lote-15-2') || f.nEsp !== '2') falha(`lote parcial sumiu de Atuais: ${JSON.stringify(f)}`);
  await ciclo(pagina);
  f = await foto(pagina);
  if (f.aviso) falha(`lote parcial gerou aviso falso no /vivo: ${f.aviso}`);

  // Completa o 3º item do lote.
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`${idLote} > summary`)]);
  await pagina.waitForSelector(`${idLote} input[name="item_negocio_c"]`);
  await pagina.check(`${idLote} input[name="item_negocio_c"][value="1"]`);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`${idLote} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  f = await foto(pagina);
  if (f.ids.includes('pend-lote-15-2') || f.nEsp !== '1') falha(`lote completo não saiu de Atuais: ${JSON.stringify(f)}`);
  await ciclo(pagina);
  f = await foto(pagina);
  if (f.aviso) falha(`lote completo gerou aviso falso no /vivo: ${f.aviso}`);
  if (f.csp.length || f.htmx.length) falha(`lote csp/htmx: ${JSON.stringify(f)}`);
  await ctx.close();
}

// 2) 21->20 na página 1: total=20, 20 itens no DOM, página 1 de 1 sem "mais antigas", /vivo coerente.
{
  const { ctx, pagina } = await abrir();
  await pagina.goto(base + '/pendencias?projeto=vinte', { waitUntil: 'networkidle' });
  const primeiro = await pagina.evaluate(() => document.querySelector('#lista-esp .pend').id);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${primeiro} > summary`)]);
  await pagina.waitForSelector(`#${primeiro} textarea`);
  await pagina.fill(`#${primeiro} textarea`, 'ok p1');
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${primeiro} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  let f = await foto(pagina);
  if (f.itens !== 20 || f.nEsp !== '20' || !f.pager.includes('página 1 de 1') || f.temMaisAntigas) falha(`21->20 p1: ${JSON.stringify(f)}`);
  await ciclo(pagina);
  f = await foto(pagina);
  if (f.aviso) falha(`21->20 p1 gerou aviso falso no /vivo: ${f.aviso}`);
  if (f.csp.length || f.htmx.length) falha(`21->20 p1 csp/htmx: ${JSON.stringify(f)}`);
  await ctx.close();
}

// 3) 21->20 na página 2: URL corrigida para pág. 1, 20 itens no DOM, total=20, página 1 de 1, /vivo coerente.
{
  const { ctx, pagina } = await abrir();
  await pagina.goto(base + '/pendencias?pagina=2&projeto=vinte2', { waitUntil: 'networkidle' });
  const unicoP2 = await pagina.evaluate(() => document.querySelector('#lista-esp .pend').id);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${unicoP2} > summary`)]);
  await pagina.waitForSelector(`#${unicoP2} textarea`);
  await pagina.fill(`#${unicoP2} textarea`, 'ok p2');
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${unicoP2} button[type=submit]`)]);
  await pagina.waitForTimeout(300);
  let f = await foto(pagina);
  if (f.url !== '/pendencias?projeto=vinte2' || f.itens !== 20 || f.nEsp !== '20' || f.vazio || !f.pager.includes('página 1 de 1')) falha(`21->20 p2: ${JSON.stringify(f)}`);
  await ciclo(pagina);
  f = await foto(pagina);
  if (f.aviso) falha(`21->20 p2 gerou aviso falso no /vivo: ${f.aviso}`);
  if (f.csp.length || f.htmx.length) falha(`21->20 p2 csp/htmx: ${JSON.stringify(f)}`);
  await ctx.close();
}

// 4) 1->0: total=0, mensagem de vazio visível, página 1 de 1, /vivo coerente.
{
  const { ctx, pagina } = await abrir();
  await pagina.goto(base + '/pendencias?projeto=unico', { waitUntil: 'networkidle' });
  const idU = await pagina.evaluate(() => document.querySelector('#lista-esp .pend').id);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${idU} > summary`)]);
  await pagina.waitForSelector(`#${idU} textarea`);
  await pagina.fill(`#${idU} textarea`, 'ok unico');
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${idU} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  let f = await foto(pagina);
  if (f.itens !== 0 || f.nEsp !== '0' || !f.vazio || !f.pager.includes('página 1 de 1')) falha(`1->0: ${JSON.stringify(f)}`);
  await ciclo(pagina);
  f = await foto(pagina);
  if (f.aviso) falha(`1->0 gerou aviso falso no /vivo: ${f.aviso}`);
  if (f.csp.length || f.htmx.length) falha(`1->0 csp/htmx: ${JSON.stringify(f)}`);
  await ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
