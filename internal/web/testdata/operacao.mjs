// Teste de navegador da US #138 (go test -tags=browser): o diário legível com os dados brutos sob
// demanda, a página /maquinas (ondas, renomear recolhido, orq upgrade copiável) e o botão Copiar do
// token recém-gerado, tudo sob a CSP estrita. Uso: node operacao.mjs <base-url> <id-da-onda>; env:
// ORQ_PLAYWRIGHT (pasta do playwright-core), ORQ_CHROMIUM (executável), ORQ_CAPTURAS (opcional).
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import { mkdirSync } from 'node:fs';

const { chromium } = await import(pathToFileURL(join(process.env.ORQ_PLAYWRIGHT, 'index.mjs')).href);
const [base, onda] = process.argv.slice(2);
const capturas = process.env.ORQ_CAPTURAS;
if (capturas) mkdirSync(capturas, { recursive: true });

const navegador = await chromium.launch({ executablePath: process.env.ORQ_CHROMIUM, args: ['--no-sandbox'] });
const problemas = [];
const falha = (m) => problemas.push(m);

async function abrir(nome, largura, altura, escala, semClipboard) {
  const ctx = await navegador.newContext({ viewport: { width: largura, height: altura }, deviceScaleFactor: escala, reducedMotion: 'reduce', permissions: ['clipboard-read', 'clipboard-write'] });
  const pagina = await ctx.newPage();
  pagina.on('console', (m) => { if (m.type() === 'error' || m.type() === 'warning') falha(`console.${m.type()} em ${pagina.url().replace(base, '')}@${nome}: ${m.text().slice(0, 120)}`); });
  pagina.on('pageerror', (e) => falha(`pageerror@${nome}: ${e.message}`));
  await pagina.addInitScript((recusar) => {
    window.__csp = [];
    document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(`${e.violatedDirective} ${e.blockedURI}`));
    if (recusar) navigator.clipboard.writeText = () => Promise.reject(new Error('negado'));
  }, !!semClipboard);
  return { ctx, pagina };
}

async function saude(pagina, onde) {
  const e = await pagina.evaluate(() => ({ csp: window.__csp, inline: [...document.scripts].filter((s) => !s.src).length, estilos: [...document.querySelectorAll('[style]')].filter((x) => x.getAttribute('style') !== '').length, scrollX: document.documentElement.scrollWidth - document.documentElement.clientWidth }));
  if (e.csp.length) falha(`${onde}: violação de CSP ${e.csp.join('; ')}`);
  if (e.inline) falha(`${onde}: ${e.inline} <script> inline`);
  if (e.estilos) falha(`${onde}: ${e.estilos} elemento(s) com style=`);
  if (e.scrollX > 0) falha(`${onde}: rolagem horizontal de ${e.scrollX}px`);
}

const ate = async (pagina, fn, arg, onde) => {
  try { await pagina.waitForFunction(fn, arg, { timeout: 5000 }); } catch { falha(`tempo esgotado: ${onde}`); }
};
const foto = async (pagina, nome) => { if (capturas) await pagina.screenshot({ path: join(capturas, nome), fullPage: true }); };

