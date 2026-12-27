import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync, writeFileSync } from 'node:fs';
const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
if (process.env.ORQ_CAPTURAS) mkdirSync(process.env.ORQ_CAPTURAS, { recursive: true });
const b = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM });
const base = process.argv[2],
  pasta = process.env.ORQ_CAPTURAS,
  problemas = [],
  resumo = [];
await Promise.all(
  [
    [390, 1],
    [390, 2],
    [1440, 1],
    [1440, 2],
  ].map(async ([width, id]) => {
    const p = await b.newPage({ viewport: { width, height: width === 390 ? 844 : 900 } });
    p.setDefaultTimeout(7000);
    const url = '/ondas?pagina_lista=2&projeto=projeto';
    await p.goto(base + '/ondas?projeto=projeto');
    await p.locator('.pager a').click();
    await p.waitForURL(base + url);
    const alfa = p.locator('.lista-ondas a').filter({ hasText: 'Onda de alfa' });
    await alfa.click();
    await p.waitForURL(/onda\/1\?/);
    await p.locator('.voltar a').click();
    await p.waitForURL(base + url);
    await alfa.click();
    await p.waitForURL(/onda\/1\?/);
    await p.goBack();
    await alfa.waitFor();
    assert.equal(p.url(), base + url);

    await p
      .locator('.lista-ondas a')
      .filter({ hasText: 'Onda de ' + (id === 1 ? 'alfa' : 'beta') })
      .click();
    await p.locator('#calculo-tempos').waitFor();
    assert.equal(
      await p.locator('#principal').evaluate((el) => el.hasAttribute('data-recarregar')),
      id === 2,
    );
    await p.locator('.us-sum').click();
    await p.locator('.calculo-tempos summary').focus();
    await p.keyboard.press('Enter');
    await p.locator('.calculo-tempos[open]').waitFor();
    assert.equal(await p.evaluate(() => document.activeElement.matches('.calculo-tempos summary')), true);
    const anterior = await p.locator('#calculo-tempos').elementHandle();
    const t = Date.now(),
      pedidos = [],
      pedidosDiario = [];
    p.on('request', (r) => {
      const u = new URL(r.url());
      if (u.pathname === '/onda/' + id) {
        pedidos.push(Date.now() - t);
        if (u.searchParams.get('aba') === 'diario') pedidosDiario.push(u.href);
      }
    });
    await p.waitForTimeout(33000);
    const x = await p.evaluate(() => ({
      us: !!document.querySelector('.us[open]'),
      legenda: !!document.querySelector('.calculo-tempos[open]'),
      foco: document.activeElement.matches('.calculo-tempos summary'),
      ocupado: !!document.querySelector('[aria-busy=true]'),
      diario: !!document.querySelector('.diario'),
    }));
    const trocou = await anterior.evaluate((el) => !el.isConnected);
    resumo.push({ aqui: p.url(), width, id, pedidos, pedidosDiario, trocou, ...x });
    if (trocou !== (id === 2) || pedidos.some((ms) => ms < 27000))
      problemas.push('Renovação inesperada ' + JSON.stringify({ width, id, pedidos, trocou }));
    if (pedidosDiario.length > 0 || x.diario)
      problemas.push('Diário carregado na renovação da aba US ' + JSON.stringify({ width, id, pedidosDiario }));
    if (!x.us || !x.legenda || !x.foco || x.ocupado || pedidos.length !== (id === 1 ? 0 : 1))
      problemas.push('estado após 33s em ' + width);
    if (pasta) await p.screenshot({ path: join(pasta, 'timer-depois-' + id + '-' + width + '.png') });
    await p.close();
  }),
);
if (pasta) writeFileSync(join(pasta, 'timer-depois.json'), JSON.stringify(resumo, null, 2));
await b.close();
console.log(JSON.stringify({ problemas, resumo }));
