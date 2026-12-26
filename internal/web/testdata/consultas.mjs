// GET real em loopback. O atraso fica depois do fetch e ignora o abort de
// propósito, para provar que a identidade (e não a rede) decide a corrida.
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync, writeFileSync } from 'node:fs';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base] = process.argv.slice(2);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });
const pasta = process.env.ORQ_CAPTURAS;
const problemas = [];
const trace = [];
if (pasta) mkdirSync(pasta, { recursive: true });

async function testar(width, height) {
  const p = await navegador.newPage({ viewport: { width, height }, hasTouch: width === 390, reducedMotion: 'reduce' });
  p.setDefaultTimeout(8000);
  p.on('pageerror', e => problemas.push(e.message));
  await p.addInitScript(() => {
    const real = window.fetch;
    const timer = window.setTimeout;
    window.setTimeout = (fn, ms, ...args) => timer(fn, ms === 20000 && window.caso === 'prazo' ? 400 : ms, ...args);
    window.pedidos = [];
    window.avisos = [];
    document.addEventListener('DOMContentLoaded', () => {
      const no = document.querySelector('#consulta');
      new MutationObserver(() => avisos.push(no.textContent)).observe(no, { subtree: true, childList: true });
    });
    window.violacoes = [];
    document.addEventListener('securitypolicyviolation', e => violacoes.push(e.violatedDirective));
    window.fetch = async (url, op) => {
      if (!op?.headers?.['X-Orq-Pagina']) return real(url, op);
      const caso = window.caso;
      const pedido = { url, caso };
      pedidos.push(pedido);
      if (caso === 'rapido') return window.pronta;
      if (caso === 'rede') throw new TypeError();
      if (typeof caso === 'number') return new Response('', { status: caso });
      const r = await real(url, { ...op, signal: undefined });
      if (caso === 'segurar') await new Promise(resolve => { pedido.soltar = resolve; });
      if (caso === 'lento' || caso === 'prazo') await new Promise(resolve => timer(resolve, 2000));
      return r;
    };
  });
  await p.goto(base + '/');
  const estado = p.locator('#consulta');
  const aba = slug => '.abas a[href="/projeto/' + slug + '"]';
  const modo = valor => p.evaluate(v => window.caso = v, valor);
  const livre = () => p.waitForFunction(() => !document.querySelector('#principal [aria-busy=true]') && !document.querySelector('#consulta button, #consulta a'));
  const registrar = async nome => {
    trace.push({ width, nome, ...await p.evaluate(() => ({
      ms: Math.round(performance.now()), caminho: location.pathname + location.search, pedidos: pedidos.length,
      aba: document.querySelector('.abas [aria-current]')?.getAttribute('href'),
      aviso: document.querySelector('#consulta').textContent, ocupado: !!document.querySelector('#principal [aria-busy=true]')
    })) });
    if (pasta && /antes|durante|depois/.test(nome)) await p.screenshot({ path: join(pasta, 'consulta-' + nome + '-' + width + '.png') });
  };
  await p.evaluate(async () => { window.pronta = await fetch(location.href); });
  await modo('rapido');
  await p.click('#atualizar');
  await livre();
  assert.equal(await p.evaluate(() => avisos.some(texto => texto.includes('Interromper'))), false);
  await registrar('rapida');
  for (const [nome, sel] of [['atualizar', '#atualizar'], ['projeto', aba('nuvem')]]) {
    await modo('lento');
    const n = await p.evaluate(() => pedidos.length);
    await registrar(nome + '-antes');
    if (width === 390) await p.tap(sel);
    else await p.press(sel, 'Enter');
    await p.click(sel);
    await estado.getByText('Interromper').waitFor();
    assert.match(await estado.textContent(), nome === 'projeto' ? /ondas de nuvem/ : /Atualizando/);
    assert.equal(await p.evaluate(() => pedidos.length), n + 1);
    await registrar(nome + '-durante');
    await livre();
    await registrar(nome + '-depois');
    for (const caso of [503, 'rede', 'prazo', 404, 401, 'lento']) {
      await modo(caso);
      const alvo = nome === 'projeto' ? aba('catalogo') : sel;
      const url = p.url();
      await p.click(alvo);
      if (caso === 'lento') {
        await estado.getByText('Interromper').waitFor();
        await p.keyboard.press('Escape');
        await livre();
      } else {
        await estado.getByText('Fechar').waitFor();
        assert.match(await estado.textContent(), /indisponível|conexão|esgotado|encontrado|sessão/);
      }
      assert.equal(p.url(), url);
      await registrar(nome + '-' + caso);
      if (caso === 503) {
        await modo('normal');
        await estado.getByText('Tentar novamente').click();
        await livre();
        if (nome === 'projeto') {
          await p.waitForURL('**/projeto/catalogo');
          await p.click(sel);
          await p.waitForURL('**/projeto/nuvem');
        }
      } else if (caso !== 'lento') await estado.getByText('Fechar').click();
    }
  }
  await modo('segurar');
  for (const sel of ['#atualizar', aba('catalogo'), aba('nuvem'), aba('catalogo')]) {
    await p.click(sel);
    await p.waitForFunction(() => !!pedidos.at(-1).soltar);
  }
  await p.evaluate(() => pedidos.at(-3).soltar());
  await estado.getByText('Interromper').waitFor();
  await registrar('antiga-durante');
  await p.evaluate(() => pedidos.at(-1).soltar());
  await p.waitForURL('**/projeto/catalogo');
  await p.evaluate(() => { pedidos.at(-2).soltar(); pedidos.at(-4).soltar(); });
  await livre();
  await registrar('antiga-depois');
  assert.equal(await p.locator('.abas [aria-current]').getAttribute('href'), '/projeto/catalogo');
  await modo('normal');
  const n = await p.evaluate(() => pedidos.length);
  await p.locator('.onda > summary').first().click();
  assert.equal(await p.evaluate(() => pedidos.length), n);
  const diario = p.locator('.onda[open] .onda-meta a').first();
  await modo('lento');
  await diario.click();
  await estado.getByText(/Abrindo diário da onda/).waitFor();
  await registrar('onda-durante');
  await p.waitForURL(/\/onda\/\d+\?aba=diario/);
  await p.locator('.diario').waitFor();
  await modo('normal');
  await p.goBack();
  await p.waitForSelector('#atualizar');
  await p.click('.abas a[href="/pendencias"]');
  await p.waitForSelector('#f-projeto');
  const item = '#pend-nuvem-78-1';
  await p.route('**/corpo*', route => route.fulfill({ status: 503 }), { times: 1 });
  await p.click(item + ' summary');
  await p.locator(item).getByText('Tentar novamente').click();
  await p.fill(item + ' textarea', 'edição local');
  await p.route('**/corpo*', r => r.abort('connectionfailed'), { times: 1 });
  await p.click('#pend-nuvem-78-2 summary');
  await p.locator('#pend-nuvem-78-2').getByText('Tentar novamente').waitFor();
  assert.equal(await p.inputValue(item + ' textarea'), 'edição local');
  await p.locator('#pend-nuvem-78-2').getByText('Tentar novamente').click();
  await p.waitForSelector('#pend-nuvem-78-2 textarea');
  await p.click('#atualizar');
  await livre();
  assert.equal(await p.inputValue(item + ' textarea'), 'edição local');
  await p.selectOption('#f-projeto', 'catalogo');
  await estado.getByText('Continuar editando').click();
  assert.equal(await p.inputValue(item + ' textarea'), 'edição local');
  await p.fill(item + ' textarea', '');
  await p.selectOption('#f-projeto', 'nuvem');
  await p.waitForURL('**/pendencias?projeto=nuvem');
  // Um filtro antigo não pode trocar a lista nem a URL após selecionar outra aba.
  let liberar;
  const portao = new Promise(resolve => { liberar = resolve; });
  await p.route('**/pendencias?*', async r => {
    const resposta = await r.fetch();
    await portao;
    await r.fulfill({ response: resposta });
  }, { times: 1 });
  await p.selectOption('#f-projeto', 'catalogo');
  await estado.getByText(/Filtrando pendências/).waitFor();
  await modo('segurar');
  await p.click(aba('nuvem'));
  await p.waitForFunction(() => !!pedidos.at(-1).soltar);
  liberar();
  await estado.getByText(/Listando ondas/).waitFor();
  await p.evaluate(() => pedidos.at(-1).soltar());
  await p.waitForURL('**/projeto/nuvem');
  await registrar('filtro-aba');
  assert.equal(await p.locator('#vivo').count(), 1);
  assert.deepEqual(await p.evaluate(() => violacoes), []);
  await p.close();
}
try {
  await testar(1440, 900);
  await testar(390, 844);
} finally {
  if (pasta) writeFileSync(join(pasta, 'consultas.json'), JSON.stringify(trace, null, 2));
  await navegador.close();
}
console.log(JSON.stringify({ problemas }));
