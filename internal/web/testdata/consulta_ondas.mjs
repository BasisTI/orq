// A lista compacta é simulada. O detalhe e o retorno à Central são reais.
import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync } from 'node:fs';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base] = process.argv.slice(2);
const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });
const problemas = [];
try {
  const p = await navegador.newPage({ viewport: { width: 390, height: 844 }, reducedMotion: 'reduce' });
  p.setDefaultTimeout(10000);
  p.on('pageerror', e => problemas.push(e.message));
  await p.goto(base + '/');
  const { html, recorte } = await p.evaluate(() => {
    const modelo = document.documentElement.cloneNode(true);
    modelo.querySelector('.abas').remove();
    const main = modelo.querySelector('#principal');
    const recorte = main.dataset.recorte;
    main.dataset.recorte = '';
    main.innerHTML = '<div><h1>Histórico de ondas</h1><form action="/ondas" method="get"><label>Projeto<input name="projeto"></label><button>Filtrar</button></form><a href="/onda/1?origem=ondas">Abrir onda</a></div>';
    if (!document.querySelector('a[href="/ondas"]')) {
      const a = document.createElement('a');
      a.href = '/ondas';
      a.textContent = 'Histórico de ondas';
      document.querySelector('#principal').prepend(a);
    }
    return { html: '<!doctype html>' + modelo.outerHTML, recorte };
  });
  const urls = [];
  await p.route(/\/ondas(\?|$)/, async r => {
    urls.push(r.request().url());
    if (urls.length === 2) await new Promise(resolve => setTimeout(resolve, 2000));
    await r.fulfill({ contentType: 'text/html', headers: { 'X-Orq-Recorte': recorte }, body: html });
  });
  await p.getByRole('link', { name: 'Histórico de ondas' }).click();
  await p.fill('input[name=projeto]', 'catalogo');
  await p.press('input[name=projeto]', 'Enter');
  await p.getByText(/Listando ondas de catalogo/).waitFor();
  if (process.env.ORQ_CAPTURAS) {
    mkdirSync(process.env.ORQ_CAPTURAS, { recursive: true });
    await p.screenshot({ path: join(process.env.ORQ_CAPTURAS, 'consulta-ondas-filtro-390.png') });
  }
  await p.waitForURL('**/ondas?projeto=catalogo');
  assert.deepEqual(urls, [base + '/ondas', base + '/ondas?projeto=catalogo']);
  await p.getByRole('link', { name: 'Abrir onda' }).click();
  await p.waitForSelector('.us-lista');
  assert.equal(await p.locator('.abas').count(), 1);
  await p.goBack();
  await p.waitForSelector('form[action="/ondas"]');
  assert.equal(await p.locator('.abas').count(), 0);
  assert.equal(await p.locator('[aria-busy=true]').count(), 0);
} finally {
  await navegador.close();
}
console.log(JSON.stringify({ problemas }));
