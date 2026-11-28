FROM node:22-alpine
WORKDIR /app
COPY --from=ncaptcha /package.json ./ncaptcha/package.json
COPY --from=ncaptcha /src ./ncaptcha/src
COPY --from=ncaptcha /assets ./ncaptcha/assets
COPY --from=ncaptcha /dist ./ncaptcha/dist
COPY gateway.mjs browser.mjs ./
USER node
CMD ["node", "gateway.mjs"]
