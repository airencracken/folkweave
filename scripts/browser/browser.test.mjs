import { findBrowser, reservePort, spawnServer, stopProcess } from '../browser-runtime.mjs';
import { act, assertReadingPosition, checkSuiteControls } from '../browser-controls.mjs';
import { before, after, test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { mkdir, readFile } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright';

const root = fileURLToPath(new URL('../../', import.meta.url));
let server, browser, origin, signedInState;
before(async () => {
  const port=await reservePort();origin='http://127.0.0.1:'+port;
  server=await spawnServer(process.env.FOLKWEAVE_BINARY || root+'dist/folkweave',['demo','--listen','127.0.0.1:'+port],{env:{...process.env,FOLKWEAVE_BACKUP_INTERVAL:'0',FOLKWEAVE_APPS:'[{"id":"witmoot","url":"https://suite.example.org"}]'},health:origin+'/healthz'});
  browser = await chromium.launch({ executablePath: await findBrowser({ required: true }), headless: true, args: ['--no-sandbox'] });
  await mkdir(root + 'dist/screenshots', { recursive: true });
  const preview = await browser.newContext({ viewport: {width:1280,height:1100} });
  const page = await preview.newPage(); await signIn(page);
  signedInState = await preview.storageState();
  await page.screenshot({path:root+'dist/screenshots/first-pass-desktop.png'});
  await page.setViewportSize({width:390,height:1000});
  await page.screenshot({path:root+'dist/screenshots/first-pass-mobile.png'});
  await preview.close();
});
after(async () => { if (browser) await browser.close(); await stopProcess(server); });

test('owners can pin a post without JavaScript', async () => {
  const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto(origin);
    const post = await page.locator('a.post-date').first().getAttribute('href');
    await page.goto(new URL(post, origin).href);
    await page.getByRole('button', { name: 'Pin to timeline', exact: true }).click();
    await page.getByRole('button', { name: 'Unpin from timeline', exact: true }).waitFor();
    await page.goto(origin);
    const pins = page.getByRole('region', { name: 'Pinned posts' });
    await pins.getByRole('link').click();
    await page.getByRole('button', { name: 'Unpin from timeline', exact: true }).click();
    await page.getByRole('button', { name: 'Pin to timeline', exact: true }).waitFor();
    await page.goto(origin);
    assert.equal(await pins.count(), 0);
  } finally {
    await context.close();
  }
});

test('On this day is available from Catch up without JavaScript', async () => {
  const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: false, viewport: {width: 320, height: 960} });
  try {
    const page = await context.newPage();
    await page.goto(origin + '/catch-up');
    await page.getByRole('link', {name: 'On this day', exact: true}).click();
    await page.getByRole('heading', {name: 'On this day', exact: true}).waitFor();
    await page.getByText('There are no posts from this date in earlier years.', {exact: true}).waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
  } finally {
    await context.close();
  }
});

async function signIn(page) {
  await page.goto(origin + '/login');
  await act(page.getByLabel('Username', { exact: true }), 'fill', 'demo');
  await act(page.getByLabel('Password', { exact: true }), 'fill', 'folkweave-demo-only');
  await act(page.getByRole('button', { name: 'Sign in', exact: true }), 'click');
  await page.waitForURL(origin + '/');
}

test('mascot and plain account controls work on desktop and mobile', async () => {
  for (const width of [320, 1280]) for (const colorScheme of ['light', 'dark']) {
    const context = await browser.newContext({ viewport: { width, height: 1000 }, colorScheme });
    const page = await context.newPage();
    await page.goto(origin + '/login');
    const mascot = page.getByRole('img', { name: 'Folkweave’s loom mascot', exact: true });
    assert.equal(await mascot.evaluate(img => img.complete && img.naturalWidth === 256), true);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    await page.screenshot({ path: root + `dist/screenshots/login-${width}-${colorScheme}.png`, fullPage: true });
    await signIn(page);
    const administration = page.getByRole('navigation', { name: 'Main', exact: true }).getByRole('link', { name: 'Admin', exact: true });
    assert.equal(await administration.isVisible(), true);
    await act(administration, 'click');
    await page.getByRole('heading', { name: 'Settings', exact: true }).waitFor();
    await page.getByRole('heading', { name: 'Backups', exact: true }).waitFor();
    await page.goto(origin + '/');
    await checkSuiteControls(page, { apps: true });
    await act(page.getByRole('link', { name: 'Your account', exact: true }), 'click');
    await page.getByRole('heading', { name: 'Account', exact: true }).waitFor();
    await page.getByRole('heading', { name: 'Export your data', exact: true }).waitFor();
    await page.getByRole('heading', { name: 'Times and dates', exact: true }).waitFor();
    await act(page.getByRole('navigation', { name: 'Main', exact: true }).getByRole('link', { name: 'Admin', exact: true }), 'click');
    const adminNav = page.getByRole('navigation', { name: 'Administration', exact: true });
    for (const [name, heading] of [['Invitations', 'Invitations'], ['Metrics', 'Instance metrics'], ['Settings', 'Settings']]) {
      await act(adminNav.getByRole('link', { name, exact: true }), 'click');
      await page.getByRole('heading', { name: heading, exact: true }).waitFor();
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, `${name} overflow`);
    }
    await page.getByRole('heading', { name: 'Backups', exact: true }).waitFor();
    assert.equal(await page.getByLabel('Group name', { exact: true }).inputValue(), 'The Sunday Folks');
    assert.equal(await page.locator('.brand img').evaluate(img => img.complete && img.naturalWidth === 256), true);
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    await page.screenshot({ path: root + `dist/screenshots/settings-${width}-${colorScheme}.png`, fullPage: true });
    await context.close();
  }
});

for (const javaScriptEnabled of [true, false]) {
  test(`back to the same timeline post with JavaScript ${javaScriptEnabled ? 'on' : 'off'}`, async () => {
    const context = await browser.newContext({
      storageState: signedInState, javaScriptEnabled, viewport: {width: 390, height: 420},
    });
    try {
      const page = await context.newPage();
      await page.goto(origin + '/');
      const post = page.locator('#feed .post').nth(1);
      const postID = await post.getAttribute('id');
      const permalink = post.locator('.post-date');
      await permalink.evaluate(link => link.scrollIntoView({block: 'center'}));
      const scroll = await page.evaluate(() => scrollY);
      assert.ok(scroll > 300);
      await permalink.click();
      const back = page.getByRole('link', {name: 'Back to the timeline', exact: true});
      await back.waitFor();
      await page.goBack();
      await page.waitForFunction(y => Math.abs(scrollY - y) <= 8, scroll);
      assert.equal(page.url(), origin + '/');
      await permalink.click();
      await back.click();
      assert.equal(page.url(), origin + '/#' + postID);
      await assertReadingPosition(page, '#' + postID + ' .post-date');
    } finally {
      await context.close();
    }
  });
}

