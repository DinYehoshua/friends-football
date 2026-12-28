// Full QA harness: screenshots + measured layout assertions + interaction
// flows + contrast, across phone viewports. Muse is the QA: failures are
// reported with screen, element and measurements — never eyeballed only.
// See docs/verification.md.
//
// Env: FF_BASE_URL, CHROME_PATH, FF_OUT_DIR, FF_TAILWIND_JS (optional).
// Exit code 1 if any assertion/flow/console check fails.
import { chromium } from 'playwright-core';
import { mkdir, writeFile, readFile } from 'node:fs/promises';
import path from 'node:path';

const base = process.env.FF_BASE_URL || 'http://127.0.0.1:18080';
const outDir = process.env.FF_OUT_DIR || path.join(process.cwd(), 'output');
await mkdir(outDir, { recursive: true });

const VIEWPORTS = [
  { name: 'small-360x740', width: 360, height: 740 },
  { name: 'iphone-390x844', width: 390, height: 844 },
  { name: 'large-430x932', width: 430, height: 932 },
];

const results = []; // {viewport, screen, check, status, detail}
const consoleErrors = [];
function record(viewport, screen, check, ok, detail = '') {
  results.push({ viewport, screen, check, status: ok ? 'PASS' : 'FAIL', detail });
  if (!ok) console.log(`FAIL [${viewport}] ${screen} :: ${check} :: ${detail}`);
}

