# Generated contract types

`contracts.schema.json` and `contracts.ts` are produced by `npm run contracts:generate`
(`scripts/generate-contracts.mjs`: `python -m evalscope_studio.schemas.export` from `../studio_service`, then
json-schema-to-typescript). Do not edit them by hand; `npm run drift` (`--check`, no git needed) fails when they
are stale, and the image build runs it.

The schema describes responses: fields with defaults are required (every response carries them), except in
request-only models (`StudioRequest` subclasses and the library modules' request bodies), where they may be
omitted. `../types.ts` re-exports these types under the UI's names; responses the backend builds as plain dicts
(custom benchmarks, scoring methods, results) stay hand-written there.
