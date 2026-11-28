import http from 'node:http';
import { readFileSync } from 'node:fs';
import { posix } from 'node:path';
import { pathToFileURL } from 'node:url';

const publicRoutes = new Set([
  'GET /ncaptcha/v1/pow', 'POST /ncaptcha/v1/pow', 'POST /ncaptcha/v1/verify',
  'POST /ncaptcha/v1/challenge', 'POST /ncaptcha/v1/cancel', 'POST /ncaptcha/v1/compat',
  'GET /ncaptcha/assets/captcha.esm.js', 'GET /ncaptcha/assets/captcha.css',
  'GET /ncaptcha/assets/pow-worker.js',
]);
const protectedActions = new Map([
  ['/api/login', 'casdoor-login'],
  ['/api/signup', 'casdoor-signup'],
  ['/api/send-verification-code', 'casdoor-send-code'],
]);
const hopHeaders = ['connection', 'keep-alive', 'proxy-connection', 'proxy-authenticate',
  'proxy-authorization', 'te', 'trailer', 'transfer-encoding', 'upgrade'];

function proxyHeaders(headers) {
  const forwarded = { ...headers };
  const connectionHeaders = (headers.connection ?? '').toLowerCase().split(',');
  for (const name of [...hopHeaders, ...connectionHeaders]) delete forwarded[name.trim()];
  return forwarded;
}

function reply(response, status, msg) {
  response.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8', 'Cache-Control': 'no-store' });
  response.end(JSON.stringify({ status: 'error', msg }));
}

function proxy(request, response, upstream, ip) {
  const headers = proxyHeaders(request.headers);
  delete headers['x-ncaptcha-token'];
  delete headers.forwarded;
  delete headers['true-client-ip'];
  delete headers['cf-connecting-ip'];
  delete headers['cf-connecting-ipv6'];
  headers['x-real-ip'] = ip;
  headers['x-forwarded-for'] = ip;

  const upstreamRequest = http.request(upstream, { method: request.method, path: request.url, headers }, upstreamResponse => {
    response.writeHead(upstreamResponse.statusCode, proxyHeaders(upstreamResponse.headers));
    upstreamResponse.on('error', () => response.destroy());
    upstreamResponse.pipe(response);
  });
  upstreamRequest.setTimeout(120_000, () => upstreamRequest.destroy());
  upstreamRequest.on('error', () => {
    if (response.headersSent) response.destroy();
    else reply(response, 502, 'Casdoor is temporarily unavailable.');
  });
  response.on('close', () => {
    if (!response.writableFinished) upstreamRequest.destroy();
  });
  request.on('error', () => upstreamRequest.destroy());
  request.pipe(upstreamRequest);
}

export function createGateway({ upstream, origin, getClientIP = request => request.socket.remoteAddress, handleCaptcha, consumeToken }) {
  const script = readFileSync(new URL('./browser.mjs', import.meta.url));
  return http.createServer({ requestTimeout: 30_000, headersTimeout: 10_000 }, async (request, response) => {
    let path;
    let normalizedPath;
    try {
      if (!request.url.startsWith('/') || request.url.startsWith('//') || request.url.includes('#')) throw new Error();
      path = new URL(request.url, origin).pathname;
      normalizedPath = posix.normalize(decodeURIComponent(path).replaceAll('\\', '/')).replace(/\/$/, '').toLowerCase();
    } catch {
      reply(response, 400, 'Invalid request path.');
      return;
    }

    let ip;
    try {
      ip = getClientIP(request);
    } catch {
      reply(response, 400, 'Invalid visitor address.');
      return;
    }
    if (path === '/ncaptcha/browser.mjs' && ['GET', 'HEAD'].includes(request.method)) {
      response.writeHead(200, { 'Content-Type': 'text/javascript; charset=utf-8', 'Cache-Control': 'no-store', 'X-Content-Type-Options': 'nosniff' });
      response.end(request.method === 'HEAD' ? undefined : script);
      return;
    }
    if (normalizedPath === '/ncaptcha' || normalizedPath.startsWith('/ncaptcha/')) {
      const method = request.method === 'HEAD' ? 'GET' : request.method;
      if (!publicRoutes.has(`${method} ${path}`)) {
        reply(response, 404, 'Not found.');
        return;
      }
      // Pass the same IP to both the challenge handler and token consumption.
      await handleCaptcha({
        method: request.method,
        url: request.url,
        headers: request.headers,
        socket: { remoteAddress: ip },
        [Symbol.asyncIterator]: () => request[Symbol.asyncIterator](),
      }, response);
      return;
    }

    const action = request.method === 'POST' && protectedActions.get(normalizedPath);
    if (action) {
      const browserOrigin = request.headers.origin;
      if (browserOrigin && browserOrigin !== origin) {
        reply(response, 403, 'This origin is not allowed.');
        return;
      }
      const token = request.headers['x-ncaptcha-token'];
      try {
        if (typeof token !== 'string' || !/^[a-f0-9]{64}$/.test(token) || !await consumeToken({ token, ip, action })) {
          reply(response, 403, '安全验证无效，请重新验证。 / Complete the security check and try again.');
          return;
        }
      } catch {
        reply(response, 503, '安全验证暂时不可用。 / The security check is temporarily unavailable.');
        return;
      }
    }
    proxy(request, response, upstream, ip);
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { createCaptcha } = await import('./ncaptcha/src/index.js');
  const { createHttpHandler } = await import('./ncaptcha/src/http.js');
  const { cloudflareClientIp } = await import('./ncaptcha/src/ip.js');
  const origin = new URL(process.env.SSO_ORIGIN).origin;
  const publicHost = new URL(origin).host;
  const upstream = new URL(process.env.CASDOOR_UPSTREAM);
  const captcha = createCaptcha({ mode: 'strict' });
  const handleCaptcha = createHttpHandler(captcha, {
    basePath: '/ncaptcha/v1', assetPath: '/ncaptcha/assets', allowedOrigins: [origin],
  });
  const server = createGateway({
    upstream, origin,
    getClientIP: request => process.env.TRUST_CLOUDFLARE === 'true' && request.headers.host === publicHost
      ? cloudflareClientIp(request.headers['cf-connecting-ip'], request.headers['cf-connecting-ipv6'])
      : request.socket.remoteAddress,
    handleCaptcha, consumeToken: input => captcha.consumeToken(input),
  });
  server.listen(8000, '0.0.0.0');
  for (const signal of ['SIGINT', 'SIGTERM']) {
    process.once(signal, () => server.close(() => { void captcha.close(); }));
  }
}
