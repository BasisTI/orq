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
  await p.route('**/onda*', async route => {
    await new Promise(resolve => setTimeout(resolve,200));
    await route.continue();
  });
  await p.locator('a[href="/ondas"]').click();
  await p.getByLabel('Projeto',{exact:true}).fill('projeto');
  await p.keyboard.press('Enter');
  await p.waitForURL(/projeto=projeto/);
  await verificar('lista');
  for (const nome of ['alfa','beta']) {
    await p.getByText('Onda de '+nome,{exact:false}).first().click();
    await p.locator('.us-sum').first().click();
    await p.getByText('Total decorrido',{exact:true}).waitFor();
    await verificar(nome);
    await p.getByRole('link',{name:'Histórico de ondas'}).click();
    if (await p.locator('input[name=projeto]').inputValue()!=='projeto') problemas.push('Filtro perdido');
  }
  await p.getByText('Limpar',{exact:true}).click();
  await p.goBack();
  if (await p.locator('input[name=projeto]').inputValue()!=='projeto') problemas.push('Voltar perdeu o filtro');
  resumo.push({aqui:p.url()});
  await p.close();
}
await browser.close();
console.log(JSON.stringify({problemas,resumo}));
