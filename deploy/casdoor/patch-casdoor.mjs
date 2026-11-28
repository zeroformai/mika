// Match the auth request builders in the frontend shipped with Casdoor v4.30.0.
// Abort the image build if a vendor upgrade changes their shape.
export function patchCasdoorAuth(main) {
  const calls = [
    '`${ft.serverUrl}/api/signup${If(t)}`',
    '`${ft.serverUrl}/api/login${If(t)}`',
    '`${ft.serverUrl}/api/login?service=${t.service}`',
    '`${ft.serverUrl}/api/login${t}`',
    '`${J}/api/send-verification-code`',
  ];
  for (const call of calls) {
    const match = `fetch(${call},`;
    if (main.split(match).length !== 2) throw new Error(`Casdoor request builder changed: ${call}`);
    main = main.replace(match, `casdoorCaptchaFetch(${call},`);
  }
  return 'import { casdoorCaptchaFetch } from "/ncaptcha/browser.mjs";\n' + main;
}
