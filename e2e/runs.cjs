// Tries the page on a run of the simulator in a real browser. The run may be
// going on or done, and needs some hours, so that all feeds have delivered:
//
//	sim hifi -run runs/demo -speed 0 & tracker feeds -in runs/demo/in -out runs/demo/out &
//	npm install --no-save playwright && VIZ_RUN=demo node e2e/runs.cjs
//
// VIZ_URL says where the page is, SHOTS where to put screenshots, CHROME which
// browser to use. Give a part of a name to run one test only.
const { chromium } = require('playwright');
const assert = require('node:assert');
const base = process.env.VIZ_URL || 'http://localhost:8080', run = process.env.VIZ_RUN || 'demo', shots = process.env.SHOTS;
const FEEDS = ['mti', 'signals', 'imagery', 'classification', 'self_reports'];

const trouble = [];
const get = async path => { const r = await fetch(`${base}/api/${path}`); assert(r.ok, `${path}: ${r.status}`); return r.json(); };
async function open(browser, hash = '', size = { width: 1280, height: 720 }) {
  const page = await browser.newPage({ viewport: size, deviceScaleFactor: shots ? 2 : 1 });
  page.on('pageerror', e => trouble.push(e.stack));
  page.on('response', r => { if (r.status() >= 400) trouble.push(`${r.status()} ${r.url()}`); });
  await page.goto(`${base}/#ds=${run}${hash}`);
  await page.waitForFunction(() => window.viz?.settled && document.querySelector('.leaflet-over-pane img'));
  return page;
}
const settled = async page => { await page.waitForTimeout(350); await page.waitForFunction(() => window.viz.settled); await page.waitForLoadState('networkidle'); await page.waitForTimeout(250); };
const shoot = async (page, name) => { if (shots) await page.screenshot({ path: `${shots}/${name}.jpg`, type: 'jpeg', quality: 72 }); };
const count = (page, feed) => page.locator(`[data-count=${feed}]`).innerText().then(t => parseFloat(t.replaceAll(',', '')) * (t.includes('million') ? 1e6 : 1) || 0);

// one finds an item of a feed, and the moment at which it was the newest.
async function one(set, feed, want = () => true) {
  const h = await get(`feeds/${run}?t=${Date.parse(set.to)}&by=arrival`), bins = h.bins.filter(b => b.feed === feed);
  assert(bins.length, `the run has no files of ${feed} yet`);
  for (const b of bins.reverse()) {
    const t = Math.min(Date.parse(b.t) + h.step * 1000, Date.parse(set.to));
    // Look for something to click all over the run's area.
    for (const [lon, lat] of grid(await get(`runs/${run}`))) {
      const hits = await get(`pick/${run}?${new URLSearchParams({ t, back: h.step, by: 'arrival', layers: feed, lon, lat, z: 5 })}`);
      const hit = hits.find(x => x.feed === feed && want(x));
      if (hit) return { ...hit, t, back: h.step };
    }
  }
  assert.fail(`nothing of ${feed} can be clicked`);
}
function grid({ box: [w, s, e, n] }) {
  const out = [];
  for (let d = 0; d < 6; d++) for (let i = -d; i <= d; i++) for (let j = -d; j <= d; j++) if (Math.max(Math.abs(i), Math.abs(j)) === d) out.push([(w + e) / 2 + i * .6, (s + n) / 2 + j * .5]);
  return out;
}