for (const [nome, largura, altura, escala] of [['390', 390, 844, 2], ['1440', 1440, 900, 1]]) {
  const { ctx, pagina } = await abrir(nome, largura, altura, escala);

  // ---------- Diário ----------
  await pagina.goto(`${base}/onda/${onda}?aba=diario`, { waitUntil: 'networkidle' });
  await pagina.evaluate(() => document.fonts.ready);
  const d = await pagina.evaluate(() => {
    const itens = [...document.querySelectorAll('.diario li')];
    // O conteúdo de um <details> fechado tem caixa (content-visibility: hidden): quem diz se está à vista é o checkVisibility.
    const visivel = (el) => el.checkVisibility();
    const brutos = [...document.querySelectorAll('.diario details.d-bruto')];
    return {
      itens: itens.length,
      titulos: itens.map((li) => li.querySelector('.d-tipo').firstChild.textContent.trim()),
      abertos: brutos.filter((b) => b.open).length,
      jsonVisivel: [...document.querySelectorAll('.d-json')].filter(visivel).length,
      // Fora do <pre> dos dados brutos, nenhuma linha mostra JSON cru.
      jsonFora: itens.filter((li) => { const c = li.cloneNode(true); c.querySelectorAll('.d-bruto').forEach((x) => x.remove()); return /[{}]|":/.test(c.textContent); }).length,
      links: [...document.querySelectorAll('.d-link')].map((a) => a.textContent.trim()),
      estouro: itens.filter((li) => li.scrollWidth > li.clientWidth + 1).length,
      alvoPequeno: brutos.map((b) => b.querySelector('summary').getBoundingClientRect().height),
      herdr: /wSEGREDO|paneSEGREDO|pane_id|workspace_id|pane_origem/.test(document.body.innerHTML),
    };
  });
  if (d.itens < 6) falha(`diário@${nome}: ${d.itens} eventos`);
  for (const t of ['Onda criada', 'Status da US', 'MR adicionada', 'Estado da MR', 'Pendência aberta', 'Pendência respondida', 'Mensagem enviada', 'Motivo da espera']) {
    if (!d.titulos.includes(t)) falha(`diário@${nome}: falta o evento "${t}" (${d.titulos.join(' | ')})`);
  }
  if (d.titulos.some((t) => /^[a-z_]+\.[a-z_]+$/.test(t))) falha(`diário@${nome}: tipo técnico como título: ${d.titulos.join(' | ')}`);
  if (d.abertos || d.jsonVisivel) falha(`diário@${nome}: dados brutos à vista sem pedir (${d.abertos} abertos, ${d.jsonVisivel} JSON visíveis)`);
  if (d.jsonFora) falha(`diário@${nome}: ${d.jsonFora} evento(s) com JSON cru fora dos dados brutos`);
  if (!d.links.includes('orq#70')) falha(`diário@${nome}: MR sem referência curta: ${d.links.join(', ')}`);
  if (d.estouro) falha(`diário@${nome}: ${d.estouro} evento(s) estouram a largura`);
  if (d.herdr) falha(`diário@${nome}: pane ou workspace do Herdr na página`);
  if (nome === '390' && d.alvoPequeno.some((h) => h < 44)) falha(`diário@390: "Ver dados brutos" com alvo menor que 44px: ${Math.min(...d.alvoPequeno)}`);
  await saude(pagina, `diário@${nome}`);
  await foto(pagina, `us138-diario-${nome}.png`);
  // Sob demanda: abrir um mostra o tipo técnico e o JSON, ainda sem estourar nem expor o Herdr.
  await pagina.click('.diario li:has-text("Status da US") details.d-bruto > summary');
  const b = await pagina.evaluate(() => {
    const det = [...document.querySelectorAll('.diario li')].find((li) => li.textContent.includes('Status da US')).querySelector('details.d-bruto');
    return { aberto: det.open, tec: det.querySelector('.d-tec code')?.textContent, json: det.querySelector('.d-json')?.textContent ?? '', altura: det.querySelector('.d-json')?.getBoundingClientRect().height ?? 0 };
  });
  let jsonOk = false;
  try { jsonOk = typeof JSON.parse(b.json) === 'object'; } catch { /* reportado abaixo */ }
  if (!b.aberto || b.tec !== 'us.status' || !jsonOk || b.altura <= 0 || /pane|workspace|SEGREDO/.test(b.json)) falha(`diário@${nome}: dados brutos ${JSON.stringify(b)}`);
  await saude(pagina, `diário aberto@${nome}`);
  await foto(pagina, `us138-diario-bruto-${nome}.png`);

  // ---------- Máquinas ----------
  await pagina.goto(`${base}/maquinas`, { waitUntil: 'networkidle' });
  await pagina.evaluate(() => document.fonts.ready);
  const m = await pagina.evaluate((onda) => {
    const itens = [...document.querySelectorAll('.maq-item')];
    const velha = itens.find((li) => li.querySelector('.maq-upgrade'));
    const ren = document.querySelector('details.maq-renomear');
    const li = ren?.closest('li').getBoundingClientRect(), sum = ren?.querySelector('summary').getBoundingClientRect();
    return {
      itens: itens.length,
      comUpgrade: itens.filter((x) => x.querySelector('.maq-upgrade')).length,
      ondaLigada: !!velha?.querySelector(`.maq-ondas a[href="/onda/${onda}"]`),
      contagem: velha?.querySelector('.maq-ondas-n')?.textContent ?? null,
      semOnda: itens.filter((x) => x.textContent.includes('Nenhuma onda aberta nesta máquina.')).length,
      cmd: velha?.querySelector('.maq-cmd')?.textContent ?? null,
      botao: velha ? !velha.querySelector('button[data-copiar]').hidden : null,
      renAberto: itens.filter((x) => x.querySelector('details.maq-renomear')?.open).length,
      formVisivel: [...document.querySelectorAll('.maq-form')].filter((f) => f.checkVisibility()).length,
      // O botão Renomear encosta na borda direita da linha: não sobra vazio à direita dele.
      folgaDireita: li && sum ? Math.round(li.right - sum.right) : null,
    };
  }, onda);
  if (m.itens !== 2 || m.comUpgrade !== 1) falha(`máquinas@${nome}: ${JSON.stringify(m)}`);
  if (!m.ondaLigada || m.contagem !== '1 onda aberta:' || m.semOnda !== 1) falha(`máquinas@${nome}: ondas da máquina ${JSON.stringify(m)}`);
  if (m.cmd !== 'orq upgrade' || m.botao !== true) falha(`máquinas@${nome}: orientação de upgrade ${JSON.stringify(m)}`);
  if (m.renAberto || m.formVisivel) falha(`máquinas@${nome}: formulário de renomear à vista sem pedir`);
  if (m.folgaDireita === null || m.folgaDireita > 20) falha(`máquinas@${nome}: Renomear longe da borda direita (${m.folgaDireita}px)`);
  await saude(pagina, `máquinas@${nome}`);
  await foto(pagina, `us138-maquinas-${nome}.png`);
  await pagina.click('.maq-upgrade button[data-copiar]');
  await ate(pagina, () => document.querySelector('.maq-upgrade .copiar-estado').textContent === 'Copiado.', null, `máquinas@${nome}: aviso de copiado`);
  const colado = await pagina.evaluate(() => navigator.clipboard.readText());
  if (colado !== 'orq upgrade') falha(`máquinas@${nome}: copiou ${JSON.stringify(colado)}`);
  await pagina.click('details.maq-renomear > summary');
  const r = await pagina.evaluate(() => { const f = document.querySelector('details.maq-renomear[open] .maq-form'); return { aberto: !!f, valor: f?.querySelector('input[name=nome]').value, botoes: [...(f?.querySelectorAll('.acoes > *') ?? [])].map((x) => x.textContent.trim()) }; });
  if (!r.aberto || !r.valor || r.botoes.join(',') !== 'Salvar,Cancelar') falha(`máquinas@${nome}: renomear aberto ${JSON.stringify(r)}`);
  await saude(pagina, `máquinas renomear@${nome}`);
  await foto(pagina, `us138-maquinas-renomear-${nome}.png`);

  // ---------- Tokens ----------
  await pagina.goto(`${base}/tokens`, { waitUntil: 'networkidle' });
  if (await pagina.locator('button[data-copiar]').count()) falha(`tokens@${nome}: botão Copiar sem token novo`);
  await pagina.fill('.token-form input[name=nome]', `maquina-${nome}`);
  await Promise.all([pagina.waitForNavigation({ waitUntil: 'networkidle' }), pagina.click('.token-form button[type=submit]')]);
  await pagina.evaluate(() => document.fonts.ready);
  const t = await pagina.evaluate(() => { const b = document.querySelector('.token-novo button[data-copiar]'); return { valor: document.getElementById('token-novo-valor')?.textContent ?? '', visivel: !!b && !b.hidden && b.getBoundingClientRect().height > 0, altura: b?.getBoundingClientRect().height ?? 0, rotulo: b?.textContent.trim() }; });
  if (!/^ORQ_TOKEN_MAQUINA=orqm_[A-Za-z0-9_-]{43}$/.test(t.valor) || !t.visivel || t.rotulo !== 'Copiar') falha(`tokens@${nome}: ${JSON.stringify({ ...t, valor: t.valor.slice(0, 24) })}`);
  if (nome === '390' && t.altura < 44) falha(`tokens@390: Copiar com alvo de ${t.altura}px`);
  await pagina.click('.token-novo button[data-copiar]');
  await ate(pagina, () => document.querySelector('.token-novo .copiar-estado').textContent === 'Copiado.', null, `tokens@${nome}: aviso de copiado`);
  const c = await pagina.evaluate(async () => ({ texto: await navigator.clipboard.readText(), papel: document.querySelector('.token-novo .copiar-estado').getAttribute('role') }));
  if (c.texto !== t.valor || c.papel !== 'status') falha(`tokens@${nome}: a área de transferência não tem o token (role=${c.papel})`);
  await saude(pagina, `tokens@${nome}`);
  // A captura não guarda o token: o valor é trocado antes da foto.
  await pagina.evaluate(() => { document.getElementById('token-novo-valor').textContent = 'ORQ_TOKEN_MAQUINA=orqm_exemplo'; });
  await foto(pagina, `us138-tokens-${nome}.png`);
  await ctx.close();
}

// Área de transferência recusada: o aviso pede a cópia à mão, sem erro de console.
{
  const { ctx, pagina } = await abrir('recusado', 1440, 900, 1, true);
  await pagina.goto(`${base}/maquinas`, { waitUntil: 'networkidle' });
  await pagina.click('.maq-upgrade button[data-copiar]');
  await ate(pagina, () => document.querySelector('.maq-upgrade .copiar-estado').textContent.startsWith('Não foi possível copiar'), null, 'recusado: aviso de falha');
  if (!(await pagina.evaluate(() => document.querySelector('.maq-upgrade .copiar-estado').hasAttribute('data-falhou')))) falha('recusado: o aviso de falha não está marcado');
  await saude(pagina, 'recusado');
  await ctx.close();
}

await navegador.close();
console.log(JSON.stringify({ resumo: [], problemas }));
process.exit(0);
