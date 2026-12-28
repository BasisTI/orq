// Teste de navegador R3 (go test -tags=browser): matriz vinculante V1-V7 para
// paginacao-desatualizada-apos-resposta, layout desktop/mobile do par Ondas+Pendencias em
// .abas-fim (R2 Serio 3) e preservacao de scroll manual apos carregamento tardio de .woff2 (R2 Menor 3).
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [baseMatriz, controleMatriz, base7, base8, base0, base1] = process.argv.slice(2);
const problemas = [];
const falha = (m) => problemas.push(m);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });

async function abrir(opts = {}) {
  const ctx = await navegador.newContext({ viewport: { width: opts.w || 1280, height: opts.h || 800 }, hasTouch: !!opts.mobile, isMobile: !!opts.mobile, reducedMotion: 'reduce' });
  const pagina = await ctx.newPage();
  pagina.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') falha(`console.${m.type()}: ${m.text()}`); });
  pagina.on('pageerror', (e) => falha(`pageerror: ${e.message}`));
  await pagina.addInitScript(() => {
    window.__csp = []; window.__htmx = [];
    document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
    for (const ev of ['htmx:oobErrorNoTarget', 'htmx:targetError', 'htmx:swapError']) document.addEventListener(ev, () => window.__htmx.push(ev));
  });
  if (opts.clock) await pagina.clock.install();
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
  vivos: document.querySelectorAll('#vivo').length,
  csp: window.__csp,
  htmx: window.__htmx,
}));

const abrirItem = async (pagina, id) => {
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${id} > summary`)]);
  await pagina.waitForSelector(`#${id} form`);
};

const enviarTexto = async (pagina, id, texto) => {
  await pagina.fill(`#${id} textarea`, texto);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${id} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
};

const checarSaude = (f, onde) => {
  if (f.vivos !== 1) falha(`${onde}: ${f.vivos} #vivo`);
  if (f.csp.length) falha(`${onde}: CSP ${JSON.stringify(f.csp)}`);
  if (f.htmx.length) falha(`${onde}: htmx ${JSON.stringify(f.htmx)}`);
};

const checarDoisCiclosSemAviso = async (pagina, onde) => {
  for (const n of [1, 2]) {
    await ciclo(pagina);
    const f = await foto(pagina);
    if (f.aviso) falha(`${onde}: aviso falso no ciclo ${n} do /vivo: ${f.aviso}`);
    checarSaude(f, `${onde} ciclo ${n}`);
  }
};

// ---- V1: 21 -> 20 na pagina 1
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(baseMatriz + '/pendencias?projeto=v1', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-v1-10-21');
  await enviarTexto(pagina, 'pend-v1-10-21', 'ok v1');
  const f = await foto(pagina);
  if (f.itens !== 20 || f.nEsp !== '20' || f.vazio || !f.pager.includes('página 1 de 1') || f.temMaisAntigas) falha(`V1: ${JSON.stringify(f)}`);
  if (f.ids[0] !== 'pend-v1-10-20' || f.ids[19] !== 'pend-v1-10-1') falha(`V1 ordem: ${f.ids[0]} .. ${f.ids[19]}`);
  await checarDoisCiclosSemAviso(pagina, 'V1');
  await ctx.close();
}

// ---- V2: 21 -> 20 na pagina 2
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(baseMatriz + '/pendencias?pagina=2&projeto=v2', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-v2-20-1');
  await enviarTexto(pagina, 'pend-v2-20-1', 'ok v2');
  const f = await foto(pagina);
  if (f.url !== '/pendencias?projeto=v2' || f.itens !== 20 || f.nEsp !== '20' || f.vazio || !f.pager.includes('página 1 de 1') || f.temMaisAntigas) falha(`V2: ${JSON.stringify(f)}`);
  if (f.ids[0] !== 'pend-v2-20-21' || f.ids[19] !== 'pend-v2-20-2') falha(`V2 ordem: ${f.ids[0]} .. ${f.ids[19]}`);
  await checarDoisCiclosSemAviso(pagina, 'V2');
  await ctx.close();
}

