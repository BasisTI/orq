// Teste de navegador R7 (go test -tags=browser): prova H1 (snapshot de lote na fila no Historico),
// H2 (snapshot de lote na fila na US), H3 (reenvio apos 400 + Enter), e Menor 1 (limpeza de
// sessionStorage ao abrir pagina individual ja Resolvida).
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, ctrl] = process.argv.slice(2);
const problemas = [];
const falha = (m) => problemas.push(m);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

const ESPERADOS = /^console\.error: (htmx:(afterRequest|responseError|sendError|timeout|sendAbort)$|Response Status Error Code 400)|Failed to load resource|ERR_CONNECTION_FAILED/;

async function abrir() {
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
  return { ctx, pagina, consoles };
}

const abrirItem = async (pagina, id) => {
  await Promise.all([
    pagina.waitForResponse((r) => r.url().includes('/corpo'), { timeout: 8000 }),
    pagina.click(`#${id} > summary`, { timeout: 8000 }),
  ]);
  await pagina.waitForSelector(`#${id} form`, { timeout: 8000 });
};

const verBanco = async (proj, ref, n) => {
  const r = await fetch(`${ctrl}/estado?proj=${proj}&ref=${ref}&n=${n}`);
  if (!r.ok) throw new Error(`estado ${proj}/${ref}/${n}: ${r.status}`);
  return r.json();
};

const saude = async (c, onde, permite400OuRede = false) => {
  const e = await c.pagina.evaluate(() => ({
    csp: window.__csp,
    htmx: window.__htmx,
    busy: document.querySelector('#principal')?.hasAttribute('aria-busy') || false,
    espera: document.querySelector('#espera')?.textContent.trim() || '',
  }));
  if (e.csp.length) falha(`${onde}: CSP ${JSON.stringify(e.csp)}`);
  if (e.htmx.length) falha(`${onde}: htmx ${JSON.stringify(e.htmx)}`);
  if (e.busy || e.espera) falha(`${onde}: UI travada ${JSON.stringify(e)}`);
  for (const m of c.consoles) {
    if (permite400OuRede && ESPERADOS.test(m)) continue;
    falha(`${onde}: ${m}`);
  }
};

async function testarSnapshotLoteForaAtuais(nome, rota, proj, ref, abrirUS) {
  const c = await abrir();
  const { pagina } = c;
  const corposP2 = [];
  let soltarP1, prontoP1;
  const portaoP1 = new Promise((r) => { soltarP1 = r; });
  const chegouP1 = new Promise((r) => { prontoP1 = r; });

  await pagina.goto(base + rota, { waitUntil: 'networkidle' });
  if (abrirUS) {
    await pagina.evaluate((sel) => {
      const us = document.querySelector(sel);
      for (let el = us; el; el = el.parentElement?.closest('details')) el.open = true;
    }, abrirUS);
  }
  const idP1 = `pend-${proj}-${ref}-1`;
  const idP2 = `pend-${proj}-${ref}-2`;
  await abrirItem(pagina, idP1);
  await pagina.fill(`#${idP1} textarea`, `ok ${nome} p1`);
  await abrirItem(pagina, idP2);
  await pagina.check(`#${idP2} input[name="item_escopo_a"][value="1"]`);
  await pagina.check(`#${idP2} input[name="item_risco_b"][value="2"]`);
  await pagina.fill(`#${idP2} input[name="texto_risco_b"]`, 'confirmado');

  await pagina.route('**/responder', async (rotaReq) => {
    const req = rotaReq.request();
    if (req.url().includes(`/${proj}/${ref}/2/responder`)) {
      corposP2.push(req.postData() || '');
    }
    const resp = await rotaReq.fetch();
    if (req.url().includes(`/${proj}/${ref}/1/responder`)) {
      prontoP1();
      await portaoP1;
    }
    await rotaReq.fulfill({ response: resp });
  });

  // Envia P1 (retido) e em seguida clica Enviar em P2 (entra na fila do hx-sync).
  await pagina.click(`#${idP1} button[type=submit]`);
  await chegouP1;
  await pagina.click(`#${idP2} button[type=submit]`);

  // DEPOIS do clique em P2: marca C=2 + comentario e altera B de 2 para 1 sem novo envio!
  await pagina.check(`#${idP2} input[name="item_negocio_c"][value="2"]`);
  await pagina.fill(`#${idP2} input[name="texto_negocio_c"]`, 'ainda editando');
  await pagina.check(`#${idP2} input[name="item_risco_b"][value="1"]`);

  // Libera P1 e aguarda P2 concluir.
  const respP2 = pagina.waitForResponse((r) => r.url().includes(`/${proj}/${ref}/2/responder`));
  soltarP1();
  const r2 = await respP2;
  await pagina.waitForTimeout(300);
  if (r2.status() !== 200) falha(`${nome} P2 status=${r2.status()}`);

  const paramsP2 = new URLSearchParams(corposP2[0] || '');
  if (paramsP2.get('item_escopo_a') !== '1' || paramsP2.get('item_risco_b') !== '2' || paramsP2.has('item_negocio_c')) {
    falha(`${nome} POST de P2 vazou edicao pos-clique: ${corposP2[0]}`);
  }
  const st = await verBanco(proj, ref, 2);
  if (st.estado !== 'aberta' || st.itens?.escopo_a !== 1 || st.itens?.risco_b !== 2 || st.itens?.negocio_c !== undefined) {
    falha(`${nome} banco apos 1o envio: ${JSON.stringify(st)}`);
  }

  // Reabre P2 e agora envia C=2 explicitamente: deve gravar C=2 e fechar o lote.
  await pagina.unroute('**/responder');
  await abrirItem(pagina, idP2);
  await pagina.check(`#${idP2} input[name="item_negocio_c"][value="2"]`);
  await pagina.fill(`#${idP2} input[name="texto_negocio_c"]`, 'agora confirmado');
  const [rC] = await Promise.all([
    pagina.waitForResponse((r) => r.url().includes(`/${proj}/${ref}/2/responder`)),
    pagina.click(`#${idP2} button[type=submit]`),
  ]);
  if (rC.status() !== 200) falha(`${nome} envio explicito C status=${rC.status()}`);
  const stFim = await verBanco(proj, ref, 2);
  if (stFim.estado !== 'respondida' || stFim.itens?.negocio_c !== 2) falha(`${nome} banco final: ${JSON.stringify(stFim)}`);
  await saude(c, nome);
  await c.ctx.close();
}

