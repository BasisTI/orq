// Exercita o template real, inclusive os GETs que saem depois da fila de envios.
import assert from 'node:assert/strict';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const browser = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });
const [base] = process.argv.slice(2);
const pasta = process.env.ORQ_CAPTURAS;
const problemas = [], evidencias = {};
const item = '#pend-nuvem-78-1';
const corpo = '**/p/nuvem/78/1/corpo*';
const projeto = '.abas a[href="/projeto/nuvem"]';
if (pasta) mkdirSync(pasta, { recursive: true });

async function caso(nome, caminho, testar) {
  const p = await browser.newPage({ viewport: { width: 390, height: 844 }, hasTouch: true, reducedMotion: 'reduce' });
  p.setDefaultTimeout(5000);
  p.on('pageerror', e => problemas.push(nome + ' ' + e.message));
  const dados = evidencias[nome] = {};
  try {
    await p.clock.install();
    await p.goto(base + caminho);
    await testar(p, dados);
    dados.ok = true;
  } catch (e) {
    problemas.push(nome + ' ' + e.message.split('\n')[0]);
    dados.ok = false;
  } finally {
    await p.close();
  }
}
const foto = async (p, nome) => {
  if (pasta) await p.screenshot({ path: join(pasta, nome + '.png') });
};
const segurar = async (p, url, resposta) => {
  let liberar;
  const espera = new Promise(resolve => { liberar = resolve; });
  await p.route(url, async r => {
    await espera;
    if (resposta === 'rede') return r.abort();
    if (resposta === '409') return r.fulfill({
      status: 409, contentType: 'text/html', headers: { 'HX-Retarget': 'find .erro', 'HX-Reswap': 'innerHTML' },
      body: '<p>Resposta em conflito.</p>'
    });
    await r.continue();
  }, { times: 1 });
  return liberar;
};
const estado = p => p.locator('#consulta [role=status]');
const interromper = p => p.locator('#consulta').getByText('Interromper');

for (const acao of ['503', 'Escape', 'Interromper']) {
  await caso('M1-' + acao, '/pendencias', async (p, d) => {
    const pend = p.locator(item), resumo = pend.locator('summary').first();
    d.gets = 0;
    p.on('request', r => { if (r.url().includes('/p/nuvem/78/1/corpo')) d.gets++; });
    if (acao === '503') await p.route(corpo, r => r.fulfill({ status: 503 }), { times: 1 });
    const liberar = acao !== '503' && await segurar(p, corpo);
    await resumo.click();
    if (liberar) {
      const botao = pend.getByText('Interromper');
      await botao.waitFor();
      if (acao === 'Escape') await resumo.press('Escape');
      else await botao.click();
      liberar();
    }
    await pend.getByText('Fechar').click();
    await resumo.click();
    await resumo.click();
    await pend.locator('textarea').waitFor({ timeout: 2000 });
    await resumo.click();
    await resumo.click();
    await pend.locator('textarea').waitFor();
    assert.equal(d.gets, 2);
    assert.equal(await pend.locator('[aria-busy=true]').count(), 0);
  });
}

await caso('M2-manual', '/pendencias', async (p, d) => {
  const sel = item + ' > summary';
  const liberar = await segurar(p, '**/pendencias');
  await p.click('#atualizar');
  await interromper(p).waitFor();
  await p.focus(sel);
  assert.equal(await p.locator(sel).getAttribute('id'), null);
  liberar();
  await p.waitForFunction(() => !document.querySelector('#principal [aria-busy=true]'));
  d.foco = await p.evaluate(() => document.activeElement.tagName);
  assert.equal(await p.locator(sel).evaluate(el => document.activeElement === el), true);
});

await caso('M2-automatico', '/onda/1?aba=diario', async (p, d) => {
  const resumo = p.locator('.d-bruto > summary').first();
  await resumo.click();
  await resumo.focus();
  d.evento = await resumo.evaluate(el => el.closest('li').id);
  const sel = '#' + d.evento + ' .d-bruto > summary';
  await p.evaluate(() => { window.anterior = document.querySelector('#principal h1'); });
  await p.clock.fastForward(30500);
  await p.waitForFunction(() => !anterior.isConnected);
  d.foco = await p.evaluate(() => document.activeElement.tagName);
  assert.equal(await p.locator(sel).evaluate(el => document.activeElement === el && el.parentElement.open), true);
  assert.equal(await estado(p).textContent(), '');
});

for (const caminho of ['/', '/pendencias']) {
  await caso('Como ler ' + caminho, caminho, async (p, d) => {
    const resumo = p.locator('.legenda-sum');
    await resumo.click();
    await resumo.focus();
    await resumo.evaluate(el => {
      window.anterior = el;
      document.querySelector('#atualizar').click();
    });
    await p.waitForFunction(() => !anterior.isConnected);
    d.aberta = await resumo.evaluate(el => el.parentElement.open);
    d.foco = await resumo.evaluate(el => el === document.activeElement);
    assert.ok(d.aberta && d.foco);
  });
}