// ---- V3: 20 -> 18 com 2 sessoes concorrentes
{
  const a = await abrir({ clock: true });
  const b = await abrir();
  await a.pagina.goto(baseMatriz + '/pendencias?projeto=v3', { waitUntil: 'networkidle' });
  await b.pagina.goto(baseMatriz + '/pendencias?projeto=v3', { waitUntil: 'networkidle' });
  // A abre #18 e digita rascunho; tambem abre #19 para responder depois.
  await abrirItem(a.pagina, 'pend-v3-30-18');
  await a.pagina.fill('#pend-v3-30-18 textarea', 'rascunho v3 preservado');
  await abrirItem(a.pagina, 'pend-v3-30-19');
  // B responde #20 antes de A enviar #19.
  await abrirItem(b.pagina, 'pend-v3-30-20');
  await enviarTexto(b.pagina, 'pend-v3-30-20', 'ok b');
  // Agora A envia #19.
  await enviarTexto(a.pagina, 'pend-v3-30-19', 'ok a');
  const f = await foto(a.pagina);
  if (f.itens !== 18 || f.nEsp !== '18' || f.ids.includes('pend-v3-30-20') || f.ids.includes('pend-v3-30-19')) falha(`V3: ${JSON.stringify(f)}`);
  const rasc = await a.pagina.evaluate(() => ({ aberto: document.querySelector('#pend-v3-30-18')?.open, texto: document.querySelector('#pend-v3-30-18 textarea')?.value }));
  if (!rasc.aberto || rasc.texto !== 'rascunho v3 preservado') falha(`V3 perdeu rascunho: ${JSON.stringify(rasc)}`);
  await checarDoisCiclosSemAviso(a.pagina, 'V3');
  await b.ctx.close();
  await a.ctx.close();
}