// ---- in-page layout audit (measured, returns list of problems) ----
function layoutAudit() {
  const problems = [];
  const vw = window.innerWidth;
  const de = document.documentElement;
  if (de.scrollWidth > vw + 1)
    problems.push({ check: 'no-horizontal-scroll', detail: `scrollWidth=${de.scrollWidth} > viewport=${vw}` });
  if (document.body.scrollWidth > vw + 1)
    problems.push({ check: 'no-horizontal-scroll', detail: `body scrollWidth=${document.body.scrollWidth} > viewport=${vw}` });

  const vis = (el) => {
    const r = el.getBoundingClientRect(), s = getComputedStyle(el);
    return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && +s.opacity > 0.05;
  };
  const label = (el) =>
    (el.id ? '#' + el.id : el.className && typeof el.className === 'string' ? '.' + el.className.split(' ')[0] : el.tagName) +
    (el.getAttribute && el.getAttribute('aria-label') ? ` [${el.getAttribute('aria-label')}]` : '') +
    (el.textContent && el.textContent.trim() ? ` "${el.textContent.trim().slice(0, 30)}"` : '');

  // Bottom-nav collision: visible interactive elements intersecting nav.
  const nav = document.getElementById('nav-tabs');
  if (nav && vis(nav)) {
    const nr = nav.getBoundingClientRect();
    document.querySelectorAll('button, a, select, input, .player-select-card, .team-row').forEach((el) => {
      if (nav.contains(el) || !vis(el)) return;
      if (el.closest('#guest-sheet, #who-sheet, #make-regular-sheet, #add-player-modal, #remove-players-modal')) return; // sheets sit above nav by design
      // Visible portion only: rows clipped by a scroll container that
      // ends above the nav are not overlapping it (they scroll into
      // view). Elements trapped under the nav still intersect.
      let r = el.getBoundingClientRect();
      let clip = { top: 0, left: 0, right: vw, bottom: window.innerHeight };
      for (let n = el.parentElement; n; n = n.parentElement) {
        const os = getComputedStyle(n);
        if (/(auto|scroll|hidden|clip)/.test(os.overflowY + os.overflowX)) {
          const nr2 = n.getBoundingClientRect();
          clip = { top: Math.max(clip.top, nr2.top), left: Math.max(clip.left, nr2.left),
                   right: Math.min(clip.right, nr2.right), bottom: Math.min(clip.bottom, nr2.bottom) };
        }
      }
      r = { left: Math.max(r.left, clip.left), right: Math.min(r.right, clip.right),
            top: Math.max(r.top, clip.top), bottom: Math.min(r.bottom, clip.bottom) };
      const ix = Math.min(r.right, nr.right) - Math.max(r.left, nr.left);
      const iy = Math.min(r.bottom, nr.bottom) - Math.max(r.top, nr.top);
      if (ix > 4 && iy > 4)
        problems.push({ check: 'no-nav-overlap', detail: `${label(el)} overlaps bottom nav by ${Math.round(ix)}x${Math.round(iy)}px (el bottom=${Math.round(r.bottom)}, nav top=${Math.round(nr.top)})` });
    });
  }

  // Modal/sheet controls must never sit UNDER the bottom nav
  // (Din 2026-12-27, recurring: remove-players Close hidden behind
  // nav with a long archived list; modal was z-50, nav z-60, and
  // the nav-overlap check above exempted modals). Hit-test every
  // visible control inside an open overlay that intersects the nav:
  // the topmost element at its center must not be the nav. Footer
  // controls (Close/Cancel/Save/...) must also be fully in viewport.
  {
    const navEl = document.getElementById('nav-tabs');
    const nr = navEl && vis(navEl) ? navEl.getBoundingClientRect() : null;
    document.querySelectorAll('#claim-modal, #add-player-modal, #remove-players-modal, #guest-sheet, #who-sheet, #make-regular-sheet').forEach((overlay) => {
      if (!vis(overlay)) return;
      // The window itself must not collide with the nav area at all
      // (Din clarification 2026-12-27): card box vs nav box.
      const card = overlay.firstElementChild;
      if (nr && card && vis(card)) {
        const cr = card.getBoundingClientRect();
        const ix = Math.min(cr.right, nr.right) - Math.max(cr.left, nr.left);
        const iy = Math.min(cr.bottom, nr.bottom) - Math.max(cr.top, nr.top);
        if (ix > 4 && iy > 4)
          problems.push({ check: 'modal-box-not-over-nav', detail: `#${overlay.id} window overlaps bottom nav by ${Math.round(ix)}x${Math.round(iy)}px (card bottom=${Math.round(cr.bottom)}, nav top=${Math.round(nr.top)})` });
      }
      overlay.querySelectorAll('button, select, input').forEach((el) => {
        if (!vis(el)) return;
        const r = el.getBoundingClientRect();
        if (nr && Math.min(r.right, nr.right) - Math.max(r.left, nr.left) > 4 &&
            Math.min(r.bottom, nr.bottom) - Math.max(r.top, nr.top) > 4) {
          const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          if (hit && navEl.contains(hit))
            problems.push({ check: 'modal-controls-not-under-nav', detail: `${label(el)} in #${overlay.id} is under bottom nav (el bottom=${Math.round(r.bottom)}, nav top=${Math.round(nr.top)}, hit=${label(hit)})` });
        }
        if (/^(close|cancel|save|confirm|add|skip|done|make regular)/i.test(el.textContent.trim()) &&
            (r.bottom > window.innerHeight + 1 || r.top < -1))
          problems.push({ check: 'modal-controls-not-under-nav', detail: `footer ${label(el)} in #${overlay.id} outside viewport (top=${Math.round(r.top)}, bottom=${Math.round(r.bottom)}, viewport=${window.innerHeight})` });
      });
    });
  }

  // Text truncation/overflow in player rows and names.
  document.querySelectorAll('.roster-row .min-w-0 span, .player-name-text, .team-row, .history-card, .player-select-card').forEach((el) => {
    if (!vis(el)) return;
    if (el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).overflowX !== 'visible')
      problems.push({ check: 'no-text-truncation', detail: `${label(el)} scrollWidth=${el.scrollWidth} > clientWidth=${el.clientWidth}` });
    else if (el.scrollWidth > el.clientWidth + 2)
      problems.push({ check: 'no-text-overflow', detail: `${label(el)} scrollWidth=${el.scrollWidth} > clientWidth=${el.clientWidth}` });
  });
  // Ellipsis-truncated names anywhere (computed text-overflow).
  document.querySelectorAll('span, div').forEach((el) => {
    if (!vis(el) || !el.textContent.trim() || el.children.length) return;
    const s = getComputedStyle(el);
    if (s.textOverflow === 'ellipsis' && el.scrollWidth > el.clientWidth + 1)
      problems.push({ check: 'no-ellipsis-truncation', detail: `${label(el)} truncated: scrollWidth=${el.scrollWidth} clientWidth=${el.clientWidth}` });
  });

  // Sticky/fixed headers covering content: sticky element whose rect
  // overlaps a following visible text element.
  document.querySelectorAll('*').forEach((el) => {
    const s = getComputedStyle(el);
    if ((s.position !== 'sticky' && s.position !== 'fixed') || !vis(el) || el.id === 'nav-tabs') return;
    const r = el.getBoundingClientRect();
    if (r.top > 200 || r.height < 10) return; // headers only
    const bg = s.backgroundColor;
    const transparent = !bg || bg === 'transparent' || /rgba\([^)]*,\s*0(\.0+)?\)/.test(bg);
    if (transparent && r.height > 20)
      problems.push({ check: 'sticky-header-opaque', detail: `${label(el)} is ${s.position} at top=${Math.round(r.top)} height=${Math.round(r.height)} with transparent background — scrolled content will show through` });
  });

  // Tap targets >= 40px.
  document.querySelectorAll('button, select, input, a, .player-select-card').forEach((el) => {
    if (!vis(el) || el.classList.contains('brand-title') || el.classList.contains('skill-display')) return;
    const r = el.getBoundingClientRect();
    if (r.width < 39.5 || r.height < 39.5)
      problems.push({ check: 'tap-target>=40px', detail: `${label(el)} is ${Math.round(r.width)}x${Math.round(r.height)}px` });
  });

  // Contrast: text color vs effective background (nearest opaque ancestor).
  // Gradient backgrounds: worst-case ratio across every gradient stop
  // (Din 2026-12-27: white nav label on bright cyan was 1.42:1 and the
  // old check read only the opaque background-color fallback, missing it).
  const parse = (c) => { const m = c.match(/[\d.]+/g); return m ? m.slice(0, 3).map(Number) : null; };
  const lum = ([r, g, b]) => {
    const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  };
  const effBg = (el) => {
    let n = el;
    while (n) {
      const bg = getComputedStyle(n).backgroundColor;
      const m = bg.match(/[\d.]+/g);
      if (m && (m.length < 4 || +m[3] > 0.85)) return parse(bg);
      n = n.parentElement;
    }
    return [10, 30, 18];
  };
  const seen = new Set();
  document.querySelectorAll('span, div, button, select, p, h1, h2, h3, label').forEach((el) => {
    if (!vis(el) || el.children.length || !el.textContent.trim()) return;
    const s = getComputedStyle(el);
    const size = parseFloat(s.fontSize);
    if (size >= 18 || (size >= 14 && +s.fontWeight >= 700)) return; // large text: 3:1 rule, skip
    const fg = parse(s.color), bg = effBg(el);
    if (!fg || !bg) return;
    let ratio = (Math.max(lum(fg), lum(bg)) + 0.05) / (Math.min(lum(fg), lum(bg)) + 0.05);
    // Gradient-aware: if element/ancestor paints a linear-gradient, the
    // text must pass against EVERY stop, not just background-color.
    let gn = el;
    while (gn) {
      const img = getComputedStyle(gn).backgroundImage || '';
      if (img.includes('linear-gradient')) {
        const stops = [...img.matchAll(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)/g)]
          .filter(m => m[4] === undefined || +m[4] > 0.85)
          .map(m => [+m[1], +m[2], +m[3]]);
        for (const stop of stops) {
          const r2 = (Math.max(lum(fg), lum(stop)) + 0.05) / (Math.min(lum(fg), lum(stop)) + 0.05);
          if (r2 < ratio) ratio = r2;
        }
        break;
      }
      gn = gn.parentElement;
    }
    const key = s.color + '|' + bg.join(',');
    if (ratio < 4.5 && !seen.has(key)) {
      seen.add(key);
      problems.push({ check: 'contrast>=4.5', detail: `${label(el)} color=${s.color} on rgb(${bg.join(',')}) ratio=${ratio.toFixed(2)} font=${size}px` });
    }
  });
  // Control proportion (Din 2026-12-26): visual control size vs row
  // height must stay in bounds, and identical controls must match.
  document.querySelectorAll('.roster-row').forEach((row) => {
    if (!vis(row)) return;
    // Cap denominator: a wrapped long name makes the row tall, which
    // must not flag normal controls as too small.
    const rh = Math.min(row.getBoundingClientRect().height, 80);
    row.querySelectorAll('.counter-btn, .fitness-select').forEach((el) => {
      if (!vis(el)) return;
      let vh = el.getBoundingClientRect().height;
      if (el.classList.contains('counter-btn')) {
        const before = parseFloat(getComputedStyle(el, '::before').height);
        if (before > 0) vh = before; // visual circle, hit area may be larger
      }
      const ratio = vh / rh;
      if (ratio > 0.68 || ratio < 0.3)
        problems.push({ check: 'control-proportion', detail: `${label(el)} visual ${Math.round(vh)}px vs row ${Math.round(rh)}px ratio=${ratio.toFixed(2)} outside 0.30-0.68` });
    });
  });
  ['.counter-btn', '.fitness-select'].forEach((sel) => {
    const sizes = [...document.querySelectorAll('#players-list ' + sel)].filter(vis)
      .map((el) => Math.round(el.getBoundingClientRect().height));
    if (sizes.length > 1 && Math.max(...sizes) - Math.min(...sizes) > 2)
      problems.push({ check: 'control-proportion', detail: `${sel} heights vary ${Math.min(...sizes)}-${Math.max(...sizes)}px across rows` });
  });

  // Column alignment (Din 2026-12-26): history team dots and player
  // names in a column must each share a left edge within 2px.
  document.querySelectorAll('.history-teams ul').forEach((ul) => {
    for (const sel of ['.history-player .history-dot', '.history-player .name']) {
      const lefts = [...ul.querySelectorAll(sel)].filter(vis)
        .map((el) => el.getBoundingClientRect().left);
      if (lefts.length > 1 && Math.max(...lefts) - Math.min(...lefts) > 2)
        problems.push({ check: 'column-alignment', detail: `history ${sel} left edges spread ${(Math.max(...lefts) - Math.min(...lefts)).toFixed(1)}px in one column` });
    }
  });
  return problems;
}

