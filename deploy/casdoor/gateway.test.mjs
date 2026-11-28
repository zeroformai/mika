import assert from 'node:assert/strict';
import { once } from 'node:events';
import http from 'node:http';
import { test } from 'node:test';
import { createGateway } from './gateway.mjs';

test('Casdoor auth routes require a one-time token for their own action', async t => {
  const upstream = http.createServer((request, response) => {
    assert.equal(request.headers['x-ncaptcha-token'], undefined);
    response.end(request.url);
  });
  upstream.listen(0, '127.0.0.1');
  t.after(() => upstream.close());
  await once(upstream, 'listening');

  const token = '1'.repeat(64);
  const origin = 'https://sso.example';
  let consumed = false;
  const gateway = createGateway({
    upstream: new URL(`http://127.0.0.1:${upstream.address().port}`),
    origin,
    handleCaptcha: async (request, response) => {
      assert.equal(request.socket.remoteAddress, '127.0.0.1');
      response.end('challenge');
    },
    consumeToken: async input => {
      assert.equal(input.ip, '127.0.0.1');
      if (consumed || input.action !== 'casdoor-login' || input.token !== token) return false;
      consumed = true;
      return true;
    },
  });
  gateway.listen(0, '127.0.0.1');
  t.after(() => gateway.close());
  await once(gateway, 'listening');

  const base = `http://127.0.0.1:${gateway.address().port}`;
  const post = (path, headers) => fetch(base + path, { method: 'POST', headers, body: '{}' });
  for (const path of ['/api/login', '/api/signup', '/api/send-verification-code', '/api/%6cogin/']) {
    assert.equal((await post(path)).status, 403, path);
  }
  const headers = { 'X-Ncaptcha-Token': token, Origin: origin };
  assert.equal((await post('/api/signup', headers)).status, 403);
  assert.equal((await post('/api/login', { ...headers, Origin: 'https://other.example' })).status, 403);
  const accepted = await post('/api/login?state=existing', headers);
  assert.equal(accepted.status, 200);
  assert.equal(await accepted.text(), '/api/login?state=existing');
  assert.equal((await post('/api/login', headers)).status, 403);
  assert.equal((await post('/api/login/oauth/access_token')).status, 200);
  assert.equal((await post('/ncaptcha/v1/siteverify')).status, 404);
  const challenge = await post('/ncaptcha/v1/pow', { 'X-Forwarded-For': '192.0.2.1' });
  assert.equal(await challenge.text(), 'challenge');
});
