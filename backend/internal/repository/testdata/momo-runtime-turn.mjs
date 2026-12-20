import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdirSync, writeFileSync } from 'node:fs';
import { request as httpRequest } from 'node:http';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';
import { runMomoPortalBrowser } from './momo-portal-browser.mjs';

const [checkout, portal] = process.argv.slice(2);
const origin = new URL(portal);
assert.equal(origin.origin, portal);
assert.equal(origin.protocol, 'https:');
assert.equal(origin.hostname, '127.0.0.1');
assert.ok(origin.port);

const { MOMO_WORKSPACE_SLUG: workspace, MOMO_PANEL_TOKEN: panelToken, HOME: data } = process.env;
assert.match(workspace, /^m-[0-9a-f]{24}$/);
const browser = process.env.MOMO_BROWSER_CLI;
assert.ok(panelToken || browser);
const load = (path) => import(pathToFileURL(join(checkout, path)));
const [{ verificationServerArgs, verificationServerEnvironment }, { freePortBlock }, { waitForExit }] = await Promise.all([
  load('scripts/control-omb.ts'),
  load('server/testing/ports.ts'),
  load('server/testing/cleanup.ts'),
]);
const port = await freePortBlock([0, 1]);
const local = `http://127.0.0.1:${port}`;
const publicHost = `${workspace}.fixture.test`;
const publicOrigin = `https://${publicHost}`;
const env = {
  ...verificationServerEnvironment({ OMB_DEV_TRUST_LOCAL_BROWSER: '0' }, data, port),
  OMB_PUBLIC_URL: publicOrigin,
  ...(browser ? { OMB_STATIC_DIR: join(checkout, 'dist') } : {}),
  OMB_DISABLE_MODEL_MANIFEST_FETCH: '1',
  OMB_DISABLE_MODEL_CATALOG_FETCH: '1',
  MOMO_PORTAL_ORIGIN: portal,
  MOMO_WORKSPACE_SLUG: workspace,
  MOMO_MODEL_ID: process.env.MOMO_MODEL_ID,
  MOMO_MODEL_NAME: process.env.MOMO_MODEL_NAME,
  MOMO_MODEL_KEY: process.env.MOMO_MODEL_KEY,
  NODE_EXTRA_CA_CERTS: process.env.NODE_EXTRA_CA_CERTS,
};
mkdirSync(join(data, 'tmp'));
writeFileSync(join(data, 'config.json'), JSON.stringify({ features: { smartSetupChoices: false } }), { mode: 0o600 });
const child = spawn(process.execPath, verificationServerArgs(env), { cwd: data, env, stdio: ['ignore', 'pipe', 'pipe'] });
let log = '';
const capture = (chunk) => { log = (log + chunk).slice(-6000); };
child.stdout.on('data', capture);
child.stderr.on('data', capture);
const abort = new AbortController();
child.once('error', (error) => abort.abort(error));
child.once('exit', (code, signal) => abort.abort(new Error(`MoMo server exited (${code ?? signal})`)));
const terminate = () => abort.abort(new Error('MoMo fixture interrupted'));
process.once('SIGTERM', terminate);

const requestSignal = () => AbortSignal.any([abort.signal, AbortSignal.timeout(5000)]);

function workspaceRequest(path, { cookie, body } = {}) {
  const headers = { host: publicHost, 'x-forwarded-proto': 'https', 'sec-fetch-site': 'same-origin' };
  if (cookie) headers.cookie = cookie;
  const payload = body === undefined ? undefined : JSON.stringify(body);
  const method = payload === undefined ? 'GET' : 'POST';
  if (payload !== undefined) Object.assign(headers, { origin: publicOrigin, 'content-type': 'application/json' });
  return new Promise((resolve, reject) => {
    const req = httpRequest(`${local}${path}`, { method, headers, signal: requestSignal() }, async (res) => {
      try {
        res.setEncoding('utf8');
        let text = '';
        for await (const chunk of res) text += chunk;
        resolve({ status: res.statusCode, headers: res.headers, text });
      } catch (error) { reject(error); }
    });
    req.on('error', reject).end(payload);
  });
}

