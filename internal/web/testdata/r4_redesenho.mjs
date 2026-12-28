// Teste de navegador R4 (go test -tags=browser): prova o redesenho A1 nas variantes V8, V9, V10,
// V11 e a paridade exata Go x JS de composicaoPendenciasDoDom() em Atuais e Historico.
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, ctrl, baseCem] = process.argv.slice(2);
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
  const [resp] = await Promise.all([pagina.waitForResponse((r) => r.url().includes('/vivo')), pagina.clock.runFor(30200)]);
  await pagina.waitForTimeout(200);
  return new URL(resp.url()).searchParams.get('comp');
};

const compDoDom = (pagina) => pagina.evaluate(() => {
  const cont = document.getElementById('pend-conteudo');
  if (!cont) return null;
  const aba = cont.getAttribute('data-aba') === 'historico' ? 'historico' : 'atuais';
  const sec = aba === 'atuais' ? document.getElementById('pend-atuais-sec') : cont;
  const pag = (sec && sec.getAttribute('data-pagina')) || cont.getAttribute('data-pagina') || '1';
  const lista = document.getElementById(aba === 'historico' ? 'lista-hist' : 'lista-esp');
  const itens = [];
  if (lista) {
    for (const d of lista.querySelectorAll(':scope > details.pend')) {
      if (!d.id) continue;
      itens.push(d.id + ':' + (d.getAttribute('data-estado') || '') + ':' + (d.getAttribute('data-versao') || '0'));
    }
  }
  return 'a:' + aba + ';p:' + pag + ';i:' + itens.join(',');
});

const foto = async (pagina) => {
  const f = await pagina.evaluate(() => {
    const ids = [...document.querySelectorAll('#lista-esp > details.pend')].map((p) => p.id);
    return {
      url: location.pathname + location.search,
      itens: ids.length,
      unicos: new Set(ids).size,
      ids,
      nEsp: document.querySelector('#grupo-n-esp')?.textContent.trim(),
      vazio: !document.querySelector('#vazio-esp')?.hidden,
      pager: document.querySelector('#pend-pager')?.textContent.replace(/\s+/g, ' ').trim(),
      aviso: document.querySelector('#aviso-lista')?.textContent.trim(),
      compHidden: document.querySelector('#comp')?.value,
      vivos: document.querySelectorAll('#vivo').length,
      csp: window.__csp,
      htmx: window.__htmx,
    };
  });
  f.compDom = await compDoDom(pagina);
  return f;
};

const checarParidadeESaude = (f, onde) => {
  if (f.itens !== f.unicos) falha(`${onde}: IDs duplicados no DOM (${f.itens} itens, ${f.unicos} unicos): ${f.ids.join(',')}`);
  if (f.compDom !== f.compHidden) falha(`${onde}: paridade Go x JS falhou: dom=${f.compDom} hidden=${f.compHidden}`);
  if (f.vivos !== 1) falha(`${onde}: ${f.vivos} #vivo`);
  if (f.csp.length) falha(`${onde}: CSP ${JSON.stringify(f.csp)}`);
  if (f.htmx.length) falha(`${onde}: htmx ${JSON.stringify(f.htmx)}`);
};

const checarDoisCiclosSemAviso = async (pagina, onde) => {
  for (const n of [1, 2]) {
    const compEnviado = await ciclo(pagina);
    const f = await foto(pagina);
    if (compEnviado !== f.compDom) falha(`${onde} ciclo ${n}: /vivo nao enviou comp do DOM real: enviado=${compEnviado} dom=${f.compDom}`);
    if (f.aviso) falha(`${onde} ciclo ${n}: aviso falso no /vivo: ${f.aviso}`);
    checarParidadeESaude(f, `${onde} ciclo ${n}`);
  }
};

const abrirItem = async (pagina, id) => {
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/corpo')), pagina.click(`#${id} > summary`)]);
  await pagina.waitForSelector(`#${id} form`);
};

const enviarTexto = async (pagina, id, texto) => {
  await pagina.fill(`#${id} textarea`, texto);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${id} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
};

