// Teste de navegador R6 (go test -tags=browser): prova a matriz vinculante G1-G5
// (lote no Historico/US, durabilidade de erro/sessionStorage conectado/fechado, limpeza apos 303/inline,
// geracao de /vivo contra retrocesso de contadores, e controle positivo F3b de versao por decisao).
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, ctrl] = process.argv.slice(2);
const problemas = [];
const falha = (m) => problemas.push(m);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

const ESPERADOS = /^console\.error: (htmx:(afterRequest|responseError|sendError|timeout|sendAbort)$|Response Status Error Code 409)|Failed to load resource|ERR_CONNECTION_FAILED/;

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

const saude = async (c, onde, permiteRedeOu409 = false) => {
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
    if (permiteRedeOu409 && ESPERADOS.test(m)) continue;
    falha(`${onde}: ${m}`);
  }
};

// ---- G1: Lote com 2 decisoes no Historico (clique) e na US em /projeto/g1 (Enter) -> item_* presentes, 200, v1.
{
  const c = await abrir();
  const { pagina } = c;
  const corpos = [];
  pagina.on('request', (r) => { if (r.method() === 'POST' && r.url().includes('/responder')) corpos.push({ url: r.url(), body: r.postData() || '' }); });

  // 1a) Aba Historico: 2 decisoes no lote P1 via clique.
  await pagina.goto(base + '/pendencias?aba=historico&projeto=g1', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-g1-10-1');
  await pagina.check('#pend-g1-10-1 input[name="item_escopo_a"][value="1"]');
  await pagina.check('#pend-g1-10-1 input[name="item_risco_b"][value="2"]');
  await pagina.fill('#pend-g1-10-1 input[name="texto_risco_b"]', 'Risco revisto hist');
  const [respHist] = await Promise.all([
    pagina.waitForResponse((r) => r.url().includes('/p/g1/10/1/responder')),
    pagina.click('#pend-g1-10-1 button[type=submit]'),
  ]);
  if (respHist.status() !== 200) falha(`G1 Historico status=${respHist.status()}`);
  const st1 = await verBanco('g1', 10, 1);
  if (st1.versao < 1 || st1.itens?.escopo_a !== 1 || st1.itens?.risco_b !== 2) falha(`G1 Historico banco: ${JSON.stringify(st1)}`);

  // 1b) US dentro de /projeto/g1: 2 decisoes no lote P2 via Enter no input de texto.
  const rProj = await pagina.goto(base + '/projeto/g1', { waitUntil: 'networkidle' });
  const diagG1b = await pagina.evaluate(() => {
    const us = document.querySelector('#us-g1-10');
    for (let el = us; el; el = el.parentElement?.closest('details')) el.open = true;
    return { temUS: !!us, temP2: !!document.querySelector('#pend-g1-10-2'), openP2: document.querySelector('#pend-g1-10-2')?.open };
  });
  if (rProj.status() !== 200 || !diagG1b.temP2) {
    const bodySnippet = await pagina.evaluate(() => document.querySelector('main')?.innerHTML.slice(0, 600) || '');
    throw new Error(`G1b /projeto/g1 status=${rProj.status()} diag=${JSON.stringify(diagG1b)} html=${bodySnippet}`);
  }
  await abrirItem(pagina, 'pend-g1-10-2');
  await pagina.check('#pend-g1-10-2 input[name="item_escopo_a"][value="2"]');
  await pagina.check('#pend-g1-10-2 input[name="item_risco_b"][value="1"]');
  await pagina.fill('#pend-g1-10-2 input[name="texto_risco_b"]', 'Risco revisto US');
  const [respUS] = await Promise.all([
    pagina.waitForResponse((r) => r.url().includes('/p/g1/10/2/responder')),
    pagina.press('#pend-g1-10-2 input[name="texto_risco_b"]', 'Enter'),
  ]);
  if (respUS.status() !== 200) falha(`G1 US status=${respUS.status()}`);
  const st2 = await verBanco('g1', 10, 2);
  if (st2.versao < 1 || st2.itens?.escopo_a !== 2 || st2.itens?.risco_b !== 1) falha(`G1 US banco: ${JSON.stringify(st2)}`);
  if (!corpos.some((x) => x.url.includes('/g1/10/1/') && x.body.includes('item_risco_b=2')) ||
      !corpos.some((x) => x.url.includes('/g1/10/2/') && x.body.includes('item_risco_b=1'))) {
    falha(`G1 item_* ausente nos POSTs: ${JSON.stringify(corpos)}`);
  }
  await saude(c, 'G1');
  await c.ctx.close();
}

// ---- G2: Durabilidade de erro e tentativa em sessionStorage mesmo quando <form> estava conectado (seguido de OOB) ou <details> fechado.
{
  const a = await abrir();
  const b = await abrir();
  await a.pagina.goto(base + '/pendencias?projeto=g2', { waitUntil: 'networkidle' });
  await b.pagina.goto(base + '/pendencias?projeto=g2', { waitUntil: 'networkidle' });

  // G2a: P2 (lote) conectado da 409 retido, P1 na fila da 200 e substitui #pend-atuais-sec.
  await abrirItem(a.pagina, 'pend-g2-20-2');
  await a.pagina.check('#pend-g2-20-2 input[name="item_escopo_a"][value="2"]');
  await a.pagina.check('#pend-g2-20-2 input[name="item_negocio_c"][value="2"]');
  await a.pagina.fill('#pend-g2-20-2 input[name="texto_negocio_c"]', 'comentario C duravel');
  await abrirItem(a.pagina, 'pend-g2-20-1');
  await a.pagina.fill('#pend-g2-20-1 textarea', 'ok g2 p1');

  // B responde escopo_a=1 de P2.
  await abrirItem(b.pagina, 'pend-g2-20-2');
  await b.pagina.check('#pend-g2-20-2 input[name="item_escopo_a"][value="1"]');
  await Promise.all([b.pagina.waitForResponse((r) => r.url().includes('/responder')), b.pagina.click('#pend-g2-20-2 button[type=submit]')]);

  // A envia P2 primeiro (segura 409) e enfileira P1 (200).
  let soltar409, pronto409;
  const portao409 = new Promise((r) => { soltar409 = r; });
  const chegou409 = new Promise((r) => { pronto409 = r; });
  await a.pagina.route('**/responder', async (rota) => {
    const resp = await rota.fetch();
    if (rota.request().url().includes('/g2/20/2/')) { pronto409(); await portao409; }
    await rota.fulfill({ response: resp });
  });
  await a.pagina.click('#pend-g2-20-2 button[type=submit]');
  await chegou409;
  await a.pagina.click('#pend-g2-20-1 button[type=submit]');
  soltar409();
  await a.pagina.waitForFunction(() => !document.querySelector('#pend-g2-20-1'), null, { timeout: 8000 });
  await a.pagina.waitForTimeout(300);

  const g2a = await a.pagina.evaluate(() => {
    const al = document.querySelector('#pend-aviso [data-erro-fila="/p/g2/20/2"]');
    return {
      visivel: !!al && al.checkVisibility(),
      texto: al?.textContent.trim() || '',
      href: al?.querySelector('a')?.getAttribute('href') || '',
      stored: sessionStorage.getItem('orq:tentativa:/p/g2/20/2') || '',
    };
  });
  if (!g2a.visivel || !g2a.texto.includes('TG-20#P2') || g2a.href !== '/p/g2/20/2' || !g2a.stored.includes('comentario C duravel')) {
    falha(`G2a erro/tentativa perdidos apos OOB: ${JSON.stringify(g2a)}`);
  }

  // G2b: P3 falha por rede com <details> fechado antes do retorno -> alerta visivel em #pend-aviso + storage.
  await a.pagina.unroute('**/responder');
  await abrirItem(a.pagina, 'pend-g2-20-3');
  await a.pagina.fill('#pend-g2-20-3 textarea', 'texto p3 fechado');
  let soltarP3, prontoP3;
  const portaoP3 = new Promise((r) => { soltarP3 = r; });
  const chegouP3 = new Promise((r) => { prontoP3 = r; });
  await a.pagina.route('**/p/g2/20/3/responder', async (rota) => {
    prontoP3();
    await portaoP3;
    await rota.abort('connectionfailed');
  });
  await a.pagina.click('#pend-g2-20-3 button[type=submit]');
  await chegouP3;
  await a.pagina.evaluate(() => { document.querySelector('#pend-g2-20-3').open = false; });
  soltarP3();
  await a.pagina.waitForSelector('#pend-aviso [data-erro-fila="/p/g2/20/3"]', { timeout: 8000 });
  const g2b = await a.pagina.evaluate(() => {
    const al = document.querySelector('#pend-aviso [data-erro-fila="/p/g2/20/3"]');
    return { visivel: !!al && al.checkVisibility(), stored: sessionStorage.getItem('orq:tentativa:/p/g2/20/3') || '' };
  });
  if (!g2b.visivel || !g2b.stored.includes('texto p3 fechado')) falha(`G2b alerta com details fechado: ${JSON.stringify(g2b)}`);

  // Limpeza seletiva: responder P2 com sucesso remove o alerta de P2 mas preserva o alerta de P3!
  await a.pagina.unroute('**/p/g2/20/3/responder');
  await abrirItem(a.pagina, 'pend-g2-20-2');
  const recP2 = await a.pagina.evaluate(() => ({
    cChecked: document.querySelector('#pend-g2-20-2 input[name="item_negocio_c"][value="2"]')?.checked || false,
    cTexto: document.querySelector('#pend-g2-20-2 input[name="texto_negocio_c"]')?.value || '',
  }));
  if (!recP2.cChecked || recP2.cTexto !== 'comentario C duravel') falha(`G2a recuperacao P2 falhou: ${JSON.stringify(recP2)}`);
  await Promise.all([a.pagina.waitForResponse((r) => r.url().includes('/p/g2/20/2/responder')), a.pagina.click('#pend-g2-20-2 button[type=submit]')]);
  await a.pagina.waitForTimeout(300);
  const posLimpeza = await a.pagina.evaluate(() => ({
    alertaP2: !!document.querySelector('#pend-aviso [data-erro-fila="/p/g2/20/2"]'),
    alertaP3: !!document.querySelector('#pend-aviso [data-erro-fila="/p/g2/20/3"]'),
    storedP2: sessionStorage.getItem('orq:tentativa:/p/g2/20/2'),
  }));
  if (posLimpeza.alertaP2 || !posLimpeza.alertaP3 || posLimpeza.storedP2 !== null) falha(`G2 limpeza seletiva falhou: ${JSON.stringify(posLimpeza)}`);
  await saude(a, 'G2', true);
  await b.ctx.close();
  await a.ctx.close();
}

// ---- G3 (memoria5): aborto de rede em P1 -> link individual -> "valor revisado" -> 303 ->
// reabrir e "Trocar a resposta" no Historico mostram "valor revisado", nunca texto antigo, e storage limpo.
{
  const c = await abrir();
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=g3', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-g3-30-1');
  await pagina.fill('#pend-g3-30-1 textarea', 'tentativa antiga saida');
  await pagina.route('**/p/g3/30/1/responder', (rota) => rota.abort('connectionfailed'));
  await pagina.click('#pend-g3-30-1 button[type=submit]');
  await pagina.waitForSelector('#pend-aviso [data-erro-fila="/p/g3/30/1"]', { timeout: 8000 });
  await pagina.unroute('**/p/g3/30/1/responder');

  // Abre o link individual /p/g3/30/1, revisa para "valor revisado" e envia (POST nativo + 303).
  await Promise.all([pagina.waitForURL('**/p/g3/30/1'), pagina.click('#pend-aviso [data-erro-fila="/p/g3/30/1"] a')]);
  const pre = await pagina.evaluate(() => document.querySelector('form.resposta textarea[name="texto"]')?.value || '');
  if (pre !== 'tentativa antiga saida') falha(`G3 pagina individual nao pre-preencheu tentativa: ${pre}`);
  await pagina.fill('form.resposta textarea[name="texto"]', 'valor revisado');
  await Promise.all([pagina.waitForLoadState('networkidle'), pagina.click('form.resposta button[type=submit]')]);
  const st3 = await verBanco('g3', 30, 1);
  if (st3.estado !== 'respondida' || st3.resposta !== 'valor revisado') falha(`G3 banco apos 303: ${JSON.stringify(st3)}`);

  // Vai ao Historico, abre P1 e clica "Trocar a resposta": deve mostrar "valor revisado", storage limpo.
  await pagina.goto(base + '/pendencias?aba=historico&projeto=g3', { waitUntil: 'networkidle' });
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/p/g3/30/1/corpo')), pagina.click('#pend-g3-30-1 > summary')]);
  await pagina.waitForSelector('#pend-g3-30-1 button:has-text("Trocar a resposta")');
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('trocar=1')), pagina.click('#pend-g3-30-1 button:has-text("Trocar a resposta")')]);
  await pagina.waitForSelector('#pend-g3-30-1 textarea[name="texto"]');
  const g3 = await pagina.evaluate(() => ({
    val: document.querySelector('#pend-g3-30-1 textarea[name="texto"]')?.value || '',
    stored: sessionStorage.getItem('orq:tentativa:/p/g3/30/1'),
  }));
  if (g3.val !== 'valor revisado' || g3.stored !== null) falha(`G3 restaurou texto obsoleto: ${JSON.stringify(g3)}`);
  await saude(c, 'G3', true);
  await c.ctx.close();
}

