import assert from 'node:assert/strict';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const [checkout, origin] = process.argv.slice(2);
const url = new URL(origin);
assert.equal(url.origin, origin);
assert.equal(url.protocol, 'https:');
assert.equal(url.hostname, '127.0.0.1');
assert.ok(url.port);
let input = '';
for await (const chunk of process.stdin) input += chunk;
const fixture = JSON.parse(input);
const { createMomoAccount, createMomoAccountClient } = await import(pathToFileURL(join(checkout, 'electron/momo-account.mjs')));
const client = createMomoAccountClient({ origin });
function memoryStore() {
  let record = null;
  return {
    read: async () => structuredClone(record),
    write: async (value) => { record = structuredClone(value); },
  };
}
const store = memoryStore();
let now = Date.now();
const account = createMomoAccount({ client, store, now: () => now });
const states = [];
const observe = (state) => {
  states.push(structuredClone(state));
  assert.equal('accessToken' in state, false);
  assert.equal('refreshToken' in state, false);
  assert.equal('tempToken' in state, false);
  return state;
};
const signedIn = (state, email, id) => {
  observe(state);
  assert.equal(state.status, 'signed-in');
  assert.deepEqual(Object.keys(state.user).sort(), ['email', 'id', 'username']);
  assert.equal(state.user.email, email);
  assert.equal(state.user.id, id);
};
const raw = async (path, body, accessToken) => {
  const response = await fetch(`${origin}/api/v1/auth/${path}`, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { ...(body === undefined ? {} : { 'content-type': 'application/json' }), ...(accessToken ? { authorization: `Bearer ${accessToken}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body),
    redirect: 'error',
    signal: AbortSignal.timeout(5000),
  });
  return { status: response.status, body: await response.json() };
};
assert.equal(observe(await account.state()).status, 'signed-out');
assert.equal(observe(await account.signIn({ email: fixture.plain, password: 'wrong-password' })).status, 'signed-out');
assert.equal(await store.read(), null);
assert.notEqual(observe(await account.signIn({ email: fixture.disabled, password: fixture.password })).status, 'signed-in');
assert.equal(await store.read(), null);

const otherLogin = await raw('login', { email: fixture.plain, password: fixture.password });
assert.equal(otherLogin.status, 200);
let otherTokens = otherLogin.body.data;
signedIn(await account.signIn({ email: fixture.plain, password: fixture.password }), fixture.plain, fixture.plainID);
const first = await store.read();
assert.ok(first.accessToken && first.refreshToken);
assert.ok(first.refreshToken !== otherTokens.refresh_token, 'independent logins need distinct refresh tokens');
assert.equal(JSON.stringify(first).includes(fixture.password), false);
now = first.expiresAt - 4000;
signedIn(await account.refresh(), fixture.plain, fixture.plainID);
const rotated = await store.read();
assert.ok(rotated.refreshToken !== first.refreshToken, 'near-expiry refresh must rotate the token');
assert.notEqual((await raw('refresh', { refresh_token: first.refreshToken })).status, 200);

const restored = createMomoAccount({ client, store });
signedIn(await restored.state(), fixture.plain, fixture.plainID);
const beforeLogout = await store.read();
assert.equal(observe(await restored.signOut()).status, 'signed-out');
assert.equal(await store.read(), null);
assert.equal(observe(await createMomoAccount({ client, store }).state()).status, 'signed-out');
assert.notEqual((await raw('refresh', { refresh_token: beforeLogout.refreshToken })).status, 200);
assert.equal((await raw('me', undefined, otherTokens.access_token)).status, 200);
const otherRefresh = await raw('refresh', { refresh_token: otherTokens.refresh_token });
assert.equal(otherRefresh.status, 200);
otherTokens = otherRefresh.body.data;
assert.equal((await raw('me', undefined, otherTokens.access_token)).status, 200);

const twoFactorStore = memoryStore();
const twoFactorAccount = createMomoAccount({ client, store: twoFactorStore });
const challenge = observe(await twoFactorAccount.signIn({ email: fixture.twoFactor, password: fixture.password }));
assert.equal(challenge.status, 'two-factor');
assert.ok(challenge.maskedEmail);
assert.equal(await twoFactorStore.read(), null);
assert.equal(observe(await twoFactorAccount.verifyCode(fixture.wrongCode)).status, 'two-factor');
assert.equal(await twoFactorStore.read(), null);
signedIn(await twoFactorAccount.verifyCode(fixture.code), fixture.twoFactor, fixture.twoFactorID);
assert.equal(observe(await twoFactorAccount.signOut()).status, 'signed-out');
assert.equal((await raw('logout', { refresh_token: otherTokens.refresh_token })).status, 200);

const rendered = JSON.stringify(states);
for (const secret of [fixture.password, first.accessToken, first.refreshToken, rotated.refreshToken, otherTokens.refresh_token]) {
  assert.equal(rendered.includes(secret), false, 'renderer state must not contain a credential');
}
console.log(JSON.stringify({ password: 'passed', disabledAccount: 'rejected', twoFactor: 'passed', refreshRotation: 'passed', serviceRecreation: 'restored', otherSessionAfterLogout: 'active', credentialExposure: 'none' }));
