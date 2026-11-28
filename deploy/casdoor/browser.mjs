const protectedActions = new Map([
  ['/api/login', 'casdoor-login'],
  ['/api/signup', 'casdoor-signup'],
  ['/api/send-verification-code', 'casdoor-send-code'],
]);
let verificationInProgress = false;

function verificationError(chinese, english) {
  const lang = document.documentElement.lang || navigator.language;
  return Response.json({ status: 'error', msg: lang.toLowerCase().startsWith('zh') ? chinese : english });
}

export async function casdoorCaptchaFetch(resource, options) {
  const url = new URL(resource, location.href);
  const action = protectedActions.get(url.pathname);
  if (url.origin !== location.origin || options?.method !== 'POST' || !action) return fetch(resource, options);
  if (verificationInProgress) {
    return verificationError('请先完成当前的安全验证。', 'Finish the current security check first.');
  }

  verificationInProgress = true;
  const form = document.activeElement?.closest('form') ??
    document.querySelector('.login-button, .signup-button')?.closest('form');
  const container = document.createElement('div');
  let widget;
  try {
    const { render } = await import('/ncaptcha/assets/captcha.esm.js');
    (form?.isConnected ? form : document.body).append(container);
    widget = render(container, { apiUrl: '/ncaptcha/v1', action, form: form ?? undefined, prewarm: false });
    const token = await widget.verify();
    if (!token) return verificationError('已取消安全验证。', 'The security check was canceled.');

    const headers = new Headers(options.headers);
    headers.set('X-Ncaptcha-Token', token);
    return await fetch(resource, { ...options, headers });
  } catch {
    return verificationError('安全验证失败，请重试。', 'The security check failed. Try again.');
  } finally {
    widget?.destroy();
    container.remove();
    verificationInProgress = false;
  }
}
