# ADR 0140: Watched-Chip Catalog Resolution, Server-Owned Validation, and Unknown-CC Matching Semantics

Date: 2026-12-10 · Status: Accepted, implemented

## Background

The inference templates page lets users pick accelerator models not yet connected to their cluster in order to browse compatible templates. Previously this entry point was labelled "Edit chips" and only allowed ticking items from a fixed static list. Three issues surfaced in practice:

1. **Incomplete coverage of mainstream and domestic variants, and a static list that can never stay ahead of new SKUs**: models such as NVIDIA H20 / L20 / H800 / A800 / RTX 6000D, AMD MI325X / MI350X / MI355X, Hygon K100_AI / BW100 / BW105 / Z100, and PPU M890P were missing, and when a newer model appears users need a way to watch a custom chip and see how many catalog templates match it.
2. **Template filtering shares `chipmatch` predicates with real deployment selection**: built-in seed `gpus` predicates govern real deployment selection and scheduling (ADR 0009 decisions 10–11). Widening built-in `gpus.name` regular expressions just so short names (`M890`, `P800`, `910C3`) match directly would silently alter production scheduling without real-hardware validation evidence.
3. **Risk of duplicated cross-layer contracts**: without a canonical cross-layer chip key, a single source of vendor identity, and a server-owned validation endpoint, the UI and server easily drift on vendor regexes, CC / `arch_id` syntax rules, name normalization, and error codes; meanwhile an NVIDIA card with unknown compute capability (`cc <= 0` / `NaN` / `Inf`) could falsely satisfy `<x` predicates or trigger `<x` denial rules in `chipmatch`.

## Decision

1. **Built-in seed predicates stay untouched; short names and aliases resolve in the static hardware catalog (upholding ADR 0009 decisions 10–11).**
   - Built-in `gpus` predicates under `internal/server/inferencecatalog/seed/catalog/models/**` are never widened for watched chips or custom input; deployment and scheduling continue to evaluate only verified predicates.
   - Short names and common aliases (`M890`, `M890P`, `P800`, `Ascend910B`, `910C3`, `H20`, `6000D`, etc.) resolve through `hardwarecatalog.LookupByNameOrAlias` to their canonical static catalog card (`PPU M890`, `Kunlunxin P800 PCIe`, `NVIDIA RTX 6000D`, and so on) before template filtering runs.
   - The static catalog (`internal/server/hardwarecatalog/catalog.go`) serves hypothetical template filtering only; it makes no runtime support claim and never participates in scheduling. Curated entries document their provenance in comments (NVIDIA CUDA GPUs table, real-host probe names in `seed/gpu_names_test.go`, `seed/ppu_m890p_test.go`, ADR 0009 decision 10, and built-in AMD CDNA 3/4 seed specs).

2. **Vendor identity, model-name hints, and extra matching dimensions live solely in `internal/accelerator`.**
   - Whether a vendor requires an extra hardware fact beyond vendor and model name (`"cc"` for NVIDIA, `"arch_id"` for AMD, `""` for name-matched vendors) and the vendor's unprefixed model-name hint (`modelNameHint`) are declared on each vendor's `vendorSpec` in `internal/accelerator/<vendor>.go` and exposed through `accelerator.TemplateMatchField(vendor)` and `accelerator.SuggestVendorByModelName(name)`.
   - `internal/server/hardwarecatalog` holds no second vendor regex table and no `switch vendor` branch; it calls `internal/accelerator` to build `VendorProfiles`, compute `ChipKey`, and suggest vendor hints. Unlike `accelerator.InferVendor`, `SuggestVendorByModelName` returns `""` when nothing matches and never guesses NVIDIA.

3. **Canonical `ChipKey` contract, versioning, and legacy migration retirement.**
   - Static catalog cards, detected fleet GPUs, and custom watched chips share one URL-safe canonical key: `v1~<vendor>~<base64url(lower(NormalizeGPUName(name)))>~<cc>~<arch_id>`. Using the RFC 3986 unreserved `~` delimiter avoids `URLSearchParams` percent-encoding and prevents spaces or punctuation in model names from colliding; `cc` is normalized via `hardwarecatalog.FormatCC` (`9.0` → `9`) and `arch_id` is lowercased.
   - This key is persisted in browser `localStorage` and `?chip=` URL parameters. Future key format changes introduce `v2~...` while continuing to read `v1~` during migration.
   - `legacyChipTuple` and `keyMigrations` in `ui/src/pages/inferenceTemplateFlat.ts` (along with the prefix-stripping fallback in `chipDisplayLabel` when server `display_name` is absent) exist strictly to migrate pre-`v1~` NUL-delimited `localStorage` entries and `?chip=` links into canonical `v1~` keys. **Retirement condition**: removable after one full release cycle once persisted watched-chip entries carry `v1~` keys and `display_name`.