for (const javascript of [true, false]) for (const width of [320, 390, 768, 1280]) {
  test(`timeline, photo post, reply, and bookmark: JS=${javascript}, width=${width}`, async () => {
    const context = await browser.newContext({ javaScriptEnabled: javascript, viewport: { width, height: 960 }, colorScheme: width === 390 || width === 1280 ? 'dark' : 'light' });
    const page = await context.newPage();
    const errors = []; page.on('pageerror', error => errors.push(error.message));
    if (javascript) await page.addInitScript(() => { window.cspViolations = []; document.addEventListener('securitypolicyviolation', event => window.cspViolations.push(event.violatedDirective)); });
    await signIn(page);
    const adminLink = page.getByRole('navigation', { name: 'Main', exact: true }).getByRole('link', { name: 'Admin', exact: true });
    assert.equal(await adminLink.isVisible(), true);
    await act(adminLink, 'click');
    await page.getByRole('heading', { name: 'Settings', exact: true }).waitFor();
    await page.goto(origin + '/');
    await page.locator('#feed .post').first().waitFor();
    const source = await page.locator('#feed .photos img').first().getAttribute('src');
    const response = await context.request.get(origin + source); assert.equal(response.status(), 200);
    const photo = await response.body();
    const text = `A quiet first post ${javascript}-${width}`;
    await act(page.locator('#post-body'), 'fill', text);
    if (javascript && width === 320) {
      await act(page.locator('#photos'), 'setInputFiles', { name: 'invalid.jpg', mimeType: 'image/jpeg', buffer: Buffer.from('not a photograph') });
      await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
      await page.locator('#composer-error [role=alert]').waitFor();
      assert.equal(await page.locator('#post-body').inputValue(), text);
      assert.equal(await page.locator('#photos').evaluate(input => input.files.length), 1);
    }
    await act(page.locator('#photos'), 'setInputFiles', { name: 'woodland.jpg', mimeType: 'image/jpeg', buffer: photo });
    if (javascript) {
      await act(page.locator('.photo-draft input'), 'fill', 'A woodland path with a pale sky');
      assert.equal(await page.locator('.photo-draft').count(), 1);
    } else await act(page.getByLabel('Photo 1 description', { exact: true }), 'fill', 'A woodland path with a pale sky');
    await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
    const post = page.locator('#feed .post').filter({ hasText: text });
    await post.waitFor();
    assert.equal(await post.locator('img[alt="A woodland path with a pale sky"]').count(), 1);
    assert.equal(await page.locator('#post-body').inputValue(), '');
    await act(post.getByRole('link', { name: 'Reply', exact: true }), 'click');
    await act(page.locator('#reply-body'), 'fill', 'Good to see this here.');
    await act(page.getByRole('button', { name: 'Post reply', exact: true }), 'click');
    await page.locator('.reply .body-text').filter({ hasText: 'Good to see this here.' }).waitFor();
    assert.equal(await page.locator('#reply-body').inputValue(), '');
    assert.equal(await page.locator('.remove-post').count(), 1, 'reply refresh duplicated post controls');
    await act(page.getByRole('button', { name: 'Save', exact: true }), 'click');
    await page.getByRole('button', { name: 'Saved', exact: true }).waitFor();
    await act(page.getByRole('link', { name: 'Saved', exact: true }), 'click');
    await page.locator('#feed .post').filter({ hasText: text }).waitFor();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth);
    assert.equal(overflow, false, 'horizontal overflow');
    assert.deepEqual(errors, [], 'browser exceptions');
    if (javascript) assert.deepEqual(await page.evaluate(() => window.cspViolations), [], 'CSP violations');
    await page.screenshot({ path: root + `dist/screenshots/saved-${javascript}-${width}.png`, fullPage: true });
    await context.close();
  });
}

