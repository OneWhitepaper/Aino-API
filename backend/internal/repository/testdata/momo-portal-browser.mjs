import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';

export async function runMomoPortalBrowser({ browser, root, origin, publicHost, email }) {
  const session = `momo-${randomUUID().slice(0, 8)}`;
  const sockets = mkdtempSync('/tmp/momo-pw-'); // macOS Unix socket paths have a short byte limit.
  const config = join(root, 'chrome.json');
  writeFileSync(config, JSON.stringify({ browser: { browserName: 'chromium', launchOptions: {
    channel: 'chrome', headless: true, args: ['--no-proxy-server', `--host-resolver-rules=MAP ${publicHost}:443 127.0.0.1:${origin.port}, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1`],
  }, contextOptions: { ignoreHTTPSErrors: true, locale: 'en-US' } } }));
  const cli = async (...args) => {
    const clean = text => String(text).replace(/([?&](?:code|state|code_challenge)=)[\w-]+/g, '$1…').slice(-1600);
    try {
      const { stdout } = await promisify(execFile)(browser, [`--session=${session}`, ...args], { cwd: root, env: { ...process.env, PWTEST_SOCKETS_DIR: sockets }, timeout: 65_000, maxBuffer: 2e6 });
      if (/^### Error/m.test(stdout)) throw new Error(clean(stdout));
    } catch (error) {
      throw new Error(clean(error.stdout || error.stderr || error.message));
    }
  };
  const marker = `Browser invoice ${randomUUID()}`;
  try {
    await cli('open', `https://${publicHost}/`, `--config=${config}`);
    await cli('run-code', `async page => {
      await page.locator('#email').fill(${JSON.stringify(email)});
      await page.locator('#password').fill('existing-account-password');
      await page.locator('form button[type="submit"]').click();
      await page.locator('section[aria-labelledby="momo-sign-in-title"] button').click({ timeout: 16000 });
      const composer = page.locator('textarea:visible').first();
      await composer.fill(${JSON.stringify(marker)}, { timeout: 17000 });
      await composer.press('Enter');
      await page.getByText('fixture', { exact: true }).last().waitFor({ timeout: 17000 });
      await page.reload({ waitUntil: 'domcontentloaded' });
      await page.getByText(${JSON.stringify(marker)}, { exact: true }).waitFor({ timeout: 12000 });
      await page.getByText('fixture', { exact: true }).last().waitFor();
      if (new URL(page.url()).host !== ${JSON.stringify(publicHost)}) throw Error('Wrong workspace after reloading');
      await composer.fill('Can I send another message this month?');
      await composer.press('Enter');
      await page.getByText(/monthly model budget/i).filter({ visible: true }).first().waitFor({ timeout: 17000 });
    }`);
    console.log('Chrome completed OmniFlow password sign-in, confirmed workspace access, read back the paid chat after refresh and saw why the second message exceeded the budget.');
  } finally {
    await cli('close').catch(() => {});
    rmSync(sockets, { recursive: true, force: true });
  }
}