// ---- V4: 1 -> 0
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(baseMatriz + '/pendencias?projeto=v4', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-v4-40-1');
  await enviarTexto(pagina, 'pend-v4-40-1', 'ok v4');
  const f = await foto(pagina);
  if (f.itens !== 0 || f.nEsp !== '0' || !f.vazio || !f.pager.includes('página 1 de 1')) falha(`V4: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(pagina, 'V4');
  await ctx.close();
}

// ---- V5: cheia (20 itens) + chegada de P21 antes do POST -> P21 no topo, ordem exata
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(baseMatriz + '/pendencias?projeto=v5', { waitUntil: 'networkidle' });
  await abrirItem(pagina, 'pend-v5-50-2');
  await pagina.fill('#pend-v5-50-2 textarea', 'rascunho v5 preservado');
  await abrirItem(pagina, 'pend-v5-50-1');
  const respCtrl = await fetch(`${controleMatriz}/nova-v5`);
  if (!respCtrl.ok) falha(`V5 controle /nova-v5: ${respCtrl.status}`);
  await enviarTexto(pagina, 'pend-v5-50-1', 'ok v5');
  const f = await foto(pagina);
  const esperado = Array.from({ length: 20 }, (_, i) => `pend-v5-50-${21 - i}`);
  if (f.itens !== 20 || f.nEsp !== '20' || f.ids.join(',') !== esperado.join(',')) falha(`V5 ordem incorreta: got=${f.ids.join(',')} want=${esperado.join(',')}`);
  const rasc = await pagina.evaluate(() => ({ aberto: document.querySelector('#pend-v5-50-2')?.open, texto: document.querySelector('#pend-v5-50-2 textarea')?.value }));
  if (!rasc.aberto || rasc.texto !== 'rascunho v5 preservado') falha(`V5 perdeu rascunho: ${JSON.stringify(rasc)}`);
  await checarDoisCiclosSemAviso(pagina, 'V5');
  await ctx.close();
}

// ---- V6: 22 -> 20 na pagina 2 com 2 sessoes mantendo P2 aberto com rascunho intacto
{
  const a = await abrir({ clock: true });
  const b = await abrir();
  await a.pagina.goto(baseMatriz + '/pendencias?pagina=2&projeto=v6', { waitUntil: 'networkidle' });
  await b.pagina.goto(baseMatriz + '/pendencias?projeto=v6', { waitUntil: 'networkidle' });
  // Sessao A na pag 2 tem [P2, P1]. Abre P2 e digita texto local nao enviado; abre P1.
  await abrirItem(a.pagina, 'pend-v6-60-2');
  await a.pagina.fill('#pend-v6-60-2 textarea', 'texto local nao enviado');
  await abrirItem(a.pagina, 'pend-v6-60-1');
  // Sessao B responde P10 na pagina 1 (total cai 22 -> 21).
  await abrirItem(b.pagina, 'pend-v6-60-10');
  await enviarTexto(b.pagina, 'pend-v6-60-10', 'ok b p10');
  // Sessao A responde P1 na pagina 2 (total cai 21 -> 20, pagina 2 deixa de existir, P2 sobrevive).
  await enviarTexto(a.pagina, 'pend-v6-60-1', 'ok a p1');
  const f = await foto(a.pagina);
  if (f.url !== '/pendencias?projeto=v6' || f.itens !== 20 || f.nEsp !== '20' || f.vazio || !f.pager.includes('página 1 de 1')) falha(`V6: ${JSON.stringify(f)}`);
  if (f.ids[0] !== 'pend-v6-60-22' || f.ids[19] !== 'pend-v6-60-2' || f.ids.includes('pend-v6-60-10')) falha(`V6 ordem: ${f.ids.join(',')}`);
  const p2 = await a.pagina.evaluate(() => ({ aberto: document.querySelector('#pend-v6-60-2')?.open, texto: document.querySelector('#pend-v6-60-2 textarea')?.value }));
  if (!p2.aberto || p2.texto !== 'texto local nao enviado') falha(`V6 destruiu <details> sobrevivente P2: ${JSON.stringify(p2)}`);
  await checarDoisCiclosSemAviso(a.pagina, 'V6');
  await b.ctx.close();
  await a.ctx.close();
}

// ---- V7: lote parcial (permanece em Atuais) e completo (sai de Atuais)
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(baseMatriz + '/pendencias?projeto=v7', { waitUntil: 'networkidle' });
  const idLote = 'pend-v7-70-2';
  await abrirItem(pagina, idLote);
  await pagina.check(`#${idLote} input[name="item_escopo_a"][value="1"]`);
  await pagina.check(`#${idLote} input[name="item_risco_b"][value="2"]`);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${idLote} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  let f = await foto(pagina);
  if (!f.ids.includes(idLote) || f.nEsp !== '2') falha(`V7 parcial: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(pagina, 'V7 parcial');

  await abrirItem(pagina, idLote);
  await pagina.check(`#${idLote} input[name="item_negocio_c"][value="1"]`);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${idLote} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  f = await foto(pagina);
  if (f.ids.includes(idLote) || f.nEsp !== '1') falha(`V7 completo: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(pagina, 'V7 completo');
  await ctx.close();
}

// ---- R2 Serio 3 (Desktop): Ondas e Pendencias sempre juntos na mesma linha e adjacentes dentro de .abas-fim
async function conferirParDesktop(baseURL, larg, nome) {
  const { ctx, pagina } = await abrir({ w: larg, h: 800 });
  for (const rota of ['/', '/pendencias', '/ondas']) {
    await pagina.goto(baseURL + rota, { waitUntil: 'networkidle' });
    await pagina.evaluate(() => document.fonts.ready);
    const m = await pagina.evaluate(() => {
      const fim = document.querySelector('.abas-fim');
      const ondas = document.querySelector('.abas-fim a[href="/ondas"]');
      const pend = document.querySelector('.abas-fim a[href="/pendencias"]');
      if (!fim || !ondas || !pend) return { ok: false, motivo: 'elemento ausente' };
      const rF = fim.getBoundingClientRect(), rO = ondas.getBoundingClientRect(), rP = pend.getBoundingClientRect();
      return {
        ok: true,
        mesmaLinha: Math.abs(rO.top - rP.top) < 2 && Math.abs(rO.bottom - rP.bottom) < 2,
        adjacentes: Math.abs(rP.left - rO.right) <= 2,
        dentroFim: rO.left >= rF.left - 1 && rP.right <= rF.right + 1,
        semAbasOndas: !document.querySelector('.abas-ondas'),
        rola: document.documentElement.scrollWidth - document.documentElement.clientWidth,
        rO: { l: rO.left, r: rO.right, t: rO.top },
        rP: { l: rP.left, r: rP.right, t: rP.top },
      };
    });
    if (!m.ok || !m.mesmaLinha || !m.adjacentes || !m.dentroFim || !m.semAbasOndas || m.rola > 0) {
      falha(`desktop ${nome} ${rota}@${larg}: ${JSON.stringify(m)}`);
    }
  }
  await ctx.close();
}

await conferirParDesktop(base7, 1280, '7proj');
await conferirParDesktop(base8, 768, '8proj');
await conferirParDesktop(base0, 1280, '0proj');
await conferirParDesktop(base0, 1440, '0proj');
await conferirParDesktop(base1, 1280, '1proj');
await conferirParDesktop(base1, 1440, '1proj');

// ---- R2 Serio 3 / R4 Menor 2 (Mobile 360 e 390): aba ativa sem sobreposicao + elementFromPoint e clique real em Ondas e Pendencias
for (const larg of [360, 390]) {
  const { ctx, pagina } = await abrir({ w: larg, h: 844, mobile: true });
  await pagina.goto(base8 + '/projeto/trabalhe-conosco', { waitUntil: 'networkidle' });
  await pagina.evaluate(() => document.fonts.ready);
  const ativa = await pagina.evaluate(() => {
    const at = document.querySelector('.abas-in a[aria-current="page"]').getBoundingClientRect();
    const fim = document.querySelector('.abas-fim').getBoundingClientRect();
    return { esq: at.left, dir: at.right, fimEsq: fim.left, larg: document.documentElement.clientWidth };
  });
  if (ativa.esq < -1 || ativa.dir > ativa.larg + 1 || ativa.dir > ativa.fimEsq + 1) falha(`mobile@${larg} aba ativa cortada: ${JSON.stringify(ativa)}`);

  await pagina.locator('.abas-fim a[href="/pendencias"]').scrollIntoViewIfNeeded();
  const hit = await pagina.evaluate(() => {
    const testa = (sel) => {
      const el = document.querySelector(sel);
      if (!el) return { ok: false };
      const r = el.getBoundingClientRect();
      const alvo = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
      return { ok: !!alvo && (alvo === el || el.contains(alvo)), esq: r.left, dir: r.right, alt: r.height };
    };
    return {
      ondas: testa('.abas-fim a[href="/ondas"]'),
      pend: testa('.abas-fim a[href="/pendencias"]'),
    };
  });
  if (!hit.ondas.ok || !hit.pend.ok) falha(`mobile@${larg} elementFromPoint: ${JSON.stringify(hit)}`);

  // Clique real em Ondas navega para /ondas.
  await pagina.locator('.abas-fim a[href="/ondas"]').scrollIntoViewIfNeeded();
  await Promise.all([pagina.waitForURL('**/ondas'), pagina.locator('.abas-fim a[href="/ondas"]').click()]);
  // Clique real em Pendencias navega para /pendencias.
  await pagina.locator('.abas-fim a[href="/pendencias"]').scrollIntoViewIfNeeded();
  await Promise.all([pagina.waitForURL('**/pendencias'), pagina.locator('.abas-fim a[href="/pendencias"]').click()]);
  await ctx.close();
}

// ---- R2 Menor 3: .woff2 atrasada nao desfaz rolagem manual feita pelo usuario
{
  const { ctx, pagina } = await abrir({ w: 390, h: 844, mobile: true });
  let soltarFontes;
  const bloqueioFontes = new Promise((r) => { soltarFontes = r; });
  await pagina.route('**/*.woff2', async (rota) => {
    await bloqueioFontes;
    await rota.continue();
  });
  await pagina.goto(base8 + '/projeto/trabalhe-conosco', { waitUntil: 'domcontentloaded' });
  await pagina.waitForSelector('.abas-in a[aria-current="page"]');
  await pagina.waitForTimeout(150);
  // Simula interacao manual do usuario rolando a faixa de volta para o inicio (scrollLeft = 0).
  const antesSoltar = await pagina.evaluate(() => {
    const faixa = document.querySelector('.abas-in');
    const inicial = faixa.scrollLeft;
    faixa.dispatchEvent(new Event('pointerdown', { bubbles: true }));
    faixa.scrollLeft = 0;
    faixa.dispatchEvent(new Event('scroll'));
    return { inicial, aposManual: faixa.scrollLeft };
  });
  soltarFontes();
  await pagina.evaluate(() => document.fonts.ready);
  await pagina.waitForTimeout(250);
  const depoisFontes = await pagina.evaluate(() => document.querySelector('.abas-in').scrollLeft);
  if (antesSoltar.inicial <= 0) falha(`woff2: faixa nao iniciou rolada (${JSON.stringify(antesSoltar)})`);
  if (depoisFontes !== 0) falha(`woff2: document.fonts.ready desfez rolagem manual (scrollLeft=${depoisFontes})`);
  await ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