// ---- G4 (corrida5): /vivo retido com 20 abertas solto apos POST de P10 nao faz contadores retrocederem.
{
  const c = await abrir({ clock: true });
  const { pagina } = c;
  await pagina.goto(base + '/pendencias?projeto=g4', { waitUntil: 'networkidle' });

  let soltarVivo, prontoVivo;
  const portaoVivo = new Promise((r) => { soltarVivo = r; });
  const chegouVivo = new Promise((r) => { prontoVivo = r; });
  let segurou = false;
  await pagina.route('**/vivo*', async (rota) => {
    const resp = await rota.fetch();
    if (!segurou) { segurou = true; prontoVivo(); await portaoVivo; }
    await rota.fulfill({ response: resp });
  });

  // Dispara /vivo (com 20 abertas) e segura a entrega da resposta pronta.
  await pagina.clock.runFor(30200);
  await chegouVivo;

  // Controle: submit com campo obrigatorio vazio nao gera POST nem trava.
  await abrirItem(pagina, 'pend-g4-40-10');
  let postsG4 = 0;
  pagina.on('request', (r) => { if (r.method() === 'POST' && r.url().includes('/responder')) postsG4++; });
  await pagina.click('#pend-g4-40-10 button[type=submit]');
  await pagina.waitForTimeout(150);
  if (postsG4 !== 0) falha(`G4 campo vazio gerou ${postsG4} POSTs`);

  // Envia P10 com texto valido: total vai para 19.
  await pagina.fill('#pend-g4-40-10 textarea', 'ok g4 p10');
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/p/g4/40/10/responder')), pagina.click('#pend-g4-40-10 button[type=submit]')]);
  await pagina.waitForTimeout(200);
  const antesSoltar = await pagina.evaluate(() => ({
    nEsp: document.querySelector('#grupo-n-esp')?.textContent.trim(),
    badge: document.querySelector('#aba-n-pendencias')?.textContent.trim(),
  }));

  // Agora solta o /vivo antigo (que trazia 20): contadores NAO podem retroceder!
  soltarVivo();
  await pagina.waitForTimeout(300);
  const depoisSoltar = await pagina.evaluate(() => ({
    nEsp: document.querySelector('#grupo-n-esp')?.textContent.trim(),
    badge: document.querySelector('#aba-n-pendencias')?.textContent.trim(),
    itens: document.querySelectorAll('#lista-esp > details.pend').length,
  }));
  if (antesSoltar.nEsp !== '19' || depoisSoltar.nEsp !== '19' || depoisSoltar.badge !== antesSoltar.badge || depoisSoltar.itens !== 19) {
    falha(`G4 /vivo antigo retrocedeu contadores: antes=${JSON.stringify(antesSoltar)} depois=${JSON.stringify(depoisSoltar)}`);
  }
  await saude(c, 'G4');
  await c.ctx.close();
}