await caso('Recarregar', '/onda/1', async (p, d) => {
  // A mesma estrutura de diário em duas páginas, com a renovação desligada na segunda.
  const sem = '/onda/1?pagina=1';
  d.pedidos = [];
  await p.route('**/onda/1*', async r => {
    const url = r.request().url();
    d.pedidos.push(url.slice(base.length));
    if (url !== base + sem) return r.continue();
    const response = await r.fetch();
    const body = (await response.text()).replace(' data-recarregar', '')
      .replace('<noscript><meta http-equiv="refresh" content="30"></noscript>', '');
    await r.fulfill({ response, body });
  });
  const trocar = async (destino, seletor) => {
    await p.evaluate(href => {
      window.anterior = document.querySelector('#principal h1');
      const a = document.createElement('a');
      a.href = href;
      document.querySelector('#principal').append(a);
      a.click();
    }, destino);
    await p.waitForFunction(() => !anterior.isConnected);
    assert.equal(p.url(), base + destino);
    await p.locator(seletor).waitFor();
  };
  await trocar(sem, '.diario');
  assert.equal(await p.locator('#principal[data-recarregar]').count(), 0);
  await p.clock.fastForward(30500);
  await trocar('/onda/1', '.us-lista');
  assert.deepEqual(d.pedidos, [sem, '/onda/1']);
  await p.evaluate(() => { window.anterior = document.querySelector('#principal h1'); });
  await p.clock.fastForward(30500);
  await p.waitForFunction(() => !anterior.isConnected);
  assert.deepEqual(d.pedidos, [sem, '/onda/1', '/onda/1']);
});

await caso('M3', '/pendencias', async (p, d) => {
  const medir = () => p.locator('#consulta').evaluate(el => {
    const s = getComputedStyle(el);
    return [s.position, s.width, s.height, s.padding];
  });
  d.vazio = await medir();
  await p.route(corpo, r => r.fulfill({ status: 503 }), { times: 1 });
  await p.click(item + ' > summary');
  const aviso = p.locator(item + ' .consulta');
  await aviso.getByText('Fechar').waitFor();
  await aviso.scrollIntoViewIfNeeded();
  await foto(p, 'M3-erro-local');
  d.alturas = await aviso.locator('button').evaluateAll(bs => bs.map(b => b.getBoundingClientRect().height));
  d.texto = await aviso.textContent();
  const liberar = await segurar(p, '**/projeto/nuvem');
  await p.click(projeto);
  await interromper(p).waitFor();
  await foto(p, 'M3-projeto');
  d.faixa = await p.evaluate(() => {
    const faixa = document.querySelector('#consulta').getBoundingClientRect();
    const main = document.querySelector('#principal').getBoundingClientRect();
    return { fim: faixa.bottom, inicioConteudo: main.top, altura: document.querySelector('#consulta button').offsetHeight };
  });
  liberar();
  await p.waitForURL('**/projeto/nuvem');
  d.concluida = await medir();
  assert.deepEqual(d.vazio, ['absolute', '1px', '1px', '0px']);
  assert.deepEqual(d.concluida, d.vazio);
  assert.ok(d.alturas.every(h => h >= 44) && d.faixa.altura >= 44);
  assert.match(d.texto, /novamente\s+Fechar/);
  assert.ok(d.faixa.fim > 0 && d.faixa.fim <= d.faixa.inicioConteudo);
});

await caso('M4', '/maquinas', async (p, d) => {
  await p.evaluate(() => { window.mesma = true; });
  const liberar = await segurar(p, '**/projeto/nuvem');
  const pedido = p.waitForRequest('**/projeto/nuvem');
  await p.locator(projeto).evaluate(el => el.click());
  d.cabecalho = (await pedido).headers()['x-orq-pagina'] || '';
  try {
    assert.equal(d.cabecalho, '1');
    await interromper(p).waitFor();
    d.status = await estado(p).textContent();
  } finally { liberar(); }
  await p.waitForURL('**/projeto/nuvem');
  assert.equal(await p.evaluate(() => window.mesma), true);
});

for (const acao of ['Escape', 'Interromper']) {
  await caso('B1-' + acao, '/', async (p, d) => {
    await p.evaluate(() => scrollTo(0, 420));
    d.antes = await p.evaluate(() => scrollY);
    const liberar = await segurar(p, '**/projeto/nuvem');
    await p.click(projeto);
    await interromper(p).waitFor();
    if (acao === 'Escape') await p.keyboard.press('Escape');
    else await interromper(p).click();
    liberar();
    d.anuncio = await estado(p).textContent();
    assert.equal(d.anuncio, 'Consulta interrompida.');
    assert.equal(await p.locator('#principal [aria-busy=true]').count(), 0);
    assert.equal(p.url(), base + '/');
    d.depois = await p.evaluate(() => scrollY);
    assert.equal(d.depois, d.antes);
  });
}

for (const modo of ['rede', '409']) await caso('B2-' + modo, '/pendencias?aba=historico', async (p, d) => {
  const pend = p.locator('#pend-catalogo-404-1');
  await pend.locator('summary').first().click();
  await pend.getByText('Trocar a resposta').click();
  d.inalterado = await pend.locator('textarea').evaluate(t => t.value === t.defaultValue && t.value === 'ok');
  assert.ok(d.inalterado);
  const liberar = await segurar(p, '**/responder', modo);
  await pend.locator('button[type=submit]').click();
  await p.selectOption('#f-projeto', 'nuvem');
  await p.locator('#espera').getByText(/Aguardando/).waitFor();
  const filtro = p.waitForResponse(r => r.url().includes('/pendencias') && r.url().includes('projeto=nuvem'));
  liberar();
  await filtro;
  await p.locator('#consulta').getByText('Continuar editando').click();
  d.erro = await pend.locator('.erro').textContent();
  assert.match(d.erro, modo === '409' ? /Resposta em conflito/ : /Não foi possível confirmar/);
  assert.equal(await pend.locator('textarea').inputValue(), 'ok');
  assert.equal(await p.inputValue('#f-projeto'), '');
  assert.equal(p.url(), base + '/pendencias?aba=historico');
});

await browser.close();
if (pasta) writeFileSync(join(pasta, 'recuperacao.json'), JSON.stringify(evidencias, null, 2));
console.log(JSON.stringify({ problemas }));
