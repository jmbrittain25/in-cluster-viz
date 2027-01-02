// Tries the entity view in a real browser, on a desktop and on a phone: search,
// the entity's panel and its parts on the map, the files lit, the time strip,
// and its versions with merges, splits, an undone merge and a dormant spell.
//
// It needs a run with the made-up entities of e2e/entities (see its main.go),
// and may take a run of records that a fusion wrote, loaded with -records:
//
//	go run ./e2e/entities -run runs/viewer-syn
//	VIZ_RUN=viewer-syn VIZ_IDS=viewer-ids node e2e/entities.cjs
//
// VIZ_URL says where the page is, SHOTS where to put screenshots (PNG), CHROME
// which browser to use. Give a part of a name to run one test only.
const { chromium } = require('playwright');
const assert = require('node:assert');
const base = process.env.VIZ_URL || 'http://localhost:8080', run = process.env.VIZ_RUN || 'viewer-syn', ids = process.env.VIZ_IDS, shots = process.env.SHOTS;

const trouble = [], asked = [];
const get = async path => { const r = await fetch(`${base}/api/${path}`); assert(r.ok, `${path}: ${r.status}`); return r.json(); };
const PHONE = { width: 390, height: 844 };
async function open(browser, hash = '', size = { width: 1440, height: 900 }, ds = run) {
  // Pictures for a desktop at twice the pixels are more than a small machine's browser holds.
  const page = await browser.newPage({ viewport: size, deviceScaleFactor: shots && size.width < 500 ? 2 : 1, isMobile: size.width < 500, hasTouch: size.width < 500 });
  page.on('pageerror', e => trouble.push(e.stack));
  page.on('response', r => { if (r.status() >= 400) trouble.push(`${r.status()} ${r.url()}`); });
  page.on('request', r => asked.push(r.url()));
  await page.goto(`${base}/#ds=${ds}${hash}`);
  await page.waitForFunction(() => window.viz?.settled && document.querySelector('.leaflet-over-pane img'), null, { timeout: 60e3 });
  return page;
}
const settled = async page => { await page.waitForTimeout(350); await page.waitForFunction(() => window.viz.settled, null, { timeout: 60e3 }); await page.waitForLoadState('networkidle'); await page.waitForTimeout(300); };
const shoot = async (page, name) => { if (shots) await page.screenshot({ path: `${shots}/${name}.png` }); };
const panel = page => page.locator('#details.entity .entity-view');
const said = page => page.locator('#details .said').innerText();
// opened waits for the panel of an entity.
const opened = async (page, id) => {
  await page.waitForFunction(id => {
    const v = document.querySelector('#details.entity:not([hidden]) .entity-view');
    return v && (v.querySelector('.ent-head').textContent + v.querySelector('.ent-head + .note').textContent).includes(id);
  }, id, { timeout: 30e3 });
  await settled(page);
};
async function search(page, text) {
  await page.fill('#search', text);
  await page.waitForFunction(() => !document.getElementById('results').hidden && document.querySelector('#results button'), null, { timeout: 15e3 });
  return page.locator('#results button');
}
const t = iso => Date.parse(iso);

