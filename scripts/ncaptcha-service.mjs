// A private child service. Mika owns the secret and forwards only public routes.
// Keep stdin open: its EOF also stops this process if Mika exits unexpectedly.
import http from 'node:http';
import readline from 'node:readline';
import { createCaptcha } from '../third_party/ncaptcha/src/index.js';
import { createHttpHandler } from '../third_party/ncaptcha/src/http.js';

const input = readline.createInterface({ input: process.stdin });
const [major, minor] = process.versions.node.split('.').map(Number);
if (major < 22 || (major === 22 && minor < 5)) throw new Error('nCaptcha 需要 Node.js >= 22.5');

input.once('line', line => {
  const { secret } = JSON.parse(line);
  const captcha = createCaptcha({ mode: 'strict' });
  const handle = createHttpHandler(captcha, {
    secret,
    trustedProxies: ['127.0.0.1'],
  });
  const server = http.createServer(async (req, res) => {
    if (!await handle(req, res)) { res.writeHead(404); res.end(); }
  });
  server.requestTimeout = 15000;
  server.headersTimeout = 10000;
  server.on('close', () => { void captcha.close(); });
  server.on('error', error => { console.error(error.message); process.exit(1); });
  const stop = () => {
    server.close();
    server.closeAllConnections();
    input.close();
  };
  input.once('close', stop);
  process.once('SIGINT', stop);
  process.once('SIGTERM', stop);
  server.listen(0, '127.0.0.1', () => {
    process.stdout.write(JSON.stringify({ url: `http://127.0.0.1:${server.address().port}` }) + '\n');
  });
});