for (const javascript of [true, false]) {
  test(`browse post photos and search with JavaScript ${javascript ? 'on' : 'off'}`, async () => {
    const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: javascript, viewport: { width: 320, height: 960 } });
    try {
      const page = await context.newPage();
      await page.goto(origin + '/');
      const gallery = page.locator('#feed .post').filter({ hasText: 'Took the long way home' }).locator('.photos a');
      await gallery.first().click();
      await page.getByText('Photo 1 of 2', { exact: true }).waitFor();
      const firstPhoto = page.url();
      assert.match(await page.locator('figcaption').innerText(), /woodland path/);
      assert.equal(await page.getByRole('link', { name: 'Previous photo' }).count(), 0);
      await page.getByRole('link', { name: 'Next photo' }).click();
      await page.getByText('Photo 2 of 2', { exact: true }).waitFor();
      assert.equal(await page.getByRole('link', { name: 'Next photo' }).count(), 0);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await page.getByRole('link', { name: 'Previous photo' }).click();
      assert.equal(page.url(), firstPhoto);
      await page.getByRole('link', { name: 'Back to post' }).click();
      assert.equal(page.url(), firstPhoto.split('/photos/')[0]);

      await page.getByRole('link', { name: 'Search', exact: true }).click();
      await page.getByRole('searchbox').fill('flask');
      await page.getByRole('button', { name: 'Search', exact: true }).click();
      await page.getByRole('link', { name: 'Reply by Jules', exact: true }).click();
      const id = new URL(page.url()).hash;
      assert.match(id, /^#reply-\d+$/);
      assert.match(await page.locator(id).innerText(), /I can bring the flask/);
      await page.getByRole('link', {name: 'Back to search results', exact: true}).click();
      const returned = new URL(page.url());
      assert.equal(returned.pathname, '/search');
      assert.equal(returned.searchParams.get('q'), 'flask');
      assert.match(returned.hash, /^#result-/);
      // The address changes before the page has arrived, so wait for the result.
      await page.locator(returned.hash).getByRole('link', {name: 'Reply by Jules'}).waitFor();

      await page.locator(returned.hash).getByRole('link', {name: 'Reply by Jules'}).click();
      await page.locator('article.post').getByRole('button', {name: 'Save', exact: true}).click();
      await page.locator('article.post').getByRole('button', {name: 'Saved', exact: true}).waitFor();
      await page.getByRole('link', {name: 'Saved', exact: true}).click();
      await page.getByRole('link', {name: 'Search saved posts', exact: true}).click();
      assert.equal(await page.getByLabel('Only in my saved discussions').isChecked(), true);
      await page.getByRole('searchbox').fill('flask');
      await page.getByRole('button', {name: 'Search', exact: true}).click();
      await page.getByRole('link', {name: 'Reply by Jules', exact: true}).waitFor();
      assert.equal(new URL(page.url()).searchParams.get('scope'), 'saved');
      await page.getByRole('link', {name: 'Reply by Jules', exact: true}).click();
      await page.locator('article.post').getByRole('button', {name: 'Saved', exact: true}).click();
      await page.locator('article.post').getByRole('button', {name: 'Save', exact: true}).waitFor();
      await page.getByRole('link', {name: 'Back to search results', exact: true}).click();
      await page.getByText('No results in your saved discussions.', {exact: true}).waitFor();

    } finally {
      await context.close();
    }
  });

  test(`reposts, ten photos, and post deletion with JavaScript ${javascript ? 'on' : 'off'}`, async () => {
    const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: javascript, viewport: { width: 320, height: 960 } });
    try {
      const page = await context.newPage();
      await page.goto(origin + '/');
      const original = page.locator('#feed .post').filter({ hasText: 'Anyone fancy a walk on Saturday?' });
      await original.getByRole('button', { name: 'Repost', exact: true }).click();
      const originalPost = page.getByRole('link', { name: 'Original post', exact: true });
      await originalPost.waitFor();
      assert.equal(await page.locator('.repost-source .author').innerText(), 'Rowan');
      await originalPost.click();
      const reply = page.locator('.reply').filter({ hasText: 'I can bring the flask.' });
      const replyAnchor = '#' + await reply.getAttribute('id');
      await reply.getByRole('button', { name: 'Repost reply', exact: true }).click();
      const originalReply = page.getByRole('link', { name: 'Original reply', exact: true });
      await originalReply.waitFor();
      assert.equal(await page.locator('.repost-source .author').innerText(), 'Jules');
      await originalReply.click();
      assert.equal(new URL(page.url()).hash, replyAnchor);

      await page.getByRole('link', { name: 'Back to the timeline', exact: true }).click();
      assert.equal(await page.locator('#feed .repost-source').count(), 2);
      const source = await page.locator('#feed .photos img').first().getAttribute('src');
      const response = await context.request.get(origin + source);
      assert.equal(response.status(), 200);
      const image = await response.body();
      const body = `Ten photos with JavaScript ${javascript ? 'on' : 'off'}.`;
      const description = 'The last photo in the gallery';
      await act(page.locator('#post-body'), 'fill', body);
      const photos = Array.from({ length: 10 }, (_, i) => ({ name: `photo-${i + 1}.jpg`, mimeType: 'image/jpeg', buffer: image }));
      await page.locator('#photos').setInputFiles(photos);
      if (javascript) {
        const drafts = page.locator('.photo-draft input');
        await drafts.nth(9).fill(description);
        assert.equal(await drafts.count(), 10);
      } else {
        await act(page.getByLabel('Photo 10 description', { exact: true }), 'fill', description);
      }
      await page.getByRole('button', { name: 'Share', exact: true }).click();
      const post = page.locator('#feed .post').filter({ hasText: body });
      const gallery = post.locator('.photos img');
      await gallery.nth(9).waitFor();
      assert.equal(await gallery.count(), 10);
      assert.equal(await gallery.nth(9).getAttribute('alt'), description);
      await post.locator('.post-menu > summary').click();
      await post.locator('.remove-post > summary').click();
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await post.getByRole('button', { name: 'Delete post and replies', exact: true }).click();
      await post.waitFor({ state: 'detached' });
    } finally {
      await context.close();
    }
  });
}

test('read-only demo needs no account and links search results to photos', async () => {
  const port = await reservePort();
  const sample = 'http://127.0.0.1:' + port;
  const sampleServer = await spawnServer(process.env.FOLKWEAVE_BINARY || root + 'dist/folkweave',
    ['demo', '--read-only', '--listen', '127.0.0.1:' + port], {
      env: { ...process.env, FOLKWEAVE_DATA_DIR: root + 'VERSION' },
      health: sample + '/healthz',
    });
  try {
    const context = await browser.newContext({ javaScriptEnabled: false });
    try {
      const page = await context.newPage();
      await page.goto(sample + '/');
      await page.getByText('Read-only demo with fictional posts and photos.').waitFor();
      assert.equal(await page.locator('form[method="post"]').count(), 0);
      await page.getByRole('link', { name: 'Search', exact: true }).click();
      await page.getByRole('searchbox').fill('woodland path');
      await page.getByRole('button', { name: 'Search', exact: true }).click();
      await page.getByRole('link', { name: 'Photo description by Ari', exact: true }).click();
      assert.match(await page.locator('figcaption').innerText(), /woodland path/);
      await page.waitForFunction(() => document.querySelector('.photo-viewer img').naturalWidth > 0);
      await page.getByRole('link', { name: 'Back to post' }).click();
      assert.equal(await page.locator('form[method="post"]').count(), 0);
      assert.equal((await context.request.get(sample + '/login')).status(), 404);
      assert.equal((await context.request.post(sample + '/posts')).status(), 404);
      assert.deepEqual(await context.cookies(), []);
    } finally {
      await context.close();
    }
  } finally {
    await stopProcess(sampleServer);
  }
});