// ---- Paridade Go x JS em Historico (alem dos testes de Atuais abaixo)
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(base + '/pendencias?aba=historico&projeto=retida', { waitUntil: 'networkidle' });
  const p = {
    hidden: await pagina.evaluate(() => document.querySelector('#comp')?.value),
    dom: await compDoDom(pagina),
  };
  if (!p.dom || p.dom !== p.hidden) falha(`paridade Historico inicial: dom=${p.dom} hidden=${p.hidden}`);
  const compVivo = await ciclo(pagina);
  if (compVivo !== p.dom) falha(`paridade Historico /vivo: enviado=${compVivo} dom=${p.dom}`);
  await ctx.close();
}

// ---- V8a (saida/10): A digita em P1, chegam P21 e P22 empurrando P1 para pag 2, A envia P10 e depois P11.
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(base + '/pendencias?projeto=saida', { waitUntil: 'networkidle' });
  checarParidadeESaude(await foto(pagina), 'V8a inicial');
  await abrirItem(pagina, 'pend-saida-10-1');
  await pagina.fill('#pend-saida-10-1 textarea', 'texto local em P1 que vai para pag 2');
  await abrirItem(pagina, 'pend-saida-10-10');
  const r1 = await fetch(`${ctrl}/nova?proj=saida&ref=10&qtd=2`);
  if (!r1.ok) falha(`V8a ctrl nova: ${r1.status}`);
  await enviarTexto(pagina, 'pend-saida-10-10', 'ok p10');
  let f = await foto(pagina);
  if (f.itens !== 20 || f.nEsp !== '21' || f.ids.includes('pend-saida-10-1') || f.ids.includes('pend-saida-10-10')) falha(`V8a apos P10: ${JSON.stringify(f)}`);
  if (f.ids[0] !== 'pend-saida-10-22' || f.ids[19] !== 'pend-saida-10-2') falha(`V8a ordem apos P10: ${f.ids.join(',')}`);
  const temSeloFalso = await pagina.evaluate(() => !!document.querySelector('[data-desatualizada]'));
  if (temSeloFalso) falha('V8a marcou item com selo falso de desatualizada');
  await checarDoisCiclosSemAviso(pagina, 'V8a apos P10');

  // Envia P11: P1 volta para a pagina 1 uma unica vez (zero duplicata).
  await abrirItem(pagina, 'pend-saida-10-11');
  await enviarTexto(pagina, 'pend-saida-10-11', 'ok p11');
  f = await foto(pagina);
  if (f.itens !== 20 || f.nEsp !== '20' || f.ids[19] !== 'pend-saida-10-1') falha(`V8a apos P11: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(pagina, 'V8a apos P11');
  await ctx.close();
}

// ---- V8b (retida/10): 3 itens; A digita em P3; B responde P3; A envia P2 e depois P1 -> lista vazia real sem P3 residual.
{
  const a = await abrir({ clock: true });
  const b = await abrir();
  await a.pagina.goto(base + '/pendencias?projeto=retida', { waitUntil: 'networkidle' });
  await b.pagina.goto(base + '/pendencias?projeto=retida', { waitUntil: 'networkidle' });
  await abrirItem(a.pagina, 'pend-retida-10-3');
  await a.pagina.fill('#pend-retida-10-3 textarea', 'texto local em P3');
  await abrirItem(a.pagina, 'pend-retida-10-2');
  // B responde P3.
  await abrirItem(b.pagina, 'pend-retida-10-3');
  await enviarTexto(b.pagina, 'pend-retida-10-3', 'b respondeu p3');
  // A envia P2.
  await enviarTexto(a.pagina, 'pend-retida-10-2', 'a respondeu p2');
  let f = await foto(a.pagina);
  if (f.itens !== 1 || f.nEsp !== '1' || f.ids.join(',') !== 'pend-retida-10-1') falha(`V8b apos P2: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(a.pagina, 'V8b apos P2');
  // A envia P1 -> total 0, vazio visivel, zero cartoes residuais.
  await abrirItem(a.pagina, 'pend-retida-10-1');
  await enviarTexto(a.pagina, 'pend-retida-10-1', 'a respondeu p1');
  f = await foto(a.pagina);
  if (f.itens !== 0 || f.nEsp !== '0' || !f.vazio) falha(`V8b apos P1: ${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(a.pagina, 'V8b apos P1');
  await b.ctx.close();
  await a.ctx.close();
}

// ---- V9 (borda/15): lote P2 (3 decisoes) empurrado para pag 2 por P21/P22; A envia P2 parcial e depois P15.
{
  const { ctx, pagina } = await abrir({ clock: true });
  await pagina.goto(base + '/pendencias?projeto=borda', { waitUntil: 'networkidle' });
  const idLote = 'pend-borda-15-2';
  await abrirItem(pagina, idLote);
  await pagina.check(`#${idLote} input[name="item_escopo_a"][value="1"]`);
  await pagina.check(`#${idLote} input[name="item_risco_b"][value="2"]`);
  const rNova = await fetch(`${ctrl}/nova?proj=borda&ref=15&qtd=2`);
  if (!rNova.ok) falha(`V9 ctrl nova: ${rNova.status}`);
  await Promise.all([pagina.waitForResponse((r) => r.url().includes('/responder')), pagina.click(`#${idLote} button[type=submit]`)]);
  await pagina.waitForTimeout(250);
  let f = await foto(pagina);
  if (f.itens !== 20 || f.nEsp !== '22' || f.ids.includes(idLote)) falha(`V9 apos lote parcial deslocado: ${JSON.stringify(f)}`);
  if (f.ids[0] !== 'pend-borda-15-22' || f.ids[19] !== 'pend-borda-15-3') falha(`V9 ordem apos parcial: ${f.ids.join(',')}`);
  await checarDoisCiclosSemAviso(pagina, 'V9 apos parcial');

  // Responde P15: P2 (v1) entra na pagina 1 uma unica vez.
  await abrirItem(pagina, 'pend-borda-15-15');
  await enviarTexto(pagina, 'pend-borda-15-15', 'ok p15');
  f = await foto(pagina);
  const verP2 = await pagina.evaluate(() => document.querySelector('#pend-borda-15-2')?.getAttribute('data-versao'));
  if (f.itens !== 20 || f.nEsp !== '21' || f.ids[19] !== idLote || verP2 !== '1') falha(`V9 apos P15: verP2=${verP2} f=${JSON.stringify(f)}`);
  await checarDoisCiclosSemAviso(pagina, 'V9 apos P15');
  await ctx.close();
}

// ---- V10 (externo/15): A abre lote P2 (v0) sem editar; B responde 2 itens (v1); /vivo detecta mudanca de versao;
// depois A envia P15 e P2 na tela de A ja traz v1 atualizada (com A e B marcados ao abrir /corpo).
{
  const a = await abrir({ clock: true });
  const b = await abrir();
  await a.pagina.goto(base + '/pendencias?projeto=externo', { waitUntil: 'networkidle' });
  await b.pagina.goto(base + '/pendencias?projeto=externo', { waitUntil: 'networkidle' });
  const idLote = 'pend-externo-15-2';
  await abrirItem(a.pagina, idLote);
  // B responde 2 itens de P2 (v0 -> v1).
  await abrirItem(b.pagina, idLote);
  await b.pagina.check(`#${idLote} input[name="item_escopo_a"][value="1"]`);
  await b.pagina.check(`#${idLote} input[name="item_risco_b"][value="2"]`);
  await Promise.all([b.pagina.waitForResponse((r) => r.url().includes('/responder')), b.pagina.click(`#${idLote} button[type=submit]`)]);
  await b.pagina.waitForTimeout(200);

  // Sem POST de A, o /vivo envia data-versao=0 do DOM real e o servidor detecta divergencia (v1).
  const compAntes = await ciclo(a.pagina);
  const fAntes = await foto(a.pagina);
  if (!compAntes?.includes('pend-externo-15-2:aberta:0')) falha(`V10 /vivo nao enviou versao 0 do DOM real: ${compAntes}`);
  if (!fAntes.aviso?.startsWith('A lista mudou')) falha(`V10 /vivo nao detectou mudanca externa de versao: ${JSON.stringify(fAntes.aviso)}`);

  // Agora A envia P15: a secao OOB substitui P2 (v0 != v1), atualizando P2 para data-versao="1".
  await abrirItem(a.pagina, 'pend-externo-15-15');
  await enviarTexto(a.pagina, 'pend-externo-15-15', 'ok p15');
  const fDepois = await foto(a.pagina);
  const infoP2 = await a.pagina.evaluate(() => {
    const el = document.querySelector('#pend-externo-15-2');
    return { aberto: el?.open, versao: el?.getAttribute('data-versao') };
  });
  if (infoP2.versao !== '1' || infoP2.aberto) falha(`V10 P2 nao foi atualizado para v1 fechado: ${JSON.stringify(infoP2)}`);
  checarParidadeESaude(fDepois, 'V10 apos P15');
  // Abrir P2 agora carrega /corpo com A e B ja respondidos v1.
  await abrirItem(a.pagina, idLote);
  const legendas = await a.pagina.evaluate(() => [...document.querySelectorAll('#pend-externo-15-2 legend')].map((l) => l.textContent.trim()));
  if (!legendas.some((l) => l.includes('escopo_a') && l.includes('respondido v1')) || !legendas.some((l) => l.includes('risco_b') && l.includes('respondido v1'))) {
    falha(`V10 /corpo de P2 nao refletiu v1: ${JSON.stringify(legendas)}`);
  }
  await checarDoisCiclosSemAviso(a.pagina, 'V10 apos P15');
  await b.ctx.close();
  await a.ctx.close();
}

// ---- V11 (contador-cem-em-360): 100 pendencias abertas (badge "100") a 360x844 e 390x844 sem sobreposicao.
for (const larg of [360, 390]) {
  const { ctx, pagina } = await abrir({ w: larg, h: 844, mobile: true });
  await pagina.goto(baseCem + '/projeto/trabalhe-conosco', { waitUntil: 'networkidle' });
  await pagina.evaluate(() => document.fonts.ready);
  const m = await pagina.evaluate(() => {
    const fim = document.querySelector('.abas-fim');
    const at = document.querySelector('.abas-in a[aria-current="page"]');
    const badge = document.querySelector('#aba-n-pendencias')?.textContent.trim();
    const rF = fim.getBoundingClientRect(), rA = at.getBoundingClientRect();
    const intersec = Math.max(0, Math.min(rA.right, rF.right) - Math.max(rA.left, rF.left));
    const alvoBorda = document.elementFromPoint(Math.min(rA.right - 2, document.documentElement.clientWidth - 2), rA.top + rA.height / 2);
    const alvos = [...document.querySelectorAll('.abas-in a')].map((e) => e.getBoundingClientRect().height);
    return {
      badge,
      posFim: getComputedStyle(fim).position,
      rolaPagina: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      ativaDentro: rA.left >= -1 && rA.right <= document.documentElement.clientWidth + 1,
      intersec,
      bordaNaAtiva: !!alvoBorda && (alvoBorda === at || at.contains(alvoBorda)),
      minAlt: Math.min(...alvos),
    };
  });
  if (m.badge !== '100' || m.posFim !== 'static' || m.rolaPagina > 0 || !m.ativaDentro || m.intersec > 0 || !m.bordaNaAtiva || m.minAlt < 44) {
    falha(`V11@${larg}: ${JSON.stringify(m)}`);
  }
  // Rola ate o fim e clica de verdade em Ondas e Pendencias.
  await pagina.locator('.abas-fim a[href="/ondas"]').scrollIntoViewIfNeeded();
  await Promise.all([pagina.waitForURL('**/ondas'), pagina.locator('.abas-fim a[href="/ondas"]').click()]);
  await pagina.locator('.abas-fim a[href="/pendencias"]').scrollIntoViewIfNeeded();
  await Promise.all([pagina.waitForURL('**/pendencias'), pagina.locator('.abas-fim a[href="/pendencias"]').click()]);
  await ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ problemas }));
process.exit(problemas.length ? 1 : 0);