const tests = {
  async 'a run opens with its feeds, and switches change what shows'(browser, set) {
    const page = await open(browser);
    assert.equal(await page.locator('#feeds-section').isVisible(), true);
    assert.equal(await page.locator('#meas-section').isVisible(), false);
    await page.evaluate(t => { viz.slider.on.change(t, true); }, (Date.parse(set.from) + Date.parse(set.to)) / 2);
    await settled(page);
    assert(await count(page, 'mti') > 0, 'no radar detections in view');
    const shown = () => page.locator('#counts b').first().innerText();
    const all = await shown();
    await page.locator('[data-layer=mti]').uncheck();
    // The numbers follow the picture.
    await page.waitForFunction(all => document.querySelector('#counts b').innerText !== all, all, { timeout: 5e3 });
    await page.locator('[data-layer=mti]').check();
    // By the time of measurement, with what was still on its way and without.
    await page.selectOption('#by', 'measured'); await settled(page);
    const known = await count(page, 'signals') + await count(page, 'self_reports');
    await page.locator('#known').uncheck(); await settled(page);
    assert(await count(page, 'signals') + await count(page, 'self_reports') > known, 'files that were on their way are added');
    assert(page.url().includes('by=measured') && page.url().includes('known=0'));
    await page.reload(); await page.waitForFunction(() => window.viz?.settled);
    assert.equal(await page.locator('#by').inputValue(), 'measured');
    assert.equal(await page.locator('#known').isChecked(), false);
  },

  async 'each kind of measurement opens a window'(browser, set) {
    for (const feed of FEEDS) {
      const m = await one(set, feed);
      const page = await open(browser, `&t=${m.t}&back=${m.back}&by=arrival&layers=${feed},truth&at=${feed === 'classification' ? 15 : feed === 'imagery' ? 13 : 9},${m.lat},${m.lon}`, { width: 1400, height: 900 });
      await settled(page);
      const at = await page.evaluate(m => { const p = viz.map.latLngToContainerPoint([m.lat, m.lon]), b = viz.map.getContainer().getBoundingClientRect(); return [p.x + b.left, p.y + b.top]; }, m);
      await page.mouse.click(...at);
      await page.waitForFunction(() => document.querySelector('.win .summary, #details .hit'));
      // With several things there, choose it from the list.
      if (!await page.locator('.win').count()) await page.locator('#details .hit', { hasText: m.title }).first().click();
      const win = page.locator('.win').first();
      await win.locator('.summary').waitFor();
      assert.equal(await win.getAttribute('data-feed'), feed);
      const text = await win.innerText();
      for (const word of ['Measured', 'Arrived', 'Delay', 'File in S3', `runs/${run}/in/${feed}/`]) assert(text.includes(word), `the window of ${feed} does not say ${word}`);
      const own = { mti: 'High range resolution profile', signals: 'What it may be', imagery: 'About the image', classification: 'What it may be', self_reports: 'Who it says it is' }[feed];
      assert(text.includes(own), `the window of ${feed} lacks "${own}"`);
      if (feed === 'imagery' || feed === 'classification') await page.waitForFunction(() => { const i = document.querySelector('.photo img'); return i?.complete && i.naturalWidth > 100; });
      const file = await fetch(`${base}/api/item/${run}/${m.id}/raw`);
      assert(file.ok && file.headers.get('content-type') === (feed === 'imagery' ? 'image/tiff' : 'application/json'));
      await settled(page); await page.waitForTimeout(400);
      await shoot(page, feed);
      await page.keyboard.press('Escape');
      assert.equal(await page.locator('.win').count(), 0, 'Escape closes the window');
      await page.close();
    }
  },

  async 'windows move, stack and close'(browser, set) {
    const a = await one(set, 'mti'), b = await one(set, 'self_reports');
    const page = await open(browser, `&t=${a.t}`);
    for (const m of [a, b]) await page.evaluate(id => viz.items.open(id), m.id);
    assert.equal(await page.locator('.win').count(), 2);
    const head = page.locator('.win.front .win-head'), was = await head.boundingBox();
    await page.mouse.move(was.x + 60, was.y + 12); await page.mouse.down(); await page.mouse.move(was.x + 0, was.y + 72, { steps: 4 }); await page.mouse.up();
    const is = await head.boundingBox();
    assert(Math.abs(is.x - was.x + 60) < 3 && Math.abs(is.y - was.y - 60) < 3, `it moved from ${was.x},${was.y} to ${is.x},${is.y}`);
    await page.locator('.win.front .close').click();
    assert.equal(await page.locator('.win').count(), 1);
    await page.setViewportSize({ width: 390, height: 780 });
    const small = await page.locator('.win').boundingBox();
    assert(small.x >= 0 && small.width <= 390, 'it fits a phone');
  },

  async 'a track leads to its measurements'(browser, set) {
    if (!set.tracks) return 'skipped: the run has no tracks';
    // The tracker may be behind the sensors: go to where it is. A tracker that
    // names classes has trucks; the MHT names none, so then any of its tracks.
    const find = async (t, q) => (await get(`search/${run}?t=${t}&q=${q}`)).find(h => h.kind === 'track')?.id;
    let id, t = Date.parse(set.to);
    while (!id && t > Date.parse(set.from)) { t -= 900e3; id = await find(t, 'truck') || await find(t, 'T0'); }
    assert(id, 'no track is found');
    const page = await open(browser, `&t=${t}&layers=tracks,trails,mti,self_reports&at=9,35,33`);
    await page.evaluate(id => { viz.items.on.select('track', id, 8); }, id);
    await page.locator('#details .history .links .hit').first().click();
    await page.locator('.win .summary').waitFor();
    assert((await page.locator('.win').innerText()).includes('Made from'));
    await settled(page); await shoot(page, 'track');
  },

  async 'the panel of the feeds shows files and delays'(browser) {
    const page = await open(browser);
    await page.click('#feeds-open');
    await page.waitForFunction(() => document.querySelectorAll('#feeds-panel svg').length >= 6);
    await shoot(page, 'activity');
    await page.click('#feeds-open');
    assert.equal(await page.locator('#feeds-panel').isVisible(), false);
  },

  async 'what a consistency check found leads to the map'(browser) {
    const trust = await get(`trust/${run}`);
    if (!trust.checked || !trust.findings.length) return 'skipped: no consistency check has found anything in the run';
    const page = await open(browser);
    await page.click('#trust-open');
    const first = page.locator('#trust-body .finding').first();
    await first.waitFor();
    await shoot(page, 'trust');
    const title = await first.locator('strong').innerText();
    await first.click();
    await page.locator('#details h2', { hasText: title }).waitFor();
    assert.equal(await page.locator('#trust-dialog').isVisible(), false);
    await settled(page); await shoot(page, 'finding');
  },

  async 'a running simulation is followed and controlled'(browser, set) {
    if (set.status !== 'running') return 'skipped: the run is not going on';
    const page = await open(browser);
    const time = () => page.evaluate(() => viz.state.t);
    const t0 = await time(); await page.waitForTimeout(5000);
    assert(await time() > t0, 'time goes on');
    await page.click('#run-pause');
    await page.waitForFunction(() => document.getElementById('run-text').textContent === 'Simulation paused', null, { timeout: 15e3 });
    // The map may still have files to catch up on.
    let t1 = await time(), still = false;
    for (let i = 0; i < 20 && !still; i++) { await page.waitForTimeout(3000); const t = await time(); still = t === t1; t1 = t; }
    assert(still, 'time stands still');
    await page.click('#run-pause');
    await page.waitForFunction(() => document.getElementById('run-text').textContent.startsWith('Simulating'), null, { timeout: 15e3 });
    await page.waitForFunction(t => viz.state.t > t, t1, { timeout: 15e3 });
    await shoot(page, 'live');
  },
};

(async () => {
  const set = (await get('datasets')).find(s => s.name === run);
  assert(set?.run, `there is no run named ${run}`);
  const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : {});
  let failed = 0;
  for (const [name, test] of Object.entries(tests)) {
    if (process.argv[2] && !name.includes(process.argv[2])) continue;
    trouble.length = 0;
    try {
      const note = await test(browser, set);
      assert.equal(trouble.length, 0, trouble.join('\n'));
      console.log('ok  ', name, note || '');
    } catch (e) { failed++; console.log('FAIL', name, '\n    ', e.message); }
    for (const c of browser.contexts()) await c.close();
  }
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
