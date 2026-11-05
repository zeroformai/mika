(() => {
  const button = document.querySelector('[data-retry-at]');
  if (!button) return;
  const label = button.textContent;
  const status = document.querySelector('#email-resend-status');
  const error = document.querySelector('#email-resend-error');
  const form = button.form;
  const tokenInput = document.querySelector('#email-captcha-token');
  let submitting = false;
  const update = () => {
    const remaining = Math.max(0, Math.ceil(Number(button.dataset.retryAt) - Date.now() / 1000));
    button.disabled = submitting || remaining > 0;
    if (!submitting) button.textContent = remaining ? `${remaining}s` : label;
    button.setAttribute('aria-label', remaining ? `${remaining} 秒后可重新发送验证码` : '发送邮箱验证码');
  };
  update();
  const timer = setInterval(update, 1000);
  window.addEventListener('pagehide', () => clearInterval(timer), { once: true });
  window.addEventListener('pageshow', event => { if (event.persisted) window.location.reload(); });
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (submitting || Number(button.dataset.retryAt) > Date.now() / 1000) return;
    submitting = true;
    tokenInput.value = '';
    error.hidden = true;
    button.disabled = true;
    let sent = false;
    try {
      if (form.dataset.captchaEnabled === 'true') {
        button.textContent = '验证中';
        status.textContent = '请完成安全验证后发送邮件。';
        if (!window.verifyCaptcha) throw new Error('安全验证加载失败，请刷新页面重试。');
        const token = await window.verifyCaptcha({ action: 'email-send', cancelMessage: '已取消安全验证，邮件尚未发送。' });
        if (!token) throw new Error('请完成安全验证后重试。');
        tokenInput.value = token;
      }
      button.textContent = '发送中';
      status.textContent = '邮件发送中，请稍候。';
      HTMLFormElement.prototype.submit.call(form);
      sent = true;
      clearInterval(timer);
    } catch (failure) {
      tokenInput.value = '';
      error.textContent = failure.message || '安全验证失败，请重试。';
      error.hidden = false;
      status.textContent = '';
    } finally {
      if (!sent) { submitting = false; update(); }
    }
  });
})();
