import { createRequire } from 'node:module';

const pwPath = process.env.ORQ_PLAYWRIGHT;
const chromePath = process.env.ORQ_CHROMIUM;
const alvo = process.argv[2];
const repeticoes = Number(process.argv[3] || 6);

const require = createRequire(import.meta.url);
const { chromium } = require(pwPath);

const browser = await chromium.launch({
  executablePath: chromePath,
  headless: true,
  args: ['--no-sandbox', '--disable-dev-shm-usage'],
});

const erros = [];
const amostras = [];

try {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await context.newPage();
  page.on('pageerror', (err) => erros.push(`pageerror: ${err.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error') erros.push(`console.error: ${msg.text()}`);
  });

  for (let i = 0; i < repeticoes; i++) {
    const resp = await page.goto(alvo, { waitUntil: 'load', timeout: 30000 });
    const status = resp ? resp.status() : 0;

    const dados = await page.evaluate(async () => {
      if (document.fonts && document.fonts.ready) {
        await document.fonts.ready;
      }
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
      const visivelEm = performance.now();
      const nav = performance.getEntriesByType('navigation')[0];
      const summaries = Array.from(document.querySelectorAll('summary.onda-sum'));
      const ondasVisiveis = summaries.filter((el) => {
        const rect = el.getBoundingClientRect();
        return rect.width > 0 && rect.height > 0;
      }).length;
      return {
        responseStart: nav ? nav.responseStart : 0,
        responseEnd: nav ? nav.responseEnd : 0,
        domContentLoaded: nav ? nav.domContentLoadedEventEnd : 0,
        loadEventEnd: nav ? nav.loadEventEnd : 0,
        conteudoVisivel: visivelEm,
        ondasVisiveis,
        transferBytes: nav ? nav.decodedBodySize : 0,
      };
    });

    amostras.push({ abertura: i + 1, status, ...dados });
  }

  await context.close();
} finally {
  await browser.close();
}

console.log(JSON.stringify({ amostras, erros }));
