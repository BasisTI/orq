// Medição real em Chromium via Chrome DevTools Protocol (CDP), sem dependências externas.
// Recebe: <chromium> <url_antes> <url_depois> <rota148> <rota147> <rotaVal149>
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const [chromeBin, urlAntes, urlDepois, rota148, rota147, rotaVal149] = process.argv.slice(2);
if (!chromeBin || !urlAntes || !urlDepois || !rota148 || !rota147 || !rotaVal149) {
  console.error('uso: node detalhe_pendencia_perf.mjs <chrome> <url_antes> <url_depois> <rota148> <rota147> <rotaVal149>');
  process.exit(2);
}

const userData = mkdtempSync(join(tmpdir(), 'orq-chrome-det-'));
const proc = spawn(chromeBin, [
  '--headless=new',
  '--no-sandbox',
  '--disable-gpu',
  '--disable-dev-shm-usage',
  '--remote-debugging-port=0',
  `--user-data-dir=${userData}`,
  'about:blank',
], { stdio: ['ignore', 'ignore', 'pipe'] });

let stderrBuf = '';
const port = await new Promise((resolve, reject) => {
  const timer = setTimeout(() => reject(new Error('timeout aguardando porta CDP: ' + stderrBuf)), 20000);
  proc.stderr.on('data', (chunk) => {
    stderrBuf += chunk.toString();
    const m = stderrBuf.match(/DevTools listening on ws:\/\/127\.0\.0\.1:(\d+)\//);
    if (m) {
      clearTimeout(timer);
      resolve(Number(m[1]));
    }
  });
  proc.on('exit', (code) => {
    clearTimeout(timer);
    reject(new Error(`chromium saiu com ${code}: ${stderrBuf}`));
  });
});

async function abrirPaginaWS() {
  const res = await fetch(`http://127.0.0.1:${port}/json/list`);
  const list = await res.json();
  const page = list.find((t) => t.type === 'page');
  if (!page) throw new Error('nenhuma aba CDP encontrada');
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', reject, { once: true });
  });
  let seq = 0;
  const pendentes = new Map();
  const ouvintes = new Map();
  ws.addEventListener('message', (ev) => {
    const msg = JSON.parse(ev.data.toString());
    if (msg.id && pendentes.has(msg.id)) {
      const { resolve, reject } = pendentes.get(msg.id);
      pendentes.delete(msg.id);
      if (msg.error) reject(new Error(msg.error.message));
      else resolve(msg.result);
    } else if (msg.method && ouvintes.has(msg.method)) {
      for (const fn of ouvintes.get(msg.method)) fn(msg.params);
    }
  });
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq;
    pendentes.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  const on = (method, fn) => {
    if (!ouvintes.has(method)) ouvintes.set(method, []);
    ouvintes.get(method).push(fn);
  };
  const once = (method) => new Promise((resolve) => {
    const arr = ouvintes.get(method) || [];
    const wrap = (p) => {
      const idx = arr.indexOf(wrap);
      if (idx >= 0) arr.splice(idx, 1);
      resolve(p);
    };
    arr.push(wrap);
    ouvintes.set(method, arr);
  });
  return { ws, send, on, once };
}

const erros = [];
const resultados = [];

try {
  const { ws, send, on, once } = await abrirPaginaWS();
  await send('Page.enable');
  await send('Network.enable');
  await send('Runtime.enable');
  on('Runtime.exceptionThrown', (p) => erros.push(p.exceptionDetails?.text || 'exception'));

  const cenarios = [
    { fluxo: 'antes', base: urlAntes, caminho: rota148, esperaTitulo: 'Decisão arquitetural da #148', esperaForm: false, esperaSpec: false, esperaHist: 1 },
    { fluxo: 'depois', base: urlDepois, caminho: rota148, esperaTitulo: 'Decisão arquitetural da #148', esperaForm: false, esperaSpec: false, esperaHist: 1 },
    { fluxo: 'antes', base: urlAntes, caminho: rota147, esperaTitulo: 'Autorização #7 da 147', esperaForm: false, esperaSpec: false, esperaHist: 5 },
    { fluxo: 'depois', base: urlDepois, caminho: rota147, esperaTitulo: 'Autorização #7 da 147', esperaForm: false, esperaSpec: false, esperaHist: 5 },
    { fluxo: 'antes', base: urlAntes, caminho: rotaVal149, esperaTitulo: 'Spec da TG-149 pronta para validar', esperaForm: true, esperaSpec: true, esperaHist: 0 },
    { fluxo: 'depois', base: urlDepois, caminho: rotaVal149, esperaTitulo: 'Spec da TG-149 pronta para validar', esperaForm: true, esperaSpec: true, esperaHist: 0 },
  ];

  for (const c of cenarios) {
    const amostras = [];
    for (let i = 0; i < 6; i++) {
      if (i === 0) {
        await send('Network.clearBrowserCache');
      }
      const carregou = once('Page.loadEventFired');
      await send('Page.navigate', { url: c.base + c.caminho });
      await carregou;

      const evalRes = await send('Runtime.evaluate', {
        returnByValue: true,
        expression: `(() => {
          const nav = performance.getEntriesByType('navigation')[0];
          const titulo = (document.querySelector('h1.t-pagina')?.textContent || '').trim();
          const onda = (document.querySelector('.pend-onda')?.textContent || '').replace(/\\s+/g, ' ').trim();
          const histItens = document.querySelectorAll('ol.historico li').length;
          const temForm = Boolean(document.querySelector('form[action$="/responder"]'));
          const temSpec = Boolean(document.querySelector('.valid-spec'));
          const abas = document.querySelectorAll('.abas a').length;
          const abaAtiva = document.querySelector('.abas a[aria-current="page"]')?.getAttribute('href') || '';
          return {
            ttfb: nav ? nav.responseStart : -1,
            transferEnd: nav ? nav.responseEnd : -1,
            domInteractive: nav ? nav.domInteractive : -1,
            domContentLoaded: nav ? nav.domContentLoadedEventEnd : -1,
            loadEventEnd: nav ? nav.loadEventEnd : -1,
            transferSize: nav ? nav.transferSize : -1,
            titulo,
            onda,
            histItens,
            temForm,
            temSpec,
            abas,
            abaAtiva,
          };
        })()`,
      });
      const v = evalRes.result.value;
      amostras.push({ abertura: i + 1, primeira: i === 0, ...v });
      if (
        !v.titulo.includes(c.esperaTitulo) ||
        !v.onda ||
        v.histItens !== c.esperaHist ||
        v.temForm !== c.esperaForm ||
        v.temSpec !== c.esperaSpec ||
        v.abaAtiva !== '/pendencias'
      ) {
        erros.push(`DOM invalido em ${c.fluxo} ${c.caminho} #${i + 1}: ${JSON.stringify(v)}`);
      }
    }
    resultados.push({ fluxo: c.fluxo, caminho: c.caminho, amostras });
  }
  ws.close();
} finally {
  const saiu = new Promise((resolve) => proc.once('exit', resolve));
  proc.kill('SIGTERM');
  await Promise.race([saiu, new Promise((resolve) => setTimeout(resolve, 3000))]);
  try {
    rmSync(userData, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  } catch {
    // Limpeza best-effort do perfil temporário.
  }
}

console.log(JSON.stringify({ resultados, erros }));
if (erros.length > 0) process.exit(1);