test('theme picker applies before paint, persists, and survives blocked storage', async () => {
  const context = await browser.newContext({ colorScheme: 'light' });
  const page = await context.newPage(); await signIn(page);
  const background = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor);
  const light = await background();
  await act(page.getByLabel('Color theme', { exact: true }), 'selectOption', 'dark');
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), 'dark');
  const dark = await background();
  assert.notEqual(dark, light);
  const painted = [];
  await page.exposeFunction('reportTheme', value => painted.push(value));
  await page.addInitScript(() => new MutationObserver((_, observer) => { if (document.body) { window.reportTheme(document.documentElement.dataset.theme || 'system'); observer.disconnect(); } }).observe(document, { childList: true, subtree: true }));
  await page.goto(origin + '/people');
  assert.equal(painted[0], 'dark', 'saved theme applied before the body rendered');
  assert.equal(await background(), dark);
  await page.goto(origin + '/admin/metrics');
  assert.equal(await page.locator('.comfy-admin-section').first().evaluate(element => getComputedStyle(element).backgroundColor), await page.locator('main').evaluate(() => getComputedStyle(document.querySelector('.site-header')).backgroundColor), 'metrics panels use the Folkweave paper color');
  await context.close();
  const blocked = await browser.newContext({ colorScheme: 'dark' });
  await blocked.addInitScript(() => { Object.defineProperty(window, 'localStorage', { get() { throw new DOMException('blocked', 'SecurityError'); } }); });
  const second = await blocked.newPage(); const errors = []; second.on('pageerror', error => errors.push(error.message));
  await signIn(second);
  assert.equal(await second.evaluate(() => document.documentElement.hasAttribute('data-theme')), false);
  await act(second.getByLabel('Color theme', { exact: true }), 'selectOption', 'light');
  assert.equal(await second.evaluate(() => document.documentElement.dataset.theme), 'light');
  assert.deepEqual(errors, []);
  await blocked.close();
  const noscript = await browser.newContext({ javaScriptEnabled: false });
  const third = await noscript.newPage(); await third.goto(origin + '/login');
  assert.equal(await third.getByLabel('Color theme', { exact: true }).isVisible(), false, 'picker hidden without JavaScript');
  await noscript.close();
});

test('Alpine ordering survives a timeline update without losing the draft', async () => {
  const context = await browser.newContext({ viewport: { width: 1280, height: 1000 } });
  const page = await context.newPage(); await signIn(page);
  const src = await page.locator('#feed .photos img').first().getAttribute('src');
  const image = await (await context.request.get(origin + src)).body();
  await act(page.locator('#post-body'), 'fill', 'Do not lose this draft.');
  await act(page.locator('#photos'), 'setInputFiles', [{ name: 'first.jpg', mimeType: 'image/jpeg', buffer: image }, { name: 'second.jpg', mimeType: 'image/jpeg', buffer: image }]);
  await act(page.locator('.photo-draft input').nth(0), 'fill', 'First description');
  await act(page.locator('.photo-draft input').nth(1), 'fill', 'Second description');
  await act(page.locator('.photo-draft').nth(1).getByRole('button', { name: 'Earlier', exact: true }), 'click');
  assert.equal(await page.locator('.photo-draft input').nth(0).inputValue(), 'Second description');
  await page.evaluate(() => window.htmx.ajax('GET', '/', { target: '#feed', swap: 'outerHTML' }));
  assert.equal(await page.locator('#post-body').inputValue(), 'Do not lose this draft.');
  assert.equal(await page.locator('#photos').evaluate(input => input.files[0].name), 'second.jpg');
  assert.equal(await page.locator('.photo-draft input').nth(0).inputValue(), 'Second description');
  await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
  const post = page.locator('#feed .post').filter({ hasText: 'Do not lose this draft.' }); await post.waitFor();
  assert.equal(await post.locator('img').first().getAttribute('alt'), 'Second description');
  await page.screenshot({ path: root + 'dist/screenshots/timeline-desktop.png', fullPage: true });
  await context.close();
});

test('invitation joins the private group without exposing owner controls', async () => {
  const owner = await browser.newContext(); const page = await owner.newPage(); await signIn(page);
  await page.goto(origin + '/invitations'); await act(page.getByRole('button', { name: 'Create invitation', exact: true }), 'click');
  const invitation = await page.getByLabel('Invitation link', { exact: true }).inputValue();
  const guest = await browser.newContext(); const join = await guest.newPage(); await join.goto(invitation);
  await act(join.getByLabel('Your name', { exact: true }), 'fill', 'Avery');
  await act(join.getByLabel('Username', { exact: true }), 'fill', 'avery');
  await act(join.getByLabel('Choose a password', { exact: true }), 'fill', 'a-private-long-password');
  await act(join.getByRole('button', { name: 'Create account', exact: true }), 'click');
  await join.waitForURL(origin + '/'); assert.equal(await join.getByRole('link', { name: 'Invite someone', exact: true }).count(), 0);
  assert.equal((await join.goto(origin + '/invitations')).status(), 403);
  await owner.close(); await guest.close();
});

test('rapid reply submits issue one request and display one saved reply', async () => {
  const context = await browser.newContext({ storageState: signedInState }); const page = await context.newPage();
  await page.goto(origin + '/');
  await act(page.locator('#feed .post').first().locator('.post-footer > a'), 'click');
  await act(page.locator('#reply-body'), 'fill', 'Only once, even when the connection is slow.');
  let requests = 0;
  await page.route(url => /^\/posts\/\d+\/replies$/.test(url.pathname), async route => { requests++; const response = await route.fetch(); await new Promise(resolve => setTimeout(resolve, 200)); await route.fulfill({ response }); });
  await page.locator('.reply-form').evaluate(form => { form.requestSubmit(); form.requestSubmit(); });
  await page.locator('.reply .body-text').filter({ hasText: 'Only once, even when the connection is slow.' }).waitFor();
  assert.equal(requests, 1); assert.equal(await page.locator('.reply .body-text').filter({ hasText: 'Only once, even when the connection is slow.' }).count(), 1);
  await context.close();
});