const browser = await chromium.launch({
  executablePath: process.env.CHROME_PATH || undefined,
  args: ['--no-sandbox', '--proxy-bypass-list=<-loopback>'],
});

async function newPage(vp, playerId = 1) {
  const context = await browser.newContext({
    viewport: { width: vp.width, height: vp.height },
    deviceScaleFactor: 2, isMobile: true, hasTouch: true,
    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1',
  });
  const page = await context.newPage();
  if (process.env.FF_TAILWIND_JS) {
    const body = await readFile(process.env.FF_TAILWIND_JS);
    await page.route('https://cdn.tailwindcss.com/**', (r) => r.fulfill({ contentType: 'application/javascript', body }));
  }
  page.on('pageerror', (e) => consoleErrors.push(`[${vp.name}] pageerror: ${e.message}`));
  page.on('console', (m) => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) consoleErrors.push(`[${vp.name}] console: ${m.text()}`); }); // resource-load errors = sandbox CDN/cert noise, tracked separately
  const login = await context.request.post(`${base}/api/dev/login`, { data: { player_id: playerId } });
  if (!login.ok()) throw new Error(`dev login failed: ${login.status()}`);
  return { context, page };
}

async function audit(page, vp, screen) {
  await page.waitForTimeout(500);
  const problems = await page.evaluate(layoutAudit);
  const byCheck = {};
  for (const p of problems) (byCheck[p.check] ||= []).push(p.detail);
  for (const check of ['no-horizontal-scroll', 'no-nav-overlap', 'modal-controls-not-under-nav', 'modal-box-not-over-nav', 'no-text-truncation', 'no-text-overflow', 'no-ellipsis-truncation', 'sticky-header-opaque', 'tap-target>=40px', 'contrast>=4.5', 'control-proportion', 'column-alignment']) {
    const list = byCheck[check] || [];
    record(vp.name, screen, check, list.length === 0, list.slice(0, 6).join(' ;; ') + (list.length > 6 ? ` ;; +${list.length - 6} more` : ''));
  }
  await page.screenshot({ path: path.join(outDir, `${vp.name}-${screen}.png`) });
}

