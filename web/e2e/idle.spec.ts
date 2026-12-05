// The idle sign-out, against the real program with its real limit: the
// program offers no way to start with a shorter one, so this spec signs in,
// then touches nothing and waits for the limit to pass (about 16 minutes).
// It proves that the open window alone, with its lists refreshing and its
// state being read, keeps nothing alive; that the page warns before the end;
// and that it then shows the sign-in screen with a plain sentence saying why.
// Run with `npm run e2e:idle`.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';

import { cspViolations, openBrowser, shot, startProgram, visible, type Guarded, type Program } from './harness.ts';

const ADMIN_PASSWORD = `idle-${Math.random().toString(36).slice(2)}-admin-password`;
let program: Program;
let g: Guarded;

before(async () => {
  program = await startProgram('idle');
  g = await openBrowser(program);
});

after(async () => {
  if (g) await g.close();
  if (program) await program.stop();
});

test('an unattended window signs itself out at the limit and says why', { timeout: 25 * 60_000 }, async () => {
  const page = g.page;
  await page.goto('/');
  await visible(page.getByTestId('setup'));
  const code = program.setupCode();
  assert.ok(code, 'the program printed a setup code');
  await page.getByTestId('setup-code').fill(code);
  await page.locator('#pw').fill(ADMIN_PASSWORD);
  await page.locator('#pw2').fill(ADMIN_PASSWORD);
  await page.locator('form button[type="submit"]').click();
  await visible(page.getByTestId('start'));
  // The Connections document open: its list refreshes by itself.
  await page.getByTestId('open-connections').click();
  await visible(page.getByTestId('connections'));
  const lastInput = Date.now();

  // From here on nothing is touched. The warning comes first…
  await visible(page.getByTestId('idle-warning'), 16 * 60_000);
  const warnedAt = Date.now();
  await shot(page, '60-idle-warning');
  // The live sentence stays still; the clock beside it is outside every live region.
  const live = page.getByTestId('idle-warning').locator('[role="status"]');
  const said = await live.textContent();
  const clock = await page.getByTestId('idle-left').textContent();
  assert.doesNotMatch(said ?? '', /\d/, 'the live sentence holds no clock');
  assert.equal(
    await page.getByTestId('idle-left').evaluate((el) => el.closest('[role="status"], [role="alert"], [aria-live]') === null),
    true,
    'the clock is in no live region',
  );
  await page.waitForTimeout(2_500);
  assert.equal(await live.textContent(), said, 'the live sentence did not change');
  assert.notEqual(await page.getByTestId('idle-left').textContent(), clock, 'the clock moved');
  // …then the sign-in screen with its reason.
  await visible(page.getByTestId('ended-idle'), 5 * 60_000);
  const endedAt = Date.now();
  await shot(page, '61-idle-signed-out');
  const text = (await page.getByTestId('ended-idle').textContent()) ?? '';
  assert.match(text, /not used for 15 minutes/);

  const idle = (endedAt - lastInput) / 60_000;
  assert.ok(idle >= 14.9 && idle < 16.5, `signed out after ${idle.toFixed(2)} minutes without input`);
  assert.ok(endedAt - warnedAt >= 60_000, 'the warning came at least a minute before the end');
  assert.deepEqual(g.presence, [], 'nothing reported presence without the person');
  // The page forgot its key with the sign-in.
  assert.equal(await page.evaluate(() => sessionStorage.getItem('cdm.key')), null);

  const csp = await cspViolations(page);
  assert.deepEqual([...g.problems, ...csp], []);
});
