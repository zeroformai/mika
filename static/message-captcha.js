(() => {
  let library;
  let active = false;
  function loadCaptcha() {
    if (window.Captcha) return Promise.resolve();
    if (!library) {
      library = new Promise((resolve, reject) => {
        const script = document.createElement('script');
        const timer = setTimeout(() => fail(), 15000);
        const fail = () => {
          clearTimeout(timer);
          script.remove();
          library = null;
          reject(new Error('安全验证加载失败，请重试。'));
        };
        script.src = '/captcha/assets/captcha.js';
        script.onload = () => { clearTimeout(timer); window.Captcha ? resolve() : fail(); };
        script.onerror = fail;
        document.head.append(script);
      });
    }
    return library;
  }

  window.verifyCaptcha = async ({ action = 'message', cancelMessage = '已取消安全验证，消息尚未发送。' } = {}) => {
    if (active) throw new Error('请先完成当前安全验证。');
    active = true;
    const dialog = document.getElementById('message-captcha-dialog');
    const container = document.getElementById('message-captcha');
    const status = document.getElementById('message-captcha-status');
    const cancel = document.getElementById('message-captcha-cancel');
    const previousFocus = document.activeElement;
    let captcha;
    let ready = false;
    let settled = false;
    const events = new AbortController();
    try {
      return await new Promise((resolve, reject) => {
        const finish = (token, error) => {
          if (settled) return;
          settled = true;
          error ? reject(error) : resolve(token);
        };
        const cancelled = () => finish(null, new Error(cancelMessage));
        cancel.addEventListener('click', cancelled, { signal: events.signal });
        dialog.addEventListener('cancel', event => {
          event.preventDefault();
          cancelled();
        }, { signal: events.signal });
        dialog.addEventListener('close', cancelled, { signal: events.signal });
        status.textContent = '正在加载安全验证…';
        container.dataset.ready = 'false';
        dialog.showModal();
        void (async () => {
          try {
            await loadCaptcha();
            if (settled) return;
            captcha = window.Captcha.render(container, {
              apiUrl: '/captcha/v1', assetBaseUrl: '/captcha/assets/', action,
              prewarm: false,
              onSuccess: token => finish(token),
              onError: () => { status.textContent = '验证失败，请点击上方验证按钮重试，或取消发送。'; },
            });
            status.textContent = '请按提示完成验证。';
            // The upstream widget opens its accessible rotation puzzle dialog.
            // Wait for its stylesheet before opening it to avoid an unstyled flash.
            const sheet = container.querySelector('.captcha-host').shadowRoot.querySelector('link');
            if (!sheet.sheet) {
              await new Promise((ready, failed) => {
                const timer = setTimeout(() => failed(new Error('安全验证样式加载失败，请重试。')), 15000);
                sheet.addEventListener('load', () => { clearTimeout(timer); ready(); }, { once: true });
                sheet.addEventListener('error', () => { clearTimeout(timer); failed(new Error('安全验证样式加载失败，请重试。')); }, { once: true });
              });
            }
            if (settled) return;
            ready = true;
            container.dataset.ready = 'true';
            const token = await captcha.verify();
            if (!token) cancelled();
          } catch (error) {
            // Widget errors leave its retry button available; loading failures close the dialog.
            if (!ready) finish(null, error);
          }
        })();
      });
    } finally {
      events.abort();
      captcha?.destroy();
      container.replaceChildren();
      if (dialog.open) dialog.close();
      active = false;
      if (previousFocus?.isConnected) previousFocus.focus();
    }
  };
  window.verifyMessageCaptcha = () => window.verifyCaptcha();
})();
