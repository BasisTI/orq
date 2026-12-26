import assert from 'node:assert/strict';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync, writeFileSync } from 'node:fs';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, id] = process.argv.slice(2);
const pasta = process.env.ORQ_CAPTURAS;
if (pasta) mkdirSync(pasta, { recursive: true });
const b = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });
const problemas = [];
const resumo = [];
const logItens = [];

for (const width of [1440, 390]) {
  const p = await b.newPage({
    viewport: { width, height: width === 390 ? 844 : 900 },
    locale: 'pt-BR',
    hasTouch: width === 390,
    reducedMotion: 'reduce',
  });
  p.setDefaultTimeout(8000);
  const aviso = p.locator('#consulta');
  const abaUS = p.locator('.onda-abas a', { hasText: 'US da Onda' });
  const abaDiario = p.locator('.onda-abas a', { hasText: 'Diário' });
  const voltarLista = p.locator('.voltar a');
  const livre = () => p.waitForFunction(() => !document.querySelector('#principal [aria-busy=true],#consulta button,#consulta a'));
  const reg = (regra, extra = {}) => logItens.push({ width, regra, url: p.url(), ...extra });

  let proximoStatus = 0;
  let atrasoMs = 0;
  let gates = [];
  let gets = [];
  p.on('pageerror', e => problemas.push(`${width}: pageerror ${e.message}`));
  p.on('console', m => {
    if (m.type() === 'error' && !/Failed to load resource.*503/.test(m.text()))
      problemas.push(`${width}: console.error ${m.text()}`);
  });
  await p.route(/\/ondas?(\/\d+)?(\?|$)/, async r => {
    const req = r.request();
    if (!req.headers()['x-orq-pagina']) return r.continue();
    const u = req.url();
    gets.push(u);
    if (gates.length) {
      const g = gates.shift();
      await g.espera;
    } else if (atrasoMs > 0) {
      await new Promise(res => setTimeout(res, atrasoMs));
    }
    if (proximoStatus) {
      const st = proximoStatus;
      proximoStatus = 0;
      return r.fulfill({ status: st, body: 'indisponível' });
    }
    await r.continue();
  });
  const enfileirarGate = () => {
    let soltar;
    const espera = new Promise(res => { soltar = res; });
    const g = { espera, soltar };
    gates.push(g);
    return g;
  };
  const abrirPilha = async () => {
    await p.goto(`${base}/onda/${id}?origem=ondas&projeto=projeto`);
    await p.locator('.us-lista').waitFor();
    const urlUS = p.url();
    await abaDiario.click();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    const urlD1 = p.url();
    await p.locator('.pager a').first().click();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    const urlD2 = p.url();
    await abaUS.click();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlUS);
    return { urlUS, urlD1, urlD2 };
  };

  try {
    // H1: US -> Diário 1 -> Diário 2 -> US; Voltar/Avançar e reload preservam URL, seleção, página e filtros.
    const { urlUS, urlD1, urlD2 } = await abrirPilha();
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    assert.equal(p.url(), urlD2);
    assert.equal(await abaDiario.getAttribute('aria-current'), 'page');
    await p.reload();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    assert.equal(p.url(), urlD2);
    await p.goBack();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    assert.equal(p.url(), urlD1);
    await p.goForward();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlUS);
    assert.equal(await abaUS.getAttribute('aria-current'), 'page');
    await p.reload();
    await p.locator('.us-lista').waitFor();
    assert.equal(p.url(), urlUS);
    reg('H1', { ok: true });

    // H2: Voltar e Avançar com 503, Interromper, Fechar e Tentar novamente.
    const h2 = await abrirPilha();
    // Voltar com 503 -> Fechar -> Voltar vai para Diário 2
    proximoStatus = 503;
    await p.goBack();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(h2.urlUS);
    await aviso.getByText('Fechar').click();
    await livre();
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    // Inverso: Avançar (Diário 2 -> US) com 503 -> Fechar -> Avançar vai para US
    proximoStatus = 503;
    await p.goForward();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(h2.urlD2);
    await aviso.getByText('Fechar').click();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), h2.urlUS);
    // Voltar com 503 -> Tentar novamente -> Avançar restaura US
    proximoStatus = 503;
    await p.goBack();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(h2.urlUS);
    await aviso.getByText('Tentar novamente').click();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    // Inverso: Avançar com 503 -> Tentar novamente -> Voltar restaura Diário 2
    proximoStatus = 503;
    await p.goForward();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(h2.urlD2);
    await aviso.getByText('Tentar novamente').click();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), h2.urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    // Interromper direto durante Voltar lento
    atrasoMs = 600;
    await p.goBack();
    await aviso.getByRole('button', { name: 'Interromper' }).waitFor();
    await aviso.getByRole('button', { name: 'Interromper' }).click();
    atrasoMs = 0;
    await livre();
    await p.waitForURL(h2.urlUS);
    assert.equal(await p.locator('.us-lista').count(), 1);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    reg('H2', { ok: true });

    // H3a (A4 exato): Voltar lento -> clicar "Histórico de ondas" -> Interromper -> reload mantém US e Voltar vai para Diário 2.
    const h3a = await abrirPilha();
    atrasoMs = 700;
    await p.goBack();
    await aviso.getByText(/Abrindo diário da onda/).waitFor();
    await voltarLista.click();
    await aviso.getByText(/Listando ondas de projeto/).waitFor();
    await aviso.getByRole('button', { name: 'Interromper' }).click();
    atrasoMs = 0;
    await livre();
    await p.waitForTimeout(800);
    assert.equal(p.url(), h3a.urlUS);
    assert.equal(await abaUS.getAttribute('aria-current'), 'page');
    assert.equal(await p.locator('.us-lista').count(), 1);
    await p.reload();
    await p.locator('.us-lista').waitFor();
    assert.equal(p.url(), h3a.urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    reg('H3a-A4-interromper', { ok: true });

    // H3b: Voltar lento -> clicar Diário -> 503 -> Fechar -> reload mantém US e Voltar vai para Diário 2.
    const h3b = await abrirPilha();
    const gVoltar1 = enfileirarGate();
    await p.goBack();
    await aviso.getByText(/Abrindo diário da onda/).waitFor();
    proximoStatus = 503;
    await abaDiario.click();
    await aviso.getByText('A Central está indisponível.').waitFor();
    gVoltar1.soltar();
    assert.equal(p.url(), h3b.urlUS);
    assert.equal(await p.locator('.us-lista').count(), 1);
    await aviso.getByText('Fechar').click();
    await livre();
    await p.reload();
    await p.locator('.us-lista').waitFor();
    assert.equal(p.url(), h3b.urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    reg('H3b-A4-503-fechar', { ok: true });

    // H3c: Voltar lento -> clicar Diário -> 503 -> Tentar novamente -> pilha preserva US e Diário 2 no Voltar.
    const h3c = await abrirPilha();
    const gVoltar2 = enfileirarGate();
    await p.goBack();
    await aviso.getByText(/Abrindo diário da onda/).waitFor();
    proximoStatus = 503;
    await abaDiario.click();
    await aviso.getByText('A Central está indisponível.').waitFor();
    gVoltar2.soltar();
    await aviso.getByText('Tentar novamente').click();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    assert.equal(p.url(), h3c.urlD1);
    await p.goBack();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), h3c.urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    assert.equal(p.url(), h3c.urlD2);
    reg('H3c-A4-503-retry', { ok: true });

    // H3d: Voltar lento -> clicar "Histórico de ondas" -> sucesso parte da posição original US, preservando US e Diário 2.
    const h3d = await abrirPilha();
    const gVoltar3 = enfileirarGate();
    await p.goBack();
    await aviso.getByText(/Abrindo diário da onda/).waitFor();
    await voltarLista.click();
    await p.locator('form[action="/ondas"]').waitFor();
    await livre();
    gVoltar3.soltar();
    assert.ok(p.url().includes('/ondas?projeto=projeto'));
    await p.goBack();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), h3d.urlUS);
    await p.goBack();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    assert.equal(p.url(), h3d.urlD2);
    reg('H3d-A4-sucesso', { ok: true });

    // H4: Travessias sobrepostas (Voltar 2x rápido) + clique repetido sem duplicação.
    const h4 = await abrirPilha();
    const g1 = enfileirarGate();
    const g2 = enfileirarGate();
    await p.goBack();
    await p.goBack();
    g2.soltar();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    assert.equal(p.url(), h4.urlD1);
    // Resposta tardia da primeira travessia não sobrescreve a tela.
    g1.soltar();
    await p.waitForTimeout(150);
    assert.equal(p.url(), h4.urlD1);
    assert.equal(await p.locator('.pager').getByText('página 1 de 2').count(), 1);
    await p.goForward();
    await p.locator('.pager').getByText('página 2 de 2').waitFor();
    await livre();
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), h4.urlUS);
    // Clique repetido na mesma aba lenta dispara apenas 1 GET.
    gets = [];
    const gDup = enfileirarGate();
    await abaDiario.click();
    await abaDiario.click();
    await p.waitForTimeout(100);
    assert.equal(gets.length, 1);
    gDup.soltar();
    await p.locator('.pager').getByText('página 1 de 2').waitFor();
    await livre();
    reg('H4-sobrepostas-duplicado', { ok: true });

    // H4-A5: "Pular para o conteúdo" (#principal) via Tab+Enter preserva renovação de 30s nas duas abas,
    // foco, URL, Voltar/Avançar, clique de aba após fragmento e controles com 503 e Interromper.
    for (const aba of ['us', 'diario']) {
      const pA5 = await b.newPage({
        viewport: { width, height: width === 390 ? 844 : 900 },
        locale: 'pt-BR',
        hasTouch: width === 390,
        reducedMotion: 'reduce',
      });
      pA5.setDefaultTimeout(8000);
      pA5.on('pageerror', e => problemas.push(`${width}/A5-${aba}: pageerror ${e.message}`));
      pA5.on('console', m => {
        if (m.type() === 'error' && !/Failed to load resource.*503/.test(m.text()))
          problemas.push(`${width}/A5-${aba}: console.error ${m.text()}`);
      });
      try {
        await pA5.clock.install();
        const pedidosA5 = [];
        await pA5.route(/\/onda\/\d+(\?|$)/, async r => {
          const req = r.request();
          if (req.headers()['x-orq-pagina']) pedidosA5.push(req.url());
          await r.continue();
        });
        const destino = aba === 'diario'
          ? `${base}/onda/${id}?aba=diario&origem=ondas&projeto=projeto`
          : `${base}/onda/${id}?origem=ondas&projeto=projeto`;
        await pA5.goto(destino);
        await pA5.locator(aba === 'diario' ? '.diario' : '.us-lista').waitFor();
        await pA5.keyboard.press('Tab');
        assert.equal(await pA5.evaluate(() => document.activeElement?.matches('a.pular[href="#principal"]')), true);
        await pA5.keyboard.press('Enter');
        await pA5.waitForURL(destino + '#principal');
        // Duas renovações de 30s após #principal
        for (let ciclo = 1; ciclo <= 2; ciclo++) {
          await pA5.evaluate(() => { window.__h1 = document.querySelector('#principal h1'); });
          await pA5.clock.fastForward(30500);
          await pA5.waitForFunction(() => !window.__h1.isConnected);
          assert.equal(pA5.url(), destino + '#principal');
          assert.equal(await pA5.locator(aba === 'diario' ? '.diario' : '.us-lista').count(), 1);
          assert.equal(await pA5.locator('.onda-abas a[aria-current="page"]').innerText(), aba === 'diario' ? 'Diário' : 'US da Onda');
        }
        assert.equal(pedidosA5.length, 2);
        if (aba === 'us') {
          assert.equal(pedidosA5.some(u => u.includes('aba=diario')), false);
        } else {
          assert.equal(pedidosA5.every(u => u.includes('aba=diario')), true);
        }
        reg(`H4-A5-renovacao-${aba}`, { ok: true, pedidos: pedidosA5.length, url: pA5.url() });
      } finally {
        await pA5.close();
      }
    }

    // H4-A5 histórico: US -> Tab+Enter #principal -> clique Diário -> Voltar/Avançar + controles 503 e Interromper.
    const urlBaseA5 = `${base}/onda/${id}?origem=ondas&projeto=projeto`;
    await p.goto(urlBaseA5);
    await p.locator('.us-lista').waitFor();
    await p.keyboard.press('Tab');
    assert.equal(await p.evaluate(() => document.activeElement?.matches('a.pular[href="#principal"]')), true);
    await p.keyboard.press('Enter');
    await p.waitForURL(urlBaseA5 + '#principal');
    const urlFrag = p.url();
    await abaDiario.click();
    await p.locator('.diario').waitFor();
    await livre();
    const urlDiarioA5 = p.url();
    assert.ok(urlDiarioA5.includes('aba=diario'));
    // Voltar (Diário -> US#principal -> US) e Avançar (US -> US#principal -> Diário)
    await p.goBack();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlFrag);
    await p.goBack();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlBaseA5);
    await p.goForward();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlFrag);
    await p.goForward();
    await p.locator('.diario').waitFor();
    await livre();
    assert.equal(p.url(), urlDiarioA5);
    // Controle com 503 em Voltar para entrada de fragmento + Tentar novamente + Avançar
    proximoStatus = 503;
    await p.goBack();
    await aviso.getByText('A Central está indisponível.').waitFor();
    await p.waitForURL(urlDiarioA5);
    await aviso.getByText('Tentar novamente').click();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlFrag);
    await p.goForward();
    await p.locator('.diario').waitFor();
    await livre();
    assert.equal(p.url(), urlDiarioA5);
    // Controle com Interromper em Voltar lento para entrada de fragmento
    atrasoMs = 600;
    await p.goBack();
    await aviso.getByRole('button', { name: 'Interromper' }).waitFor();
    await aviso.getByRole('button', { name: 'Interromper' }).click();
    atrasoMs = 0;
    await livre();
    await p.waitForURL(urlDiarioA5);
    assert.equal(await p.locator('.diario').count(), 1);
    await p.goBack();
    await p.locator('.us-lista').waitFor();
    await livre();
    assert.equal(p.url(), urlFrag);
    reg('H4-A5-historico-503-interromper', { ok: true });

    if (pasta) await p.screenshot({ path: join(pasta, `matriz-${width}.png`) });
    resumo.push({ aqui: p.url(), width });
  } catch (e) {
    problemas.push(`${width}: ${e.stack}`);
    if (pasta) await p.screenshot({ path: join(pasta, `matriz-falha-${width}.png`) });
  } finally {
    await p.close();
  }
}

if (pasta) writeFileSync(join(pasta, 'matriz-r4.json'), JSON.stringify(logItens, null, 2));
await b.close();
console.log(JSON.stringify({ problemas, resumo }));