for (const javascript of [true, false]) {
  test(`catch up and follow replies with JavaScript ${javascript ? 'on' : 'off'}`, async () => {
    const ownerContext = await browser.newContext({ storageState: signedInState });
    const memberContext = await browser.newContext({ javaScriptEnabled: javascript, viewport: { width: 320, height: 960 } });
    try {
      const owner = await ownerContext.newPage();
      const member = await memberContext.newPage();
      const identifier = javascript ? 'cirrus' : 'cumulus';
      await owner.goto(origin + '/invitations');
      await act(owner.getByRole('button', { name: 'Create invitation', exact: true }), 'click');
      await member.goto(await owner.getByLabel('Invitation link', { exact: true }).inputValue());
      await act(member.getByLabel('Your name', { exact: true }), 'fill', identifier);
      await act(member.getByLabel('Username', { exact: true }), 'fill', identifier);
      await act(member.getByLabel('Choose a password', { exact: true }), 'fill', 'a-private-long-password');
      const joining = member.waitForResponse(response => response.request().method() === 'POST' && response.url() === origin + '/join');
      await act(member.getByRole('button', { name: 'Create account', exact: true }), 'click');
      assert.equal((await joining).status(), 303);
      await member.waitForURL(origin + '/');

      await owner.goto(origin + '/');
      const body = 'A post to catch up on ' + identifier;
      await act(owner.locator('#post-body'), 'fill', body);
      await act(owner.getByRole('button', { name: 'Share', exact: true }), 'click');
      const card = owner.locator('#feed .post').filter({ hasText: body });
      await card.waitFor();
      const discussion = new URL(await card.locator('.post-date').getAttribute('href'), origin).href;
      const nav = member.getByRole('navigation', { name: 'Main', exact: true });
      await act(nav.getByRole('link', { name: 'Catch up', exact: true }), 'click');
      const markPage = member.getByRole('button', { name: 'Mark caught up through this page', exact: true });
      for (let n = 0; await markPage.count(); n++) {
        assert.ok(n < 10, 'catch-up batch did not finish');
        await act(markPage, 'click');
      }
      await member.getByText(body, { exact: true }).waitFor();
      assert.equal(await member.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await act(member.getByRole('button', { name: 'Mark caught up', exact: true }), 'click');
      await member.getByRole('heading', { name: 'You’re caught up.', exact: true }).waitFor();

      await member.goto(discussion);
      await act(member.getByRole('button', { name: 'Follow conversation', exact: true }), 'click');
      await member.getByRole('button', { name: 'Unfollow conversation', exact: true }).waitFor();
      await owner.goto(discussion);
      const reply = 'A fresh reply for ' + identifier;
      await act(owner.locator('#reply-body'), 'fill', reply);
      await act(owner.getByRole('button', { name: 'Post reply', exact: true }), 'click');
      await owner.getByText(reply, { exact: true }).waitFor();

      await act(nav.getByRole('link', { name: 'Replies', exact: true }), 'click');
      await member.getByText(reply, { exact: true }).waitFor();
      assert.equal(await member.locator('.inbox-new').count(), 1);
      assert.equal(await member.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
      await act(member.getByRole('link', { name: 'New replies', exact: true }), 'click');
      await member.waitForURL('**/replies?new=1');
      await member.getByText(reply, { exact: true }).waitFor();
      await act(member.getByRole('button', { name: 'Mark replies seen', exact: true }), 'click');
      await member.getByRole('heading', { name: 'No new replies.', exact: true }).waitFor();
      assert.equal(new URL(member.url()).searchParams.get('new'), '1');
      await act(member.getByRole('link', { name: 'All replies', exact: true }), 'click');
      assert.equal(await member.locator('.inbox-new').count(), 0);
      await act(member.getByRole('link', { name: 'Read reply', exact: true }), 'click');
      assert.match(member.url(), /#reply-\d+$/);
      await member.getByText(reply, { exact: true }).waitFor();
      await act(member.getByRole('button', { name: 'Unfollow conversation', exact: true }), 'click');
      await act(nav.getByRole('link', { name: 'Replies', exact: true }), 'click');
      await member.getByRole('heading', { name: 'No replies here yet.', exact: true }).waitFor();
    } finally {
      await ownerContext.close();
      await memberContext.close();
    }
  });
}

test('members can post an event and RSVP without JavaScript', async () => {
  const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: false });
  try {
    const page = await context.newPage();
    await page.goto(origin);
    await page.locator('.composer-box > summary').click();
    await page.getByText('Add an event', {exact:true}).click();
    await page.getByLabel('Event name', {exact:true}).fill('Radio club picnic');
    await page.getByLabel('Place', {exact:true}).fill('City park');
    await page.getByLabel('Starts', {exact:true}).fill('2028-10-18T14:30');
    await page.getByRole('button', {name:'Share',exact:true}).click();
    const event = page.locator('.post-event').filter({has: page.getByRole('heading', {name:'Radio club picnic',exact:true})});
    await event.getByRole('button', {name:'Going',exact:true}).click();
    await event.getByText('1 going · 0 maybe', {exact:true}).waitFor();
    const ics = await context.request.get(new URL(await event.getByRole('link', {name:'Add to calendar'}).getAttribute('href'), origin).href);
    assert.match(await ics.text(), /SUMMARY:Radio club picnic/);
  } finally {
    await context.close();
  }
});

for (const javascript of [true, false]) {
  test(`share a poll, vote, and change the vote with JavaScript ${javascript ? 'on' : 'off'}`, async () => {
    for (const [width, colorScheme] of [[320, 'light'], [1280, 'dark']]) {
      const context = await browser.newContext({ storageState: signedInState, javaScriptEnabled: javascript, viewport: { width, height: 1000 }, colorScheme });
      try {
        const page = await context.newPage();
        const errors = []; page.on('pageerror', error => errors.push(error.message));
        if (javascript) await page.addInitScript(() => { window.cspViolations = []; document.addEventListener('securitypolicyviolation', event => window.cspViolations.push(event.violatedDirective)); });
        await page.goto(origin + '/');
        const question = `Where shall we walk on Sunday? ${javascript}-${width}`;
        await act(page.getByText('Add a poll', { exact: true }), 'click');
        await act(page.getByLabel('Poll question', { exact: true }), 'fill', question);
        await act(page.getByLabel('Choices', { exact: true }), 'fill', 'Along the river\nUp to the beacon\nRound the reservoir');
        await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
        const poll = page.locator('.post-poll').filter({ hasText: question });
        await poll.waitFor();
        await poll.getByText('Votes are not anonymous', { exact: false }).waitFor();
        await act(poll.getByLabel('Up to the beacon', { exact: true }), 'check');
        await act(poll.getByRole('button', { name: 'Vote', exact: true }), 'click');
        const fresh = page.locator('.post-poll').filter({ hasText: question });
        await fresh.getByText('1 vote, 100%', { exact: true }).waitFor();
        await fresh.getByText('Chosen by Ari', { exact: false }).waitFor();
        await act(fresh.getByLabel('Along the river', { exact: true }), 'check');
        await act(fresh.getByRole('button', { name: 'Change vote', exact: true }), 'click');
        const changed = page.locator('.post-poll').filter({ hasText: question });
        await changed.locator('li').filter({ hasText: 'Along the river' }).getByText('1 vote, 100%', { exact: true }).waitFor();
        assert.equal(await changed.locator('li').filter({ hasText: 'Up to the beacon' }).getByText('0 votes, 0%', { exact: true }).count(), 1);
        await changed.scrollIntoViewIfNeeded();
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'horizontal overflow');
        assert.deepEqual(errors, [], 'browser exceptions');
        if (javascript) assert.deepEqual(await page.evaluate(() => window.cspViolations), [], 'CSP violations');
        await changed.screenshot({ path: root + `dist/screenshots/poll-${javascript}-${width}-${colorScheme}.png` });
      } finally {
        await context.close();
      }
    }
  });
}

