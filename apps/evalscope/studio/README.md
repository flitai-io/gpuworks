# Eval Studio — front end

React 18 + TypeScript + Vite + antd 5 single-page app served by the studio backend under `/studio/` (below the
app's base path, see [Base path](#base-path)). The HTTP contract is the backend's Pydantic models
(`../studio_service/evalscope_studio/schemas/`), exported to `src/api/generated/`.

## Build output (for the image)

```bash
npm ci
npm run lint && npm test && npm run build
```

`npm run build` type-checks and writes the bundle to **`apps/evalscope/studio/dist/`** (relative URLs, `base: "./"`):
`dist/index.html`, `dist/assets/*`, and `dist/classic-link.js` (the floating "Eval Studio" button the backend injects
into the classic UI). The image build copies the whole `dist/` directory into the backend package's static folder,
e.g. `COPY --from=studio-web /src/studio/dist/ /tmp/studio_service/evalscope_studio/static/`. The backend serves
`/studio/<file>` from there and falls back to `index.html` for client routes. `dist/` and `node_modules/` are not
committed.

## Develop

| Command | What |
|---|---|
| `npm run dev:mock` | Dev server on <http://localhost:5174/studio/> with the **mock backend** (MSW in a service worker, no Python needed). State lives in memory; running tasks advance on every progress poll. |
| `npm run dev` | Dev server proxying `/api` and `/dashboard` to a real backend: `STUDIO_BACKEND=http://127.0.0.1:9000` (default) — e.g. `evalscope-studio serve --port 9000`. |
| `npm test` | vitest + React Testing Library on jsdom, against the same mock handlers (`tests/server.ts`). |
| `npm run test:coverage` | Coverage over all of `src/` (`coverage.all`). |
| `npm run lint` | eslint + prettier check. |
| `npm run typecheck` | `tsc` only. |
| `npm run contracts:generate` | Regenerate `src/api/generated/` from the backend's Pydantic models (`python -m evalscope_studio.schemas.export` in `../studio_service`, or `STUDIO_SERVICE_DIR`; `PYTHON` picks the interpreter). |
| `npm run drift` | Regenerate and fail if `src/api/generated/` changed. |

Language: `?lang=zh|en` on first load, then the header switch (stored in `localStorage`, the user's choice wins over
later `?lang=`). `?model=<served name>` on `/` opens the wizard with that platform model preselected (the platform's
"evaluate this model" link).

## Base path

The service may serve the whole app below a path (`GPUWORKS_BASE_PATH`, e.g. `/app/evalscope` on the GPUWorks
platform). The build therefore uses relative asset URLs; when the backend serves `index.html` it rewrites `./assets/...`
to `<base>/studio/assets/...` and adds `<meta name="evalscope-base-path" content="<base>">`. `src/basePath.ts` reads
that tag once: the router's basename is `<base>/studio`, and every app-absolute URL the studio builds (studio and patch
API requests, uploads, CSV and report links, the link to the classic UI) goes through `withBase()`. Without the tag (the
root, the dev server, tests) the base is empty. `tests/basePath*.test.ts` cover both.

## Layout

```
src/
  api/        client.ts (fetch wrapper, StudioApiError, XHR uploads), types.ts (contract types),
              endpoints/ (one function per route), hooks/queries.ts (react-query keys, polling), generated/
  components/ shared UI (layout, pickers, CodeEditor, Chart, ErrorAlert, spec form, …)
  pages/      one directory per area (overview, wizard, tasks, results, compare, datasets, benchmark,
              scoring, endpoints, templates)
  i18n/       i18next setup + locales/{zh,en}/<namespace>.json (key sets must match; tests/i18n.keys.test.ts)
  mocks/      fixtures.ts (literal API examples), db.ts (in-memory state), handlers/ (every studio route),
              logic/ (mock-side file parsing & mapping, compile/YAML diff, extractor/judge/scorer try-outs)
tests/        *.test.ts(x), setup.ts (jsdom shims), server.ts (msw/node), utils.tsx (renderRoute, failRoute…)
```

In tests, `CodeEditor` and `Chart` render labelled textarea / placeholder elements (jsdom cannot drive CodeMirror or
canvas); `getComputedStyle` returns inline styles only, because jsdom resolving antd's CSS-in-JS made every role query
take seconds.