// ---- G5 (controle positivo F3b): B responde escopo_a=1 no lote; A (em v0) marca apenas negocio_c=2 -> HTTP 200, ambos gravados.
{
  const a = await abrir();
  const b = await abrir();
  await a.pagina.goto(base + '/pendencias?projeto=g5', { waitUntil: 'networkidle' });
  await b.pagina.goto(base + '/pendencias?projeto=g5', { waitUntil: 'networkidle' });
  await abrirItem(a.pagina, 'pend-g5-50-2');
  await a.pagina.check('#pend-g5-50-2 input[name="item_negocio_c"][value="2"]');
  await a.pagina.fill('#pend-g5-50-2 input[name="texto_negocio_c"]', 'so C de A');
  // B responde escopo_a=1.
  await abrirItem(b.pagina, 'pend-g5-50-2');
  await b.pagina.check('#pend-g5-50-2 input[name="item_escopo_a"][value="1"]');
  await Promise.all([b.pagina.waitForResponse((r) => r.url().includes('/responder')), b.pagina.click('#pend-g5-50-2 button[type=submit]')]);
  // A envia apenas negocio_c=2 (ver_negocio_c=0 ainda valido): deve dar 200 e gravar C preservando A de B.
  const [respA] = await Promise.all([
    a.pagina.waitForResponse((r) => r.url().includes('/p/g5/50/2/responder')),
    a.pagina.click('#pend-g5-50-2 button[type=submit]'),
  ]);
  if (respA.status() !== 200) falha(`G5 F3b esperava 200, veio ${respA.status()}`);
  const st5 = await verBanco('g5', 50, 2);
  if (st5.itens?.escopo_a !== 1 || st5.itens?.negocio_c !== 2) falha(`G5 F3b banco: ${JSON.stringify(st5)}`);
  await saude(a, 'G5');
  await b.ctx.close();
  await a.ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