// Whether the server under test can make clip posters; it looks ffmpeg up on the same PATH.
const hasFfmpeg = spawnSync('ffmpeg', ['-version'], { stdio: 'ignore' }).status === 0;

test('share a video clip that plays only when asked', async () => {
  const clip = await readFile(root + 'internal/folkweave/testdata/clip.webm');
  for (const [width, colorScheme] of [[320, 'light'], [1280, 'dark']]) {
    const context = await browser.newContext({ storageState: signedInState, viewport: { width, height: 1000 }, colorScheme });
    try {
      const page = await context.newPage();
      const errors = []; page.on('pageerror', error => errors.push(error.message));
      await page.addInitScript(() => { window.cspViolations = []; document.addEventListener('securitypolicyviolation', event => window.cspViolations.push(event.violatedDirective)); });
      const requests = []; page.on('request', request => { if (new URL(request.url()).pathname.match(/^\/clips\/[0-9a-f]{32}$/)) requests.push(request.url()); });
      await page.goto(origin + '/');
      await act(page.getByText('Add video clips', { exact: true }), 'click');
      await act(page.locator('#clips'), 'setInputFiles', { name: 'pattern.png.webm', mimeType: 'video/webm', buffer: Buffer.from('not a clip') });
      await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
      await page.locator('#composer-error').getByText('Choose WebM or MP4 video clips.', { exact: false }).waitFor();
      const body = `A short test pattern ${width}`;
      await act(page.locator('#post-body'), 'fill', body);
      await act(page.getByText('Add video clips', { exact: true }), 'click');
      await act(page.locator('#clips'), 'setInputFiles', { name: 'pattern.webm', mimeType: 'video/webm', buffer: clip });
      await act(page.getByLabel('Clip 1 description', { exact: true }), 'fill', 'Color bars counting to one second');
      await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
      const post = page.locator('article').filter({ hasText: body });
      const video = post.locator('video');
      await video.waitFor();
      assert.equal(await video.getAttribute('preload'), 'none');
      assert.equal(await video.getAttribute('aria-label'), 'Color bars counting to one second');
      let reloaded;
      // Folkweave makes posters with ffmpeg when it is on the PATH. Without it
      // (the container images, the shared CI runner) clips simply have none.
      for (let attempt = 0; attempt < (hasFfmpeg ? 20 : 1); attempt++) {
        await page.reload();
        reloaded = page.locator('article').filter({ hasText: body }).locator('video');
        await reloaded.waitFor();
        if (await reloaded.getAttribute('poster')) break;
        await page.waitForTimeout(250);
      }
      if (hasFfmpeg) assert.match(await reloaded.getAttribute('poster') || '', /^\/clips\/[0-9a-f]{32}\/poster$/, 'the poster is made in the background');
      else assert.equal(await reloaded.getAttribute('poster'), null, 'a clip without ffmpeg has no poster');
      assert.deepEqual(requests, [], 'the clip loaded before anyone pressed play');
      const size = await reloaded.evaluate(element => new Promise((resolve, reject) => {
        element.addEventListener('loadedmetadata', () => resolve([element.videoWidth, element.videoHeight]), { once: true });
        element.addEventListener('error', () => reject(new Error('the clip did not load: ' + (element.error && element.error.code))), { once: true });
        element.load();
      }));
      assert.deepEqual(size, [64, 48]);
      await reloaded.scrollIntoViewIfNeeded();
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'horizontal overflow');
      assert.deepEqual(errors, [], 'browser exceptions');
      assert.deepEqual(await page.evaluate(() => window.cspViolations), [], 'CSP violations');
      await page.locator('article').filter({ hasText: body }).screenshot({ path: root + `dist/screenshots/clip-${width}-${colorScheme}.png` });
    } finally {
      await context.close();
    }
  }
});

test('a share link waits for sign-in, fills the composer, and posts only on Share', async () => {
  // Sign-in itself is covered elsewhere and is rate limited, so this test
  // adds the session cookie the way a finished sign-in does, then lands on
  // the timeline as every sign-in method does.
  const session = signedInState.cookies.filter(cookie => cookie.name.endsWith('session'));
  assert.equal(session.length, 1);
  for (const [width, colorScheme, javascript] of [[320, 'light', true], [1280, 'dark', false]]) {
    const context = await browser.newContext({ viewport: { width, height: 1000 }, colorScheme, javaScriptEnabled: javascript });
    try {
      const page = await context.newPage();
      const errors = []; page.on('pageerror', error => errors.push(error.message));
      const title = `Summer at the lake ${width}`;
      const link = 'https://photos.example.org/s/shr_browser' + width;
      await page.goto(origin + '/share?' + new URLSearchParams({ url: link, text: title }));
      await page.waitForURL(origin + '/login');
      await context.addCookies(session);
      await page.goto(origin + '/');
      await page.waitForURL(url => url.pathname === '/share');
      await page.getByText('Nothing is posted until you do.', { exact: false }).waitFor();
      assert.equal(await page.locator('#post-body').inputValue(), `${title}\n\n${link}`);
      assert.equal(await page.locator('article').filter({ hasText: title }).count(), 0, 'posted before Share');
      await page.locator('#composer').screenshot({ path: root + `dist/screenshots/share-${width}-${colorScheme}.png` });
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'horizontal overflow');
      await act(page.getByRole('button', { name: 'Share', exact: true }), 'click');
      await page.locator('article').filter({ hasText: title }).waitFor();
      await page.goto(origin + '/');
      assert.equal(new URL(page.url()).pathname, '/', 'the share opened twice');
      assert.deepEqual(errors, [], 'browser exceptions');
    } finally {
      await context.close();
    }
  }
});

