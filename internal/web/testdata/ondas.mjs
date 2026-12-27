import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync } from 'node:fs';
const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const browser = await chromium.launch({executablePath: process.env.ORQ_CHROMIUM});
const capturas = process.env.ORQ_CAPTURAS;
if (capturas) mkdirSync(capturas, {recursive:true});
const problemas = [], resumo = [];
for (const viewport of [{width:1440,height:900},{width:390,height:844}]) {
  const p = await browser.newPage({viewport});
  p.setDefaultTimeout(5000);
  p.on('pageerror', e => problemas.push(e.message));
  p.on('console', msg => { if (msg.type()==='error') problemas.push(msg.text()); });
  const verificar = async nome => {
    await p.evaluate(() => document.fonts.ready);
    if (await p.evaluate(() => document.documentElement.scrollWidth > innerWidth))
      problemas.push('Rolagem horizontal em '+nome+' '+viewport.width);
    if (capturas) await p.screenshot({path:join(capturas,nome+'-'+viewport.width+'.png'),fullPage:true});
  };
  await p.goto(process.argv[2]);
  await p.locator('nav.abas a[href="/ondas"]').click();
  await p.getByLabel('Projeto',{exact:true}).fill('projeto');
  await p.keyboard.press('Enter');
  await p.waitForURL(/projeto=projeto/);
  await verificar('lista');
  for (const nome of ['alfa','beta']) {
    await p.getByText('Onda de '+nome,{exact:false}).first().click();
    await p.locator('.us-sum').first().click();
    await p.getByText('Total decorrido',{exact:true}).waitFor();
    const ativa = nome === 'beta';
    const valor = fase => p.locator('.tempos-us').getByText(fase, {exact:true}).locator('../dd').innerText();
    if (await valor('Espera total') !== (ativa ? 'sem dados' : '5s') ||
        await valor('Revisão') !== (ativa ? 'sem dados' : '0 s') ||
        await valor('Execução') !== (ativa ? 'sem dados' : 'incompleto, sem intervalo medido'))
      problemas.push('Marcos automáticos incorretos em '+nome);
    const pagina = await p.request.get(p.url());
    const conteudo = await pagina.text();
    if (conteudo.includes('<noscript><meta http-equiv="refresh" content="30"></noscript>') !== ativa)
      problemas.push('Refresh incorreto em '+nome);
    if (ativa && !(await p.locator('.tempos-us').innerText()).includes('em andamento'))
      problemas.push('US movida sem permanência em andamento');
    const legenda = p.locator('.calculo-tempos > summary');
    if (!await legenda.evaluate(el => el.getBoundingClientRect().height >= 44 &&
      getComputedStyle(el).cursor === 'pointer' && !!el.querySelector('.chev')))
      problemas.push('Legenda sem indicação ou alvo de 44 px');
    await legenda.focus();
    await p.keyboard.press('Enter');
    await p.locator('.calculo-tempos[open]').waitFor();
    await legenda.click();
    await p.locator('.calculo-tempos:not([open])').waitFor();
    const abaUS = p.locator('.onda-abas a').filter({ hasText: 'US da Onda' });
    const abaDiario = p.locator('.onda-abas a').filter({ hasText: 'Diário' });
    if (await abaUS.getAttribute('aria-current') !== 'page' || await p.locator('.diario').count() !== 0)
      problemas.push('Aba US incorreta em ' + nome);
    await verificar(nome + '-us');
    await abaDiario.focus();
    await p.keyboard.press('Enter');
    await p.locator('.diario').waitFor();
    if (await abaDiario.getAttribute('aria-current') !== 'page' || await p.locator('.us-lista').count() !== 0)
      problemas.push('Aba Diário incorreta em ' + nome);
    if (!await p.evaluate(() => document.activeElement?.matches('.onda-abas a[aria-current="page"]')))
      problemas.push('Foco perdido ao abrir Diário pelo teclado em ' + nome);
    await verificar(nome + '-diario');
    await p.getByRole('link',{name:'Histórico de ondas'}).click();
    await p.locator('form[action="/ondas"]').waitFor();
    if (await p.locator('input[name=projeto]').inputValue()!=='projeto') problemas.push('Filtro perdido');
  }
  await p.getByText('Limpar',{exact:true}).click();
  await p.waitForURL(process.argv[2]+'/ondas');
  await p.goBack();
  await p.waitForFunction(()=>document.querySelector('input[name=projeto]')?.value==='projeto');
  if (await p.locator('input[name=projeto]').inputValue()!=='projeto') problemas.push('Voltar perdeu o filtro');
  resumo.push({aqui:p.url()});
  await p.close();
}
await browser.close();
console.log(JSON.stringify({problemas,resumo}));