// ---- H1 (Historico) e H2 (US em /projeto/h2)
await testarSnapshotLoteForaAtuais('H1', '/pendencias?aba=historico&projeto=h1', 'h1', 10, null);
await testarSnapshotLoteForaAtuais('H2', '/projeto/h2', 'h2', 20, '#us-h2-20');

// ---- H3: reenvio apos 400 (lote sem escolha) + Enter no input de lote no Historico.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?aba=historico&projeto=h3', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-h3-30-1');
  // 1o envio sem nenhuma opcao -> 400.
  const [r400] = await Promise.all([
    pagina.waitForResponse((r) => r.url().includes('/p/h3/30/1/responder')),
    pagina.click('#pend-h3-30-1 button[type=submit]'),
  ]);
  if (r400.status() !== 400) falha(`H3 esperava 400 sem escolha, veio ${r400.status()}`);
  await pagina.waitForTimeout(200);
  // 2o envio escolhendo risco_b=2 e pressionando Enter no comentario -> snapshot novo, 200, v1 gravado.
  await pagina.check('#pend-h3-30-1 input[name="item_risco_b"][value="2"]');
  await pagina.fill('#pend-h3-30-1 input[name="texto_risco_b"]', 'corrigido apos 400');
  const [r200] = await Promise.all([
    pagina.waitForResponse((r) => r.url().includes('/p/h3/30/1/responder')),
    pagina.press('#pend-h3-30-1 input[name="texto_risco_b"]', 'Enter'),
  ]);
  if (r200.status() !== 200) falha(`H3 reenvio apos 400 status=${r200.status()}`);
  const st = await verBanco('h3', 30, 1);
  if (st.versao < 1 || st.itens?.risco_b !== 2) falha(`H3 banco apos reenvio: ${JSON.stringify(st)}`);
  await saude(c, 'H3', true);
  await c.ctx.close();
}

// ---- Menor 1: pagina individual ja Resolvida remove a chave orq:tentativa de sessionStorage.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=h4', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-h4-40-1');
  await pagina.fill('#pend-h4-40-1 textarea', 'tentativa antes de resolver');
  await pagina.route('**/p/h4/40/1/responder', (rota) => rota.abort('connectionfailed'));
  await pagina.click('#pend-h4-40-1 button[type=submit]');
  await pagina.waitForSelector('#pend-aviso [data-erro-fila="/p/h4/40/1"]', { timeout: 8000 });
  await pagina.unroute('**/p/h4/40/1/responder');

  const antes = await pagina.evaluate(() => sessionStorage.getItem('orq:tentativa:/p/h4/40/1'));
  if (!antes) falha('Menor1: tentativa nao foi salva em sessionStorage');

  // Resolve externamente e abre o link do alerta (/p/h4/40/1).
  const rRes = await fetch(`${ctrl}/resolver?proj=h4&ref=40&n=1`);
  if (!rRes.ok) falha(`Menor1 ctrl /resolver: ${rRes.status} ${await rRes.text()}`);
  await Promise.all([pagina.waitForURL('**/p/h4/40/1'), pagina.click('#pend-aviso [data-erro-fila="/p/h4/40/1"] a')]);
  await pagina.waitForLoadState('networkidle');
  const depois = await pagina.evaluate(() => ({
    resolvida: !!document.querySelector('[data-pend-estado="resolvida"]'),
    stored: sessionStorage.getItem('orq:tentativa:/p/h4/40/1'),
  }));
  if (!depois.resolvida || depois.stored !== null) falha(`Menor1 chave sobrou na pagina individual resolvida: ${JSON.stringify(depois)}`);
  await saude(c, 'Menor1', true);
  await c.ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
