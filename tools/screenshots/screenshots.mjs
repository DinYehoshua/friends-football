// Visual-verification screenshots: logs in as the seeded dev admin and
// captures every screen/state at phone size. See docs/verification.md.
//
// Env: FF_BASE_URL (default http://127.0.0.1:18080),
//      CHROME_PATH (path to a Chrome/Chromium binary; playwright-core
//      does not download one), FF_OUT_DIR (default ./output).
import { chromium } from 'playwright-core';
import { mkdir } from 'node:fs/promises';
import path from 'node:path';

const base = process.env.FF_BASE_URL || 'http://127.0.0.1:18080';
const outDir = process.env.FF_OUT_DIR || path.join(process.cwd(), 'output');
await mkdir(outDir, { recursive: true });

const browser = await chromium.launch({
  executablePath: process.env.CHROME_PATH || undefined,
  args: ['--no-sandbox', '--proxy-bypass-list=<-loopback>'],
});
const context = await browser.newContext({
  viewport: { width: 390, height: 844 },
  deviceScaleFactor: 2,
  isMobile: true,
  hasTouch: true,
  userAgent:
    'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
});
const page = await context.newPage();
// Optional: serve the Tailwind CDN script from a local file (offline /
// sandboxed runs). FF_TAILWIND_JS=/path/to/tailwind.js
if (process.env.FF_TAILWIND_JS) {
  const { readFile } = await import('node:fs/promises');
  const body = await readFile(process.env.FF_TAILWIND_JS);
  await page.route('https://cdn.tailwindcss.com/**', (route) =>
    route.fulfill({ contentType: 'application/javascript', body }));
}
page.on('pageerror', (e) => console.log('PAGE ERROR:', e.message));

let n = 0;
async function shot(name) {
  n += 1;
  const file = path.join(outDir, `${String(n).padStart(2, '0')}-${name}.png`);
  await page.waitForTimeout(600); // let animations settle
  await page.screenshot({ path: file });
  console.log('saved', file);
}
const visible = (sel) =>
  page.waitForSelector(sel, { state: 'visible', timeout: 10000 });

// Dev login as the seeded admin (player 1), then load the app.
const login = await context.request.post(`${base}/api/dev/login`, {
  data: { player_id: 1 },
});
if (!login.ok()) throw new Error(`dev login failed: ${login.status()} — is FF_DEV_MODE=1 set?`);

await page.goto(`${base}/#/ratings`, { waitUntil: 'networkidle' });
await visible('#players-list .roster-row, #players-list > *');
await shot('ratings');
for (let i = 0; i < 6; i++) {
  await page.evaluate(() => {
    const el = document.getElementById('roster-scroll');
    if (el) el.scrollTop = el.scrollHeight;
  });
  await page.waitForTimeout(400);
}
await shot('ratings-bottom');

await page.click('#tab-history');
await visible('#history-list > *');
await shot('history');
// Edit-result panel of the newest match.
await page.getByRole('button', { name: /Edit result/ }).first().click();
await shot('history-edit-result');
await page.evaluate(() => window.scrollTo(0, 900));
await shot('history-scrolled');

// Generate at 12 -> Your Teams (saved teams in the seeded draft).
await page.click('#tab-admin');
await visible('#manual-selection-content');
await page.waitForFunction(
  () => document.getElementById('selection-count')?.textContent === '12',
  { timeout: 10000 });
await shot('generate-12');
await page.click('#generate-teams-btn');
await visible('#admin-step-teams');
await shot('your-teams');

// Back to selection, drop below 12 via the API, reload: selection state
// with Upload/Add-guest pills, then the Add guest sheet.
await page.evaluate(async () => {
  const draft = await (await fetch('/api/draft/current')).json();
  await fetch('/api/draft/current', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ player_ids: draft.player_ids.slice(0, 9) }),
  });
});
await page.goto(`${base}/#/generate`, { waitUntil: 'networkidle' });
await page.reload({ waitUntil: 'networkidle' });
await visible('#add-guest-btn');
await shot('generate-below-12');
await page.evaluate(() => openAddGuest());
await visible('#guest-sheet');
await shot('add-guest-sheet');
await page.keyboard.press('Escape').catch(() => {});
await page.evaluate(() => document.getElementById('guest-sheet')?.click());

// Who-is sheet: drive the same entry point the upload flow uses, with a
// fake unresolved name, so its layout is captured without Gemini.
const whoOpened = await page.evaluate(() => {
  if (typeof openWhoSheet !== 'function') return false;
  unresolvedQueue = [{
    name: 'Nadav Friend',
    candidates: allPlayers.filter((p) => p.name.includes('Nadav')),
  }];
  openWhoSheet();
  return true;
});
if (whoOpened) {
  await visible('#who-sheet');
  await shot('who-is-sheet');
} else {
  console.log('SKIP who-is-sheet: openWhoSheet not found');
}

await browser.close();
console.log(`Done: ${n} screenshots in ${outDir}`);
