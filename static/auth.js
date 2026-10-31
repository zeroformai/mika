(async () => {
  const container = document.querySelector('#auth-captcha');
  if (!container) return;
  const form = container.closest('form');
  const submit = form.querySelector('[type="submit"]');
  const tokenInput = form.querySelector('#captcha-token');
  const error = form.querySelector('#auth-captcha-error');
  const showError = message => {
    error.textContent = message;
    error.hidden = !message;
  };
  if (!window.Captcha) {
    showError('安全验证加载失败，请刷新页面重试。');
    return;
  }
  let captcha;
  container.inert = true;
  container.setAttribute('aria-busy', 'true');
  try {
    captcha = Captcha.render(container, {
      apiUrl: '/captcha/v1',
      assetBaseUrl: '/captcha/assets/',
      action: container.dataset.action,
      form,
      onExpire() { tokenInput.value = ''; },
    });
    // Keep the auth-page theme in Mika; the upstream widget owns its behavior.
    const theme = document.createElement('link');
    theme.rel = 'stylesheet';
    theme.href = '/auth-captcha.css?v=1';
    const shadow = container.querySelector('.captcha-host')?.shadowRoot;
    if (!shadow) throw new Error('安全验证初始化失败');
    // Shadow DOM links do not block paint. Wait for both sheets before revealing.
    const stylesReady = Promise.all([...shadow.querySelectorAll('link[rel="stylesheet"]'), theme].map(link => {
      if (link.sheet) return Promise.resolve();
      return new Promise((resolve, reject) => {
        link.addEventListener('load', resolve, { once: true });
        link.addEventListener('error', () => reject(new Error('安全验证样式加载失败')), { once: true });
      });
    }));
    shadow.append(theme);
    await stylesReady;
    container.dataset.ready = 'true';
    container.inert = false;
    container.removeAttribute('aria-busy');
  } catch {
    captcha?.destroy();
    container.removeAttribute('aria-busy');
    showError('安全验证加载失败，请刷新页面重试。');
    return;
  }
  submit.disabled = false;
  let submitting = false;
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (submitting) return;
    submitting = true;
    submit.disabled = true;
    showError('');
    try {
      const token = await captcha.verify();
      if (!token) return;
      tokenInput.value = token;
      HTMLFormElement.prototype.submit.call(form);
    } catch (failure) {
      tokenInput.value = '';
      if (failure.name !== 'AbortError') showError(failure.message || '安全验证失败，请重试。');
    } finally {
      submitting = false;
      submit.disabled = false;
    }
  });
  window.addEventListener('pageshow', event => {
    if (event.persisted) { tokenInput.value = ''; captcha.reset(); submit.disabled = false; }
  });
})();