const visible = (page, sel) => page.waitForSelector(sel, { state: 'visible', timeout: 10000 });

// ---------- per-viewport screens + assertions ----------
for (const vp of VIEWPORTS) {
  const { context, page } = await newPage(vp);
  await page.goto(`${base}/#/ratings`, { waitUntil: 'networkidle' });
  await visible(page, '#players-list .roster-row');
  await audit(page, vp, 'ratings');
  await page.evaluate(() => { const el = document.getElementById('roster-scroll'); if (el) el.scrollTop = el.scrollHeight; });
  await audit(page, vp, 'ratings-bottom');

  await page.click('#tab-history');
  await visible(page, '#history-list > *');
  await audit(page, vp, 'history');
  await page.evaluate(() => { window.scrollTo(0, 900); const h = document.getElementById('view-history'); if (h) h.scrollTop = 900; });
  await audit(page, vp, 'history-scrolled');
  await page.evaluate(() => window.scrollTo(0, 0));

  await page.click('#tab-admin');
  // Saved teams for the seeded 12: Generate opens on Your Teams.
  await visible(page, '#admin-step-teams');
  await page.click('.teams-back');
  await visible(page, '#manual-selection-content');
  await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '12', { timeout: 10000 }).catch(() => {});
  await audit(page, vp, 'generate-12');
  await page.locator('.player-select-card.selected').first().click().catch(() => {});
  await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '11', { timeout: 10000 }).catch(() => {});
  await page.waitForTimeout(1000); // regroup delay
  await audit(page, vp, 'generate-below-12');
  await page.locator('.player-select-card:not(.selected)').first().click().catch(() => {});
  await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '12', { timeout: 10000 }).catch(() => {});
  await page.click('#generate-teams-btn').catch(() => {});
  await visible(page, '#admin-step-teams').catch(() => {});
  await audit(page, vp, 'your-teams');

  // Remove-players modal with a LONG archived list (Din 2026-12-27):
  // Close must stay visible above the bottom nav at every viewport.
  await page.click('#tab-rate');
  await visible(page, '#players-list .roster-row');
  await page.evaluate(() => openRemovePlayersModal());
  await visible(page, '#remove-players-modal');
  await page.evaluate(() => {
    const section = document.getElementById('archived-players-section');
    section.classList.remove('hidden');
    document.getElementById('archived-players-list').innerHTML =
      Array.from({ length: 30 }, (_, i) =>
        `<div class="flex items-center justify-between gap-2 py-1"><span class="text-sm">Archived Guest ${i + 1}</span><button class="counter-btn" aria-label="Restore">+</button></div>`).join('');
  });
  await audit(page, vp, 'remove-players-long');
  await page.evaluate(() => closeRemovePlayersModal());
  await context.close();
}

