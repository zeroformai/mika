KaTeX 0.19.1, vendored from https://registry.npmjs.org/katex/-/katex-0.19.1.tgz
Upstream: https://github.com/KaTeX/KaTeX

Includes the unmodified dist/katex.min.js, dist/katex.min.css, dist/fonts/ and
MIT license. The frontend loads these assets from the same origin only when a
completed math expression is encountered. No CDN or Node build step is required.

To update, copy the same release files and license from the npm package, update
the version in app.js, and run `node scripts/test-math-rendering.mjs`.