test('create, use and revoke a read-only API key', async () => {
  for (const [width, colorScheme] of [[320, 'light'], [1280, 'dark']]) {
    const context = await browser.newContext({ storageState: signedInState, viewport: { width, height: 1000 }, colorScheme });
    try {
      const page = await context.newPage();
      const errors = []; page.on('pageerror', error => errors.push(error.message));
      await page.goto(origin + '/account');
      await act(page.getByRole('link', { name: 'Manage API keys', exact: true }), 'click');
      await act(page.getByLabel('Name', { exact: true }), 'fill', `Kitchen dashboard ${width}`);
      assert.equal(await page.getByRole('checkbox').isChecked(), true);
      await act(page.getByLabel('Current password', { exact: true }), 'fill', 'not-the-demo-password');
      await act(page.getByRole('button', { name: 'Create key', exact: true }), 'click');
      await page.getByText('Enter your current password to create a key.', { exact: true }).waitFor();
      assert.equal(await page.getByLabel('Name', { exact: true }).inputValue(), `Kitchen dashboard ${width}`);
      await act(page.getByLabel('Current password', { exact: true }), 'fill', 'folkweave-demo-only');
      await act(page.getByRole('button', { name: 'Create key', exact: true }), 'click');
      const key = await page.getByLabel('New API key', { exact: true }).inputValue();
      assert.match(key, /^fwk_[0-9a-z]{12}_[0-9a-z]{32}$/);
      const me = await context.request.get(origin + '/api/v1/me', { headers: { Authorization: 'Bearer ' + key }, storageState: { cookies: [], origins: [] } });
      assert.equal(me.status(), 200);
      assert.deepEqual((await me.json()).scopes, ['read']);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'horizontal overflow');
      await page.screenshot({ path: root + `dist/screenshots/api-keys-${width}-${colorScheme}.png`, fullPage: true });
      const row = page.locator('.api-key-row').filter({ hasText: `Kitchen dashboard ${width}` });
      await act(row.getByRole('button', { name: 'Revoke', exact: true }), 'click');
      await page.waitForURL(origin + '/account/api-keys');
      assert.equal(await page.locator('.api-key-row').filter({ hasText: `Kitchen dashboard ${width}` }).count(), 0);
      assert.equal(await page.getByText(key, { exact: false }).count(), 0, 'the key was shown again');
      assert.deepEqual(errors, [], 'browser exceptions');
    } finally {
      await context.close();
    }
  }
});