4. **`GET /api/v1/inference-templates/chips/resolve` is read-only planning only; the server owns validation and ADR 0067 error codes.**
   - The endpoint performs read-only canonicalization, catalog/alias lookup, cross-vendor conflict detection (`vendor_conflict`), detected-fleet deduplication (`detected_duplicate`), field validation, and catalog-wide match previews using the same `chipmatch` engine as deployment. It writes no database state; watched chips remain a browser-local preference.
   - All business validation rules (name length `<= 80`, supported vendor, NVIDIA `0 < cc <= 30`, AMD `arch_id` syntax) live on the server. The console form's Zod schema (`CustomChipForm.tsx`) checks presence only (reading `extra_required` from server-supplied `vendor_profiles`) and never duplicates format, length, or numeric bounds. When the server is unreachable, submission is blocked with a retry prompt rather than saving unvalidated input offline.
   - Every code returned in `field_errors` (`NAME_REQUIRED`, `NAME_TOO_LONG`, `VENDOR_REQUIRED`, `VENDOR_INVALID`, `CC_REQUIRED`, `CC_INVALID`, `ARCH_ID_REQUIRED`, `ARCH_ID_INVALID`) is declared as a `ChipFieldError*` constant in `internal/server/messages/catalog_template.go` and verified for `en` and `zh` locale coverage by `scripts/i18n-check.mjs` (ADR 0067).

5. **Unknown-CC (`cc <= 0`, `NaN`, `Inf`) matching semantics in `chipmatch`.**
   - When an NVIDIA GPU has unknown compute capability (`cc <= 0`, `NaN`, or `Inf`), `chipmatch.Evaluate` returns a non-match (`"compute capability unknown"`) for any predicate declaring `gpus.cc` (`>=x`, `<x`, `x`, `x..y`).
   - An unknown-CC card therefore neither matches CC-bounded specs nor triggers CC-bounded `unsupported` vetoes (preventing `0.0` from accidentally matching `<8.0` or triggering `<9.0` denial rules), aligned with ADR 0019's principle that missing hardware facts never silently satisfy bounded predicates. This applies uniformly to template previews and deployment selection.

## Options Not Taken

- **Widen built-in `gpus.name` regexes to match short names and unverified variants directly**: alters real deployment and scheduling selection without hardware verification, violating ADR 0009 decisions 10–11.
- **Keep vendor model-name regexes and `extra_field` switches inside `hardwarecatalog`**: creates a second vendor-identity table outside `internal/accelerator` that drifts whenever a new vendor is added (violating `docs/dev/add-accelerator-vendor.md`).
- **Mirror format/range validation in TypeScript Zod and allow offline saves**: duplicates server rules in the UI and risks persisting invalid `cc` or `arch_id` values into `localStorage` when the server is unreachable.
- **Persist watched chips in the server database**: watched chips are a per-browser browsing filter rather than cluster state and do not warrant schema migrations or multi-client synchronization.

## Consequences

- Adding a new accelerator vendor only requires declaring `modelNameHint` and (when applicable) `templateMatchField` in `internal/accelerator/<vendor>.go`; `hardwarecatalog.VendorProfiles`, `SuggestVendorHint`, and `/chips/resolve` pick it up automatically with no extra `switch` branches.
- `summarizeFilteredInferenceModels` in `internal/server/api/inference_template_chips.go` computes final counts, `operation_counts`, and `available_engines` in a single pass with a request-local `APIContract` parse cache, avoiding both an unbounded global `sync.Map` and triple catalog scans.
- `ListDistinctDetectedGPUs()` errors are propagated as HTTP 500 from `/chips/resolve` instead of silently skipping duplicate detection.
- Unknown-CC NVIDIA cards behave identically across template filtering and deployment selection: they neither match nor trigger CC-bounded predicates.

<!-- translation-source-sha256: aa75be91fc9f011c51db2d42db92056cd44a3826cb7b4785045939e279f55541 # ADR 0140: Watched-Chip Catalog Resolution, Server-Owned Validation, and Unknown-CC Matching Semantics -->

<!-- translation-source-sha256: 50118558a0f5944c20898f01181595d2e5b333e1853c02908675196e2fbfe279 ## Background -->

<!-- translation-source-sha256: bde7f362aaedaae405213a786f47f0d967d9319f9bc517799d6125fa708a6c57 ## Decision -->

<!-- translation-source-sha256: 261db7d53f5ca8e656967c935f369f6c1ac7fc82e5eccccee317f1c1d2ad4cd0 ## Options Not Taken -->

<!-- translation-source-sha256: a1c27ae3100481105aa274be2a3ef7a72061ee088def6017786f353057299277 ## Consequences -->