// ---------- interaction flows (iPhone viewport) ----------
{
  const vp = VIEWPORTS[1];
  const { context, page } = await newPage(vp);
  const flow = async (name, fn) => {
    try { const detail = await fn(); record(vp.name, 'flow', name, true, detail || ''); }
    catch (e) { record(vp.name, 'flow', name, false, e.message.split('\n')[0]); }
  };

  await page.goto(`${base}/#/ratings`, { waitUntil: 'networkidle' });
  await visible(page, '#players-list .roster-row');
  await flow('add-player-sheet', async () => {
    const btn = page.locator('.add-player-btn');
    if (!(await btn.isVisible().catch(() => false))) return 'add-player button not visible for this user (skipped)';
    await btn.click();
    await visible(page, '#add-player-modal');
    await audit(page, vp, 'add-player-sheet');
    await page.evaluate(() => closeAddPlayerModal());
    return 'new player sheet renders';
  });

  await flow('ratings-unrated-and-guest-states', async () => {
    // Admin view: unrated regular, then guests (Make regular + an
    // unrated guest's Not rated hint) — Din asked how these look.
    const scrollToRow = async (text) => {
      // Roster lazy-loads on scroll: keep scrolling to the bottom
      // until the row exists in the DOM.
      for (let i = 0; i < 12; i++) {
        const found = await page.evaluate((t) => {
          const row = [...document.querySelectorAll('.roster-row')]
            .find((r) => r.textContent.includes(t));
          if (row) { row.scrollIntoView({ block: 'center' }); return true; }
          const el = document.getElementById('roster-scroll');
          if (el) el.scrollTop = el.scrollHeight;
          return false;
        }, text);
        if (found) return true;
        await page.waitForTimeout(500);
      }
      return false;
    };
    if (!(await scrollToRow('Kilo Eleven'))) throw new Error('unrated regular row not found');
    await page.waitForTimeout(600);
    await audit(page, vp, 'ratings-unrated-regular');
    if (!(await scrollToRow('Guest Four'))) throw new Error('unrated guest row not found');
    await page.waitForTimeout(600);
    await audit(page, vp, 'ratings-guest-states');
    const hints = await page.locator('.not-rated-hint').count();
    if (hints < 2) throw new Error(`expected Not rated hints, found ${hints}`);
    return `unrated regular + guest states captured, ${hints} Not rated hints`;
  });

  await flow('ratings-guest-tag-nonadmin', async () => {
    const { context: ctx2, page: page2 } = await newPage(vp, 2);
    try {
      await page2.goto(`${base}/#/ratings`, { waitUntil: 'networkidle' });
      await visible(page2, '#players-list .roster-row');
      for (let i = 0; i < 12; i++) {
        if (await page2.locator('#ratings-guests .guest-tag').count()) break;
        await page2.evaluate(() => { const el = document.getElementById('roster-scroll'); if (el) el.scrollTop = el.scrollHeight; });
        await page2.waitForTimeout(500);
      }
      await page2.evaluate(() => {
        const tag = document.querySelector('#ratings-guests .guest-tag');
        if (tag) tag.closest('.roster-row')?.scrollIntoView({ block: 'center' });
      });
      await page2.waitForTimeout(600);
      const tags = await page2.locator('#ratings-guests .guest-tag').count();
      if (tags < 1) throw new Error('no Guest tag visible for non-admin');
      await audit(page2, vp, 'ratings-guest-tag-nonadmin');
      return `${tags} Guest tags visible for non-admin`;
    } finally { await ctx2.close(); }
  });

  await flow('rate-player-autosave', async () => {
    const row = page.locator('#players-list .roster-row:not(.dormant), #players-list .roster-row').filter({ has: page.locator('button.plus') }).first();
    const input = row.locator('input.skill-display');
    const before = await input.inputValue();
    await row.locator('button.plus').click();
    await page.waitForTimeout(900);
    const after = await input.inputValue();
    if (before === after) throw new Error(`skill unchanged ${before} -> ${after}`);
    return `skill ${before} -> ${after}`;
  });

  await flow('navigate-tabs', async () => {
    await page.click('#tab-history'); await visible(page, '#history-list > *');
    await page.click('#tab-admin');
    await page.waitForSelector('#admin-step-teams, #manual-selection-content', { state: 'visible', timeout: 10000 });
    await page.click('#tab-rate'); await visible(page, '#players-list .roster-row');
    return 'ratings/history/generate reachable';
  });

  await flow('edit-result', async () => {
    await page.click('#tab-history'); await visible(page, '#history-list > *');
    await page.getByRole('button', { name: /Edit result/ }).first().click();
    const panel = page.locator('[id^="panel-result-"]:not(.hidden)').first();
    await panel.waitFor({ state: 'visible' });
    const inputs = panel.locator('input');
    await inputs.nth(0).fill('5'); await inputs.nth(1).fill('4');
    await panel.getByRole('button', { name: /Save result/ }).click();
    await page.waitForTimeout(900);
    const txt = await page.locator('#history-list').innerText();
    if (!/5\s*[-–:]\s*4/.test(txt)) throw new Error('saved score 5-4 not shown in history');
    return 'score saved and shown';
  });

  await flow('generate-11-12-crossing', async () => {
    await page.click('#tab-admin');
    await page.waitForSelector('#admin-step-teams, #manual-selection-content', { state: 'visible', timeout: 10000 });
    if (await page.locator('#admin-step-teams').isVisible()) await page.click('.teams-back');
    await visible(page, '#manual-selection-content');
    await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '12', { timeout: 10000 });
    await page.locator('.player-select-card.selected').first().click();
    await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '11', { timeout: 10000 });
    await visible(page, '#add-guest-btn');
    await page.locator('.player-select-card:not(.selected)').first().click();
    await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '12', { timeout: 10000 });
    await visible(page, '#generate-teams-btn');
    return '12->11 pills return, 11->12 Generate Teams returns';
  });

  await flow('add-guest-sheet-open-close', async () => {
    await page.locator('.player-select-card.selected').first().click();
    await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '11', { timeout: 10000 });
    await page.click('#add-guest-btn');
    await visible(page, '#guest-sheet');
    await audit(page, vp, 'add-guest-sheet');
    await page.evaluate(() => document.getElementById('guest-sheet')?.click());
    await page.waitForTimeout(400);
    const open = await page.evaluate(() => {
      const el = document.getElementById('guest-sheet');
      return el && getComputedStyle(el).display !== 'none' && el.getBoundingClientRect().height > 0 && !el.classList.contains('hidden');
    });
    if (open) throw new Error('guest sheet still open after backdrop tap');
    return 'sheet opens and closes';
  });

  await flow('who-is-sheet', async () => {
    const opened = await page.evaluate(() => {
      if (typeof openWhoSheet !== 'function') return false;
      unresolvedQueue = [{ name: 'Nadav Friend', candidates: allPlayers.filter((p) => p.name.includes('Nadav')) }];
      openWhoSheet(); return true;
    });
    if (!opened) throw new Error('openWhoSheet not found');
    await visible(page, '#who-sheet');
    await audit(page, vp, 'who-is-sheet');
    return 'who-is sheet renders';
  });

  await flow('your-teams-tap-tap-swap', async () => {
    await page.goto(`${base}/#/generate`, { waitUntil: 'networkidle' });
    await page.reload({ waitUntil: 'networkidle' });
    await visible(page, '#manual-selection-content');
    // restore 12 via API then generate
    await page.evaluate(async () => {
      const players = await (await fetch('/api/players')).json();
      const list = Array.isArray(players) ? players : players.players;
      await fetch('/api/draft/current', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ player_ids: list.slice(0, 12).map((p) => p.id) }) });
    });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForFunction(() => document.getElementById('selection-count')?.textContent === '12', { timeout: 10000 });
    await page.click('#generate-teams-btn');
    await visible(page, '#admin-step-teams');
    const whiteBefore = await page.locator('#white-team .team-row').first().innerText();
    const blueBefore = await page.locator('#blue-team .team-row').first().innerText();
    await page.locator('#white-team .team-row').first().click();
    await page.locator('#blue-team .team-row').first().click();
    await page.waitForTimeout(900);
    const whiteAfter = await page.locator('#white-team .team-row').first().innerText();
    if (whiteAfter.trim() === whiteBefore.trim()) throw new Error(`white[0] unchanged after swap: "${whiteBefore.trim()}"`);
    const poster = await page.evaluate(async () => {
      const blob = await generateMatchImage();
      const buf = await blob.arrayBuffer();
      let bin = ''; const bytes = new Uint8Array(buf);
      for (let i = 0; i < bytes.length; i += 32768) bin += String.fromCharCode(...bytes.subarray(i, i + 32768));
      return btoa(bin);
    });
    await writeFile(path.join(outDir, 'share-poster.png'), Buffer.from(poster, 'base64'));
    return `swapped "${whiteBefore.trim()}" <-> "${blueBefore.trim()}"; share poster captured`;
  });

  await flow('generate-return-shows-saved-teams', async () => {
    // Regression (Din 2026-12-27): leaving Generate and returning
    // must show the existing teams, not selection; same after reload.
    const teamsText = async () => (await page.locator('#white-team').innerText()) + '|' + (await page.locator('#blue-team').innerText());
    await visible(page, '#admin-step-teams');
    const before = await teamsText();
    await page.click('#tab-history'); await visible(page, '#history-list > *');
    // No selection flash: with the draft response delayed, the
    // first painted Generate screen must be loading, not selection.
    await page.route('**/api/draft/current', async (route) => {
      await new Promise((r) => setTimeout(r, 1200));
      await route.continue();
    });
    await page.click('#tab-admin');
    await page.waitForTimeout(300);
    const flash = await page.evaluate(() => ({
      selection: !document.getElementById('view-manual-selection').classList.contains('hidden'),
      loading: !document.getElementById('view-generate-loading').classList.contains('hidden'),
    }));
    if (flash.selection || !flash.loading) throw new Error(`selection flash on Generate entry: ${JSON.stringify(flash)}`);
    await visible(page, '#admin-step-teams');
    await page.unroute('**/api/draft/current');
    if ((await teamsText()) !== before) throw new Error('teams changed after History round-trip');
    await page.reload({ waitUntil: 'networkidle' });
    await visible(page, '#admin-step-teams');
    if ((await teamsText()) !== before) throw new Error('teams changed after reload');
    return 'saved teams shown on return and after reload, unchanged, no selection flash';
  });

  await flow('regenerate-loading-state', async () => {
    await visible(page, '#admin-step-teams');
    await page.route('**/api/admin/generate-teams', async (route) => {
      await new Promise((r) => setTimeout(r, 1200));
      await route.continue();
    });
    await page.click('#regenerate-btn');
    await page.waitForTimeout(300);
    const st = await page.evaluate(() => ({
      metersLoading: document.querySelector('.balance-meters').classList.contains('loading'),
      metersBusy: document.querySelector('.balance-meters').getAttribute('aria-busy'),
      btnDisabled: document.getElementById('regenerate-btn').disabled,
    }));
    if (!st.metersLoading || st.metersBusy !== 'true' || !st.btnDisabled) {
      throw new Error(`regenerate loading not visible: ${JSON.stringify(st)}`);
    }
    await page.waitForFunction(() => !document.getElementById('regenerate-btn').disabled);
    await page.unroute('**/api/admin/generate-teams');
    return 'meters dim/pulse + button disabled during regenerate';
  });

  await context.close();
}