// Requests to join run on their own server so their sign-ins and requests
// don't spend the shared server's rate limits.
test('people ask to join, wait, and owners approve, decline and set limits', async () => {
  const port = await reservePort(); const site = 'http://127.0.0.1:' + port;
  const own = await spawnServer(process.env.FOLKWEAVE_BINARY || root + 'dist/folkweave', ['demo', '--listen', '127.0.0.1:' + port], { env: { ...process.env, FOLKWEAVE_BACKUP_INTERVAL: '0' }, health: site + '/healthz' });
  const contexts = [];
  const open = async (options = {}) => { const context = await browser.newContext(options); contexts.push(context); return context.newPage(); };
  const signInAt = async (page, username, password) => {
    await page.goto(site + '/login');
    await act(page.getByLabel('Username', { exact: true }), 'fill', username);
    await act(page.getByLabel('Password', { exact: true }), 'fill', password);
    await act(page.getByRole('button', { name: 'Sign in', exact: true }), 'click');
  };
  const ask = async (page, username, message) => {
    await page.goto(site + '/login');
    await act(page.getByRole('link', { name: 'ask to join', exact: true }), 'click');
    await page.getByRole('heading', { name: 'Ask to join', exact: true }).waitFor();
    await act(page.getByLabel('Username', { exact: true }), 'fill', username);
    await act(page.getByLabel('Password', { exact: true }), 'fill', 'a-requester-password');
    await act(page.getByLabel('Password again', { exact: true }), 'fill', 'a-requester-password');
    await act(page.getByLabel(/Message to the owners/), 'fill', message);
    await act(page.getByRole('button', { name: 'Send request', exact: true }), 'click');
    await page.getByRole('heading', { name: 'Your request is waiting for an owner to approve it', exact: true }).waitFor();
  };
  try {
    const owner = await open({ viewport: { width: 1280, height: 1000 } });
    await signInAt(owner, 'demo', 'folkweave-demo-only'); await owner.waitForURL(site + '/');
    // Off by default: the sign-in page has no link and /ask is closed.
    const visitor = await open({ viewport: { width: 320, height: 900 } });
    assert.equal((await visitor.goto(site + '/ask')).status(), 404);
    await visitor.goto(site + '/login');
    assert.equal(await visitor.getByRole('link', { name: 'ask to join', exact: true }).count(), 0);

    // The owner turns requests on and sets the limits.
    await owner.goto(site + '/settings');
    await owner.getByRole('heading', { name: 'Requests to join', exact: true }).waitFor();
    await act(owner.getByLabel('Let people ask to join', { exact: true }), 'check');
    await act(owner.locator('#requests-to-join form').first().getByRole('button', { name: 'Save', exact: true }), 'click');
    await owner.waitForURL(site + '/settings');
    assert.equal(await owner.getByLabel('Let people ask to join', { exact: true }).isChecked(), true);
    // The browser refuses 1001 itself; skip that to see the server refuse it too.
    await owner.locator('.comfy-join-limits').evaluate(form => { form.noValidate = true; });
    await act(owner.getByLabel('Requests that may wait at once', { exact: true }), 'fill', '1001');
    await act(owner.locator('.comfy-join-limits').getByRole('button', { name: 'Save', exact: true }), 'click');
    await owner.getByText('Choose 1 to 1000 waiting requests', { exact: false }).waitFor();
    await act(owner.getByLabel('Requests that may wait at once', { exact: true }), 'fill', '20');
    await act(owner.getByLabel('Requests one visitor may send an hour', { exact: true }), 'fill', '10');
    await act(owner.locator('.comfy-join-limits').getByRole('button', { name: 'Save', exact: true }), 'click');
    await owner.waitForURL(site + '/settings');
    assert.equal(await owner.getByLabel('Requests that may wait at once', { exact: true }).inputValue(), '20');
    assert.equal(await owner.getByLabel('Requests one visitor may send an hour', { exact: true }).inputValue(), '10');
    assert.equal(await owner.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    await owner.screenshot({ path: root + 'dist/screenshots/join-settings.png', fullPage: true });

    // A visitor asks; the request form and the waiting page work on a phone.
    await ask(visitor, 'wren', 'Hi, I am Ana’s cousin.');
    assert.equal(await visitor.evaluate(() => document.documentElement.scrollWidth > innerWidth), false);
    await visitor.screenshot({ path: root + 'dist/screenshots/join-waiting-320.png', fullPage: true });
    await visitor.goto(site + '/');
    await visitor.waitForURL(site + '/ask/waiting');
    await act(visitor.getByRole('button', { name: 'Sign out', exact: true }), 'click');
    // Signing in again shows only the waiting page.
    await signInAt(visitor, 'wren', 'a-requester-password');
    await visitor.waitForURL(site + '/ask/waiting');
    await visitor.getByText('Hi, I am Ana’s cousin.', { exact: true }).waitFor();
    assert.equal((await visitor.goto(site + '/people')).url(), site + '/ask/waiting');

    // The owner sees the badge and approves.
    await owner.goto(site + '/');
    const badge = owner.getByRole('link', { name: '1 request to join', exact: true });
    await act(badge, 'click');
    const queue = owner.getByRole('region', { name: 'Requests to join', exact: true });
    await queue.getByText('Hi, I am Ana’s cousin.', { exact: true }).waitFor();
    await owner.screenshot({ path: root + 'dist/screenshots/join-queue.png', fullPage: true });
    await act(queue.getByRole('button', { name: 'Approve wren', exact: true }), 'click');
    await owner.getByText('Approved. They can sign in now.', { exact: true }).waitFor();
    await owner.getByText(/Joined by request on/).waitFor();
    assert.equal(await owner.getByRole('link', { name: /request to join/ }).count(), 0);

    // The new member signs in and uses the app.
    const member = await open();
    await signInAt(member, 'wren', 'a-requester-password'); await member.waitForURL(site + '/');
    await act(member.getByLabel('Something to share?', { exact: true }), 'fill', 'Thanks for letting me in.');
    await act(member.getByRole('button', { name: 'Share', exact: true }), 'click');
    await member.locator('#feed .post').filter({ hasText: 'Thanks for letting me in.' }).waitFor();
    assert.equal(await member.getByRole('link', { name: 'Admin', exact: true }).count(), 0);

    // Another visitor asks without JavaScript, and the owner declines.
    const second = await open({ javaScriptEnabled: false });
    await ask(second, 'sorrel', 'Let me in');
    await owner.goto(site + '/people');
    await act(owner.getByRole('button', { name: 'Decline and delete sorrel', exact: true }), 'click');
    await owner.getByText('Declined. The request was deleted.', { exact: true }).waitFor();
    await second.goto(site + '/');
    await second.waitForURL(site + '/login');
    await signInAt(second, 'sorrel', 'a-requester-password');
    await second.getByText('That username and password did not match.', { exact: true }).waitFor();
  } finally {
    for (const context of contexts) await context.close();
    await stopProcess(own);
  }
});

test('Jump to uses current destinations and keeps searches local until Enter', async () => {
  for (const width of [320, 1280]) {
    const context = await browser.newContext({ storageState: signedInState, viewport: { width, height: 720 } });
    try {
      const page = await context.newPage();
      await page.goto(origin + '/people', { waitUntil: 'networkidle' });
      const trigger = page.getByRole('button', { name: 'Jump to', exact: true });
      const dialog = page.getByRole('dialog', { name: 'Jump to' });
      const input = dialog.getByRole('combobox');
      const options = dialog.getByRole('option');
      await page.locator('header nav').evaluate(nav => {
        for (const href of ['https://outside.example/', 'data:text/plain,unsafe', '/hidden']) {
          const link = document.createElement('a');
          link.textContent = 'Unlisted';
          link.href = href;
          link.hidden = href === '/hidden';
          nav.append(link);
        }
      });
      const requests = [];
      page.on('request', request => requests.push(request.url()));
      await trigger.focus();
      await page.keyboard.press('Control+k');
      await input.waitFor();
      assert(await input.evaluate(node => document.activeElement === node));
      assert(await dialog.evaluate(node => node.scrollWidth <= node.clientWidth && node.getBoundingClientRect().right <= innerWidth));
      assert.equal(await dialog.getByText('Sign out').count(), 0);
      assert.equal(await dialog.getByText('Unlisted').count(), 0);
      await page.locator('header nav a').filter({ hasText: 'Unlisted' }).evaluateAll(links => links.forEach(link => link.remove()));
      await page.screenshot({ path: root + 'dist/screenshots/jump-' + width + '.png' });
      await page.keyboard.press('ArrowUp');
      assert.equal(await options.last().getAttribute('aria-selected'), 'true');
      await page.keyboard.press('ArrowDown');
      assert.equal(await options.first().getAttribute('aria-selected'), 'true');
      await input.fill('wit');
      await page.screenshot({ path: root + 'dist/screenshots/jump-search-' + width + '.png' });
      await input.fill('wit app');
      assert.equal(await options.first().getAttribute('href'), 'https://suite.example.org/');
      assert.equal(await options.first().getAttribute('rel'), 'noreferrer');
      await page.keyboard.press('Escape');
      await dialog.waitFor({ state: 'detached' });
      assert(await trigger.evaluate(node => document.activeElement === node));
      await trigger.click();
      const query = 'Café & tea? #1 <b>friends</b>';
      await input.fill(query);
      assert.equal(await options.count(), 1);
      assert.equal(await options.locator('b').count(), 0);
      assert.equal(new URL(await options.first().getAttribute('href')).searchParams.get('q'), query);
      assert.deepEqual(requests, []);
      await input.press('Enter');
      await page.waitForURL(url => url.pathname === '/search' && url.searchParams.get('q') === query);
      const search = page.locator('#search-query');
      await search.focus();
      await page.keyboard.press('Control+k');
      assert.equal(await dialog.count(), 0);
      await trigger.click();
      await input.fill('your acc');
      await input.press('Enter');
      await page.waitForURL(origin + '/account');
    } finally {
      await context.close();
    }
  }
});
