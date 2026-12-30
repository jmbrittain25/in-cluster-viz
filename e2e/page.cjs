// Tries the page in a real browser, against everything running as compose.yaml
// starts it and the recording scenarios/demo:
//
//	docker compose up -d --build && docker compose run --rm scenario -duration 10m && docker compose run --rm track
//	npm install --no-save playwright-core && node e2e/page.cjs
//
// It uses the Chrome that is installed, or the browser at CHROME. Give a part of a
// name to run one test only.
const { chromium } = require('playwright-core');
const assert = require('node:assert'), fs = require('node:fs');
const base = process.env.VIZ_URL || 'http://localhost:8080';
const size = { width: 1400, height: 800 };

const trouble = [];
async function open(browser, hash = '', before) {
  const page = await browser.newPage({ viewport: size });
  page.on('pageerror', e => trouble.push(e.stack));
  page.on('response', r => { if (r.status() >= 400) trouble.push(`${r.status()} ${r.url()}`); });
  if (before) await page.addInitScript(before);
  await page.goto(`${base}/${hash}`);
  return page;
}

// settled waits until the map shows full detail and the numbers for it.
async function settled(page) {
  await page.waitForTimeout(400);
  await page.waitForFunction(() => !document.querySelector('.leaflet-frame-pane img') && document.querySelector('.leaflet-over-pane img')
    && ![...document.querySelectorAll('.leaflet-meas-pane .leaflet-layer')].some(l => l.style.opacity === '0'));
  await page.waitForLoadState('networkidle');
}
const count = async (page, what) => {
  const text = (await page.locator('#counts span', { hasText: what }).first().innerText()).replaceAll(',', '');
  return parseFloat(text) * (text.includes('million') ? 1e6 : 1);
};

// differing counts the pixels that are not the same in two screenshots.
const differing = (page, a, b) => page.evaluate(async shots => {
  const [x, y] = await Promise.all(shots.map(async s => {
    const img = new Image();
    img.src = 'data:image/png;base64,' + s;
    await img.decode();
    const c = new OffscreenCanvas(img.width, img.height).getContext('2d');
    c.drawImage(img, 0, 0);
    return c.getImageData(0, 0, img.width, img.height).data;
  }));
  let n = 0;
  let left = 1e9, top = 1e9, right = 0, bottom = 0;
  for (let i = 0; i < x.length; i += 4) {
    if (Math.abs(x[i] - y[i]) + Math.abs(x[i + 1] - y[i + 1]) + Math.abs(x[i + 2] - y[i + 2]) <= 40) continue;
    const at = [i / 4 % innerWidth, Math.floor(i / 4 / innerWidth)];
    n++; left = Math.min(left, at[0]); right = Math.max(right, at[0]); top = Math.min(top, at[1]); bottom = Math.max(bottom, at[1]);
  }
  return { n, where: `${left},${top} to ${right},${bottom}` };
}, [a.toString('base64'), b.toString('base64')]);

// state tells what a page shows, for when something is wrong with it.
const state = page => page.evaluate(() => ({
  url: location.hash, clock: document.getElementById('clock-time').textContent, counts: document.getElementById('counts').innerText,
  hidden: document.hidden, toast: document.getElementById('toast').textContent, size: [innerWidth, innerHeight, devicePixelRatio],
  layers: [...document.querySelectorAll('.leaflet-meas-pane .leaflet-layer')].map(l => `${l.style.opacity}: ${[...l.querySelectorAll('img')].filter(i => i.complete && i.naturalWidth).length} of ${l.querySelectorAll('img').length}`),
  base: [...document.querySelectorAll('.leaflet-tile-pane img')].map(i => i.naturalWidth).join(), overlays: document.querySelectorAll('.leaflet-over-pane img').length,
  frames: document.querySelectorAll('.leaflet-frame-pane img').length,
}));