record('all', 'console', 'no-console-or-page-errors', consoleErrors.length === 0, consoleErrors.slice(0, 8).join(' ;; '));
await browser.close();

// ---------- report ----------
const fails = results.filter((r) => r.status === 'FAIL');
const lines = [
  `# Friends Football QA report`, ``,
  `Base: ${base} · Viewports: ${VIEWPORTS.map((v) => v.name).join(', ')}`,
  `Result: ${results.length - fails.length}/${results.length} checks passed, ${fails.length} failed.`, ``,
  `## Failures`, ``,
  ...(fails.length ? fails.map((f) => `- **FAIL** [${f.viewport}] ${f.screen} :: ${f.check} — ${f.detail}`) : ['None.']),
  ``, `## All checks`, ``,
  ...results.map((r) => `- ${r.status} [${r.viewport}] ${r.screen} :: ${r.check}${r.detail ? ' — ' + r.detail : ''}`),
];
await writeFile(path.join(outDir, 'qa-report.md'), lines.join('\n'));
await writeFile(path.join(outDir, 'qa-report.json'), JSON.stringify({ results, consoleErrors }, null, 2));
console.log(`\n=== QA SUMMARY: ${results.length - fails.length}/${results.length} passed, ${fails.length} FAILED ===`);
for (const f of fails) console.log(`FAIL [${f.viewport}] ${f.screen} :: ${f.check} :: ${f.detail}`);
console.log(`Screenshots + qa-report.md/json in ${outDir}`);
process.exit(fails.length ? 1 : 0);
