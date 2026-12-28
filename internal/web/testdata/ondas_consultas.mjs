import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync, writeFileSync } from 'node:fs';
const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
if (process.env.ORQ_CAPTURAS) mkdirSync(process.env.ORQ_CAPTURAS, { recursive: true });
const b = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM });
const base = process.argv[2],
  pasta = process.env.ORQ_CAPTURAS;
const problemas = [],
  resumo = [],
  trace = [];
for (const width of [1440, 390]) {
  const p = await b.newPage({
    viewport: { width, height: width === 390 ? 844 : 900 },
    locale: 'pt-BR',
    hasTouch: width === 390,
  });
  p.setDefaultTimeout(6000);
  const log = (fase, extra = {}) => {
    trace.push({ width, fase, url: p.url(), ...extra });
    if (pasta) writeFileSync(join(pasta, 'ondas.json'), JSON.stringify(trace, null, 2));
  };
  const snap = async (nome) =>
    pasta && p.screenshot({ path: join(pasta, 'ondas-' + width + '-' + nome + '.png') });
  const main = p.locator('#principal'),
    lista = p.locator('.lista-ondas'),
    aviso = p.locator('#consulta'),
    filtro = p.locator('form[action="/ondas"]');
  const status = aviso.locator('[role=status]');
  const campo = (n) => filtro.locator('[name="' + n + '"]');
  const link = (n) => lista.locator('a').filter({ hasText: 'Onda de ' + n });
  const volta = p.locator('.voltar a');
  const livre = async () => {
    await p.waitForFunction(
      () => !document.querySelector('#principal [aria-busy=true],#consulta button,#consulta a'),
    );
    assert.equal(await p.locator('.abas').count(), 1);
    assert.equal(await p.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
  };
  let erro = false,
    gate,
    soltar;
  const atrasar = async (nome, acao, rotulo, final) => {
    gate = new Promise((resolve) => {
      soltar = resolve;
    });
    try {
      await acao();
      await aviso.getByRole('button', { name: 'Interromper' }).waitFor();
      const texto = await status.innerText();
      assert.ok(texto.includes(rotulo), texto);
      assert.equal(await main.locator('[aria-busy=true]').count(), 1);
      const caixa = await aviso.boundingBox();
      assert.ok(caixa.height > 1 && caixa.y >= 0 && caixa.y < 844);
      await snap(nome + '-espera');
      log(nome + ' pendente', { texto, caixa });
    } finally {
      soltar();
      gate = undefined;
    }
    await final();
  };
  const confereFiltro = async () => {
    await lista.waitFor();
    await livre();
    assert.equal(await campo('projeto').inputValue(), 'projeto');
    assert.equal(await campo('inicio').inputValue(), '2020-01-01');
    assert.equal(await campo('fim').inputValue(), '2030-12-31');
    assert.equal(await lista.locator('li').count(), 2);
    assert.equal(await link('gama').count(), 0);
  };
  p.on('pageerror', (e) => problemas.push(e.message));
  p.on('console', (m) => {
    if (m.type() === 'error' && !/Failed to load resource.*(503|400)/.test(m.text()))
      problemas.push(m.text());
  });
  try {
    await p.goto(base + '/');
    await p.route(/\/ondas?(\/\d+)?(\?|$)/, async (r) => {
      const req = r.request();
      log('GET', { destino: req.url(), tipo: req.resourceType(), pagina: req.headers()['x-orq-pagina'] });
      if (gate) await gate;
      if (erro) {
        erro = false;
        await r.fulfill({ status: 503, body: 'indisponível' });
        return;
      }
      await r.continue();
    });
    await atrasar(
      'lista',
      () => p.locator('nav.abas a[href="/ondas"]').click(),
      'Listando histórico de ondas',
      async () => {
        await lista.waitFor();
        await livre();
      },
    );
    assert.equal(await lista.locator('li').count(), 3);
    await campo('projeto').fill('projeto');
    await campo('inicio').fill('2020-01-01');
    await campo('fim').fill('2030-12-31');
    await atrasar(
      'filtro',
      () => campo('projeto').press('Enter'),
      'Listando ondas de projeto',
      async () => {
        await p.waitForURL(/inicio=2020/);
        await confereFiltro();
      },
    );
    await snap('filtrada');
    const urlLista = p.url();
    erro = true;
    await atrasar(
      'erro',
      () => link('alfa').click(),
      'Abrindo onda #1',
      async () => {
        await aviso.getByText('A Central está indisponível.').waitFor();
      },
    );
    assert.equal(await main.locator('[aria-busy=true]').count(), 0);
    assert.equal(p.url(), urlLista);
    assert.equal(await lista.locator('li').count(), 2);
    await snap('503');
    log('503 preservou lista');
    await atrasar(
      'repetir',
      () => aviso.getByText('Tentar novamente').click(),
      'Abrindo onda #1',
      async () => {
        await p.locator('.us-lista').waitFor();
        await livre();
      },
    );
    assert.ok(p.url().includes('origem=ondas'));
    assert.equal(await p.locator('.diario').count(), 0);
    await main.getByText('Histórico parcial', { exact: false }).waitFor();
    await p.locator('.us-sum').click();
    await main.getByText('Total decorrido', { exact: true }).waitFor();
    await snap('encerrada-us');
    erro = true;
    await atrasar(
      'diario-erro',
      () => p.locator('.onda-abas a', { hasText: 'Diário' }).click(),
      'Abrindo diário da onda #1',
      async () => {
        await aviso.getByText('A Central está indisponível.').waitFor();
      },
    );
    assert.equal(await p.locator('.us-lista').count(), 1);
    assert.equal(await p.locator('.diario').count(), 0);
    await atrasar(
      'diario-abrir',
      () => aviso.getByText('Tentar novamente').click(),
      'Abrindo diário da onda #1',
      async () => {
        await p.locator('.diario').waitFor();
        await livre();
      },
    );
    assert.equal(await p.locator('.us-lista').count(), 0);
    await snap('encerrada-diario');
    await atrasar(
      'diario',
      () => p.locator('.pager a').first().click(),
      'página 2',
      async () => {
        await p.locator('.pager').getByText('página 2 de 2').waitFor();
        await livre();
      },
    );
    // Regressão A2: US -> Diário 1 -> Diário 2 -> US; Voltar com 503 -> Fechar -> Voltar vai para Diário 2;
    // e Voltar com 503 -> Tentar novamente restaura Diário 2 preservando Avançar para US e Voltar para Diário 1.
    await p.locator('.onda-abas a', { hasText: 'US da Onda' }).click();
    await p.locator('.us-lista').waitFor();
    await livre();
    const urlUS = p.url();
    erro = true;
    await p.goBack();
    await aviso.getByText('A Central está indisponível.').waitFor();
    assert.equal(await p.locator('.us-lista').count(), 1);
    await p.waitForURL(urlUS);
    await aviso.getByText('Fechar').click();
    await livre();
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    erro = true;
    await p.goBack();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(urlUS);
    await aviso.getByText('Tentar novamente').click();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goBack();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    log('A2 historico preservado apos 503');
    await atrasar('retorno', () => volta.click(), 'Listando ondas de projeto', confereFiltro);
    await atrasar(
      'ativa',
      () => link('beta').click(),
      'Abrindo onda #2',
      async () => {
        await p.locator('.us-lista').waitFor();
        await livre();
      },
    );
    assert.equal(await p.locator('.diario').count(), 0);
    await p.locator('.us-sum').click();
    await main
      .locator('.tempos-us')
      .getByText(/em andamento/)
      .waitFor();
    await snap('ativa-us');
    await p.goBack();
    await confereFiltro();
    log('voltar do navegador');
    await campo('fim').fill('2019-01-01');
    await filtro.locator('button').click();
    await aviso.getByText('Confira os filtros da consulta.').waitFor();
    assert.equal(await main.locator('[aria-busy=true]').count(), 0);
    await aviso.getByText('Fechar').click();
    await livre();
    log('400 real');
    await filtro.getByText('Limpar').click();
    await p.waitForURL(base + '/ondas');
    await livre();
    assert.equal(await campo('inicio').inputValue(), '');
    assert.equal(await lista.locator('li').count(), 3);
    await volta.click();
    await p.waitForURL(base + '/');
    await p.locator('details.onda').filter({ hasText: 'Onda de beta' }).locator('summary.onda-sum').click();
    await p.locator('.onda[open] .onda-meta a').first().click();
    await p.locator('.diario').waitFor();
    await livre();
    assert.ok(p.url().includes('aba=diario'));
    assert.equal(await p.locator('.us-lista').count(), 0);
    assert.equal(await volta.innerText(), 'Central');
    await volta.click();
    await p.waitForURL(base + '/');
    log('abertura direta e volta');
    resumo.push({ aqui: String(width) });
  } catch (e) {
    problemas.push(width + ': ' + e.stack);
    await snap('falha');
    log('falha', { msg: e.message });
  } finally {
    await p.close();
  }
}
await b.close();
console.log(JSON.stringify({ problemas, resumo }));