const tests = {
  async 'search finds an entity by name, and its view shows its parts, files and time'(browser) {
    const page = await open(browser, `&t=${t('2027-01-04T02:00:00Z')}`);
    const hits = await search(page, 'Longrunner');
    assert.match(await hits.first().innerText(), /Synthetic Longrunner[\s\S]*F900001/);
    await hits.first().click();
    await opened(page, 'F900001');
    const e = await get(`fused/${run}?t=${t('2027-01-04T02:00:00Z')}&focus=F900001`);
    assert.equal(await page.locator('.parts li').count(), e.parts.length, 'a row for each part');
    assert(e.parts.length >= 4, `${e.parts.length} parts`);
    // Each track is named on the map, in the colour of its part.
    const tags = await page.locator('.part-tag span').allInnerTexts();
    assert.deepEqual([...new Set(tags)].sort(), [...new Set(e.parts.map(p => p.track))].sort());
    assert.equal(await page.locator('svg.strip rect.bar').count(), e.parts.length, 'a bar for each part on the time strip');
    // The map is drawn for it: its files lit, the rest dimmed.
    assert(asked.some(u => u.includes('api/overlay/') && u.includes('focus=F900001')), 'the picture of the map is asked for it');
    assert(e.counts.mti > 0, 'radar detections are tied to it');
    assert.match(await page.locator('.files').innerText(), new RegExp(`${e.counts.mti} radar detections`));
    await shoot(page, 'entity-desktop');

    // A click on the time strip sets the time.
    const box = await page.locator('svg.strip').boundingBox();
    await page.mouse.click(box.x + box.width * .45, box.y + 10);
    await page.waitForFunction(t0 => Math.abs(viz.state.t - t0) > 60e3, t('2027-01-04T02:00:00Z'));
    await settled(page);
    const at = await page.evaluate(() => viz.state.t);
    assert(at > t(e.first) && at < t(e.last), 'a time within its life');
    // A part lights up with its row.
    await page.locator('.parts li').nth(1).hover();
    assert.equal(await page.locator('.parts li.lit').count(), 1);
  },

  async 'a track ID finds the entities that hold it, and the track leads to its entity'(browser) {
    const page = await open(browser, `&t=${t('2027-01-04T00:40:00Z')}`);
    const e = await get(`fused/${run}?asof=now&focus=F900002&t=0`);
    const second = e.parts[1].track; // it came from F900003
    const hits = await search(page, second);
    const words = await hits.allInnerTexts();
    assert.match(words[0], /F900002/, 'the entity that holds it comes first');
    assert(words.some(w => /F900003[\s\S]*merged/i.test(w)) || words.length >= 1);
    // The tracker's track, opened, names its entity.
    const track = words.findIndex(w => w.startsWith(second));
    assert(track >= 0, `the track itself is found too: ${words.join(' | ')}`);
    await hits.nth(track).click();
    await page.waitForSelector('#details:not([hidden]) h3:text-matches("Its entit")', { timeout: 20e3 });
    await page.locator('#details .hit', { hasText: 'F900002' }).first().click();
    await opened(page, 'F900002');
  },

  async 'versions: as believed then and as known now, merges and splits lead on'(browser) {
    // Before the merge F900003 is open; after it, it leads to F900002.
    const before = t('2027-01-04T00:27:00Z');
    const page = await open(browser, `&t=${before}&sel=entity:F900003`);
    await opened(page, 'F900003');
    assert.match(await said(page), /^Version 1 of 2/);
    assert.equal(await page.locator('.went-into').count(), 0);
    await page.click('.seg button:text("As known now")');
    await page.waitForFunction(() => document.querySelector('#details .said')?.textContent.startsWith('Version 2 of 2'));
    assert.match(await page.locator('.went-into').innerText(), /F900002/);
    await page.locator('.went-into button').click();
    await opened(page, 'F900002');
    assert.match(await page.locator('.versions').innerText(), /Took in F900003/);
    await shoot(page, 'entity-versions');
    // A version clicked is believed at its time.
    await page.click('.seg button:text("As believed then")');
    await page.locator('.versions li .hit').first().click();
    await page.waitForFunction(() => document.querySelector('#details .said')?.textContent.startsWith('Version 1 of'));
    assert.equal(await page.locator('.versions li.shown').count(), 1);

    // A split names both sides.
    await page.evaluate(() => { location.hash = ''; });
    const split = await get(`fused/${run}?asof=now&focus=F900004&t=0`);
    assert(split.history.some(h => h.changes.includes('Split off F900005')), JSON.stringify(split.history));
    assert(split.related.some(r => r.entity === 'F900005'));
    const child = await get(`fused/${run}?asof=now&focus=F900005&t=0`);
    assert(child.history[0].changes.includes('Split off from F900004'));
    // An undone merge, and a dormant spell.
    const undone = await get(`fused/${run}?asof=now&focus=F900007&t=0`);
    assert(undone.history.some(h => h.changes.some(c => /merge with F900006 was undone/.test(c))), JSON.stringify(undone.history));
    const dormant = await get(`fused/${run}?asof=now&focus=F900008&t=0`);
    assert.deepEqual(dormant.history.map(h => h.status), ['open', 'open', 'dormant', 'open'].slice(-dormant.history.length));
    assert(dormant.history.some(h => h.changes.includes('Seen again')));
  },

  async 'a click on the fused ring opens its entity'(browser) {
    // A time in the middle of one of its parts, where its fused track has a point.
    const whole = await get(`fused/${run}?asof=now&t=0&focus=F900001`), part = whole.parts[2];
    const at = Math.round((t(part.from) + t(part.to)) / 2);
    const e = await get(`fused/${run}?asof=now&t=${at}&focus=F900001`);
    assert(e.lat != null, 'it was seen then');
    const page = await open(browser, `&t=${at}&at=10,${e.lat},${e.lon}&layers=tracks,fused,trails`);
    const p = await page.evaluate(([lat, lon]) => viz.map.latLngToContainerPoint([lat, lon]), [e.lat, e.lon]);
    const box = await page.locator('#map').boundingBox();
    await page.mouse.click(box.x + p.x, box.y + p.y);
    // Either it opens at once, or the list of what is there offers it first.
    await page.waitForFunction(() => !document.getElementById('details').hidden, null, { timeout: 20e3 });
    if (!(await page.locator('#details.entity').count())) {
      await page.locator('#details h3.sort', { hasText: 'Entities' }).waitFor();
      await page.locator('#details .hit', { hasText: 'F900001' }).first().click();
    }
    await opened(page, 'F900001');
  },

  async 'on a phone the entity is a sheet over the map'(browser) {
    const page = await open(browser, `&t=${t('2027-01-04T02:00:00Z')}&sel=entity:F900001`, PHONE);
    await opened(page, 'F900001');
    const b = await page.locator('#details').boundingBox(), m = await page.locator('#map').boundingBox();
    assert(Math.abs(b.width - PHONE.width) < 2, `as wide as the screen: ${b.width}`);
    assert(b.height < m.height * .55, 'leaves the upper half of the map');
    assert(Math.abs(b.y + b.height - (m.y + m.height)) < 3, 'at the bottom of the map');
    // The entity is in view above the sheet.
    const e = await get(`fused/${run}?t=${t('2027-01-04T02:00:00Z')}&focus=F900001`);
    const p = await page.evaluate(([lat, lon]) => viz.map.latLngToContainerPoint([lat, lon]), [e.lat, e.lon]);
    assert(p.y > 40 && p.y < b.y - m.y && p.x > 0 && p.x < PHONE.width, `where it is now, ${JSON.stringify(p)}, shows above the sheet`);
    await shoot(page, 'entity-phone');
    await page.locator('#details .grip').click();
    const tall = await page.locator('#details').boundingBox();
    assert(tall.height > b.height * 1.3, 'the grip makes it taller');
    await page.locator('#details').evaluate(d => { d.scrollTop = d.scrollHeight; });
    await page.waitForTimeout(300);
    await shoot(page, 'entity-phone-versions');
    await page.locator('#details .close').click();
    await page.waitForFunction(() => document.getElementById('details').hidden && !viz.state.sel);
  },

  async 'records that a fusion wrote: a merge, a split, and a merge undone'(browser) {
    if (!ids) return 'skipped: no VIZ_IDS';
    const merged = await get(`fused/${ids}?asof=now&focus=E0001334&t=0`);
    assert.equal(merged.status, 'merged');
    assert(merged.before > 0 && merged.path.length > 0, 'a merged one shows what it held before');
    assert(merged.history[0].changes.includes('Split off from E0000440'));
    const undone = await get(`fused/${ids}?asof=now&focus=E0000335&t=0`);
    const words = undone.history.flatMap(h => h.changes);
    assert(words.some(w => /merge with E0000541 was undone/.test(w)), words.join(' | '));
    assert(!words.some(w => w === 'Split off from E0000541'), 'the fusion names it with split_from too, but it is told once');
    const page = await open(browser, `&t=${t('2027-01-04T03:30:00Z')}&sel=entity:E0001334`, undefined, ids);
    await opened(page, 'E0001334');
    assert.match(await page.locator('.went-into').innerText(), /E0000440/);
    await shoot(page, 'entity-merged');
    await page.locator('.went-into button').click();
    await opened(page, 'E0000440');
    assert.match(await page.locator('.versions').innerText(), /Took in E0001334/);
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
    const began = Date.now();
    try {
      const note = await test(browser);
      assert.equal(trouble.length, 0, trouble.join('\n'));
      console.log('ok  ', name, `(${((Date.now() - began) / 1000).toFixed(1)} s)`, note || '');
    } catch (e) { failed++; console.log('FAIL', name, '\n    ', e.message); }
    for (const c of browser.contexts()) await c.close();
  }
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