function checkedJSON({ status, text }, expected) {
  assert.equal(status, expected, text);
  return JSON.parse(text);
}

async function until(message, read) {
  const deadline = Date.now() + 12_000;
  while (Date.now() < deadline) {
    abort.signal.throwIfAborted();
    const result = await read();
    if (result) return result;
    await delay(100, undefined, { signal: abort.signal });
  }
  throw new Error(message);
}

async function turn() {
  await until('MoMo server did not start', async () => {
    const health = await fetch(`${local}/api/health`, { signal: requestSignal() }).catch(() => null);
    return health?.ok && (await health.json()).pid === child.pid;
  });
  const anonymous = await workspaceRequest('/api/bots');
  assert.equal(anonymous.status, 401, anonymous.text);

  if (browser) {
    writeFileSync(process.env.MOMO_WORKSPACE_PORT_FILE, String(port), { mode: 0o600 });
    await runMomoPortalBrowser({ browser, root: data, origin, publicHost, email: process.env.MOMO_FIXTURE_EMAIL });
    return;
  }
  const start = await workspaceRequest('/api/auth/momo/start');
  assert.equal(start.status, 302, start.text);
  const authorize = new URL(start.headers.location);
  assert.equal(authorize.origin + authorize.pathname, `${portal}/momo/authorize`);
  assert.equal(authorize.searchParams.get('workspace'), workspace);
  const state = authorize.searchParams.get('state');
  const [stateCookie] = start.headers['set-cookie'] ?? [];
  assert.ok(stateCookie);
  const panel = await fetch(`${portal}/api/v1/momo/session/authorize`, {
    method: 'POST', redirect: 'manual', signal: requestSignal(),
    headers: { authorization: `Bearer ${panelToken}`, 'content-type': 'application/json' },
    body: JSON.stringify({ workspace, state, code_challenge: authorize.searchParams.get('code_challenge') }),
  });
  const grant = checkedJSON({ status: panel.status, text: await panel.text() }, 200);
  assert.equal(grant.code, 0);
  const callback = new URL(grant.data.callback);
  assert.equal(callback.origin + callback.pathname, `${publicOrigin}/api/auth/momo/callback`);
  assert.equal(callback.searchParams.get('state'), state);
  const signedIn = await workspaceRequest(callback.pathname + callback.search, { cookie: stateCookie.split(';')[0] });
  assert.equal(signedIn.status, 303, signedIn.text);
  const cookie = signedIn.headers['set-cookie']?.find((value) => !value.startsWith(`${stateCookie.split('=')[0]}=`));
  assert.match(cookie, /; HttpOnly/);
  assert.match(cookie, /; Secure/);
  const session = cookie.split(';')[0];

  const listing = checkedJSON(await workspaceRequest('/api/bots', { cookie: session }), 200);
  const bot = listing.bots[0];
  assert.ok(bot?.id && bot.threadId);
  const text = 'Say hello from the MoMo workspace.';
  const sent = await workspaceRequest(`/api/bots/${bot.id}/messages`, {
    cookie: session, body: { text, threadId: bot.threadId, sendId: randomUUID() },
  });
  assert.equal(sent.status, 202, sent.text);
  const transcript = await until('The workspace did not save the SSE reply', async () => {
    const { messages } = checkedJSON(await workspaceRequest(`/api/threads/${bot.threadId}/messages`, { cookie: session }), 200);
    return messages.some((message) => message.role === 'bot' && message.text === 'fixture') ? messages : null;
  });
  const messages = transcript
    .filter((message) => (message.role === 'user' && message.text === text) || (message.role === 'bot' && message.text === 'fixture'))
    .map(({ role, text }) => ({ role, text }));
  assert.deepEqual(messages, [{ role: 'user', text }, { role: 'bot', text: 'fixture' }]);
  console.log(JSON.stringify({ session: signedIn.status, send: sent.status, messages }));
}

try {
  await turn();
} catch (error) {
  if (log) console.error(log);
  throw error;
} finally {
  await waitForExit(child, { signal: 'SIGTERM' });
  process.removeListener('SIGTERM', terminate);
}