const tests = {
  async 'live data shows, whatever this computer takes the time to be'(browser) {
    const page = await open(browser, '', () => { const real = Date.now; Date.now = () => real() + 300e3; });
    // Fresh from the start, the tracker needs a moment to be sure of its tracks.
    await page.waitForFunction(() => [...document.querySelectorAll('#counts span')].slice(0, 3).filter(e => /^[1-9]/.test(e.textContent)).length === 3, null, { timeout: 90e3 });
    await page.waitForTimeout(3000);
    const [h, m, s] = (await page.locator('#clock-time').innerText()).split(':').map(Number);
    const off = ((Date.now() / 1000 - (h * 3600 + m * 60 + s)) % 86400 + 86400) % 86400;
    assert(off < 20, `the live time is ${off} s behind`);
  },

  async 'a recording loads from the menu'(browser) {
    const page = await open(browser);
    await page.click('#dataset');
    await page.getByRole('button', { name: 'Load scenarios/demo' }).click();
    const row = page.locator('#sets .set', { hasText: 'demo' });
    await row.getByText('with truth').waitFor({ timeout: 90e3 });
    await page.getByText('demo is ready').waitFor({ timeout: 90e3 });
    await row.getByRole('button', { name: 'Open' }).click();
    await settled(page);
    assert(await count(page, 'measurement') > 1e5, 'hardly any measurements');
    assert(await count(page, 'track') > 100, 'hardly any tracks');
  },

  async 'moving about by hand gives the same map as a fresh page'(browser) {
    const page = await open(browser, '#ds=demo&back=300&ahead=0&layers=measurements,tracks&at=3,55,-110');
    await settled(page);
    for (const move of ['in', 'out', 'out', 'pan', 'in', 'in', 'pan']) {
      if (move === 'pan') {
        await page.mouse.move(900, 400); await page.mouse.down(); await page.mouse.move(700, 300, { steps: 8 });
        await page.waitForTimeout(250); await page.mouse.up(); // at rest, so that it does not glide on
      } else await page.click('.leaflet-control-zoom-' + move);
      await page.waitForTimeout(600);
      await settled(page);
      await page.mouse.move(120, 250);
      const other = await open(browser, new URL(page.url()).hash);
      await settled(other);
      await other.mouse.move(120, 250);
      const shots = [await page.screenshot(), await other.screenshot()], { n, where } = await differing(page, ...shots);
      if (n >= 50) shots.forEach((s, i) => fs.writeFileSync(`e2e-differs-${i + 1}.png`, s));
      assert(n < 50, `${n} pixels differ after "${move}", within ${where}`);
      await other.close();
    }
  },

  async 'dragging time shows pictures on the way and full detail after'(browser) {
    const page = await open(browser, '#ds=demo&back=300&ahead=600&at=3,30,20');
    await settled(page);
    await page.evaluate(() => {
      window.rough = 0;
      new MutationObserver(all => { for (const m of all) for (const n of m.addedNodes) if (n.nodeName === 'IMG' && n.closest('.leaflet-frame-pane')) window.rough++; })
        .observe(document.getElementById('map'), { childList: true, subtree: true });
    });
    const before = await page.locator('#clock-time').innerText(), r = await page.locator('#slider').boundingBox();
    await page.mouse.move(r.x + r.width * .7, r.y + 25); await page.mouse.down();
    for (let i = 0; i < 80; i++) { await page.mouse.move(r.x + r.width * .7 - i * 3, r.y + 25); await page.waitForTimeout(25); }
    await page.mouse.up();
    await settled(page);
    assert(await page.evaluate(() => window.rough) >= 3, 'no pictures while dragging');
    assert.notEqual(await page.locator('#clock-time').innerText(), before);
  },

  async 'an exact time can be typed'(browser) {
    const page = await open(browser, '#ds=demo&at=3,30,20');
    await settled(page);
    const [h, m] = (await page.locator('#clock-time').innerText()).split(':'), want = `${h}:${m}:07`;
    await page.keyboard.press('t');
    await page.keyboard.type(want); await page.keyboard.press('Enter');
    await settled(page);
    assert.equal(await page.locator('#clock-time').innerText(), want);
    await page.click('#clock-set');
    await page.keyboard.type('noon'); await page.keyboard.press('Enter');
    await page.getByText('Type a time in UTC').waitFor();
    await page.keyboard.press('Escape');
    assert.equal(await page.locator('#clock-time').innerText(), want);
  },

  async 'a track can be found, and a link to it opened in the same page'(browser) {
    const page = await open(browser, '#ds=demo');
    await settled(page);
    await page.fill('#search', 'T00');
    await page.keyboard.press('Enter'); // before the answer is there
    await page.locator('#details').getByText('Heading').waitFor();
    const link = page.url();
    assert(link.includes('sel=track:T00'), link);
    await settled(page);
    const paste = url => Promise.all([page.waitForEvent('load'), page.evaluate(u => { location.href = u; }, url)]);
    await paste(`${base}/#ds=demo&at=4,10,10`);
    await settled(page);
    assert(await page.locator('#details').isHidden());
    await paste(link);
    await page.locator('#details').getByText('Heading').waitFor();
  },

  async 'tracker scores show'(browser) {
    const page = await open(browser, '#ds=demo');
    await page.click('#scores-open');
    await page.locator('#scores-body').getByText('Where it went wrong').waitFor();
    assert(await page.locator('#scores-body svg path').count() > 5, 'no charts');
  },
};

(async () => {
  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : { channel: 'chrome' });
  console.log('browser', browser.version());
  let failed = 0;
  for (const [name, test] of Object.entries(tests)) {
    if (!name.includes(process.argv[2] || '')) continue;
    trouble.length = 0;
    const began = Date.now();
    let why = '';
    try { await test(browser); } catch (e) { why = e.message; }
    if (!why && trouble.length) why = trouble.join('\n');
    if (why) {
      failed++;
      for (const c of browser.contexts()) for (const page of c.pages()) {
        await page.screenshot({ path: `e2e-failure-${failed}.png` }).catch(() => {});
        why += '\n' + JSON.stringify(await state(page).catch(e => e.message));
      }
    }
    for (const c of browser.contexts()) await c.close();
    console.log(`${why ? 'FAIL' : 'ok  '} ${name} (${((Date.now() - began) / 1000).toFixed(1)} s)${why && '\n' + why}`);
  }
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
