#!/usr/bin/env bash
# The UI check the ui-check CI job runs, and anyone can run locally from the
# repository root: build the server with the UI from internal/server/webui/dist,
# start a disposable experience environment, and walk it with
# ui/tests/browser/ui-check.mjs. A successful walk is followed by the resource
# detail and network table geometry checks in tests/browser/detail-spacing.mjs,
# and by the main operations (create, edit, delete) in test/e2e/ui_flows.py.
# Every UI change checks popup geometry in the current gallery.
# With a comparison, a change to the shared components also gets a report per
# component from tests/browser/component-gallery.mjs.
# On a merge request only the pages the change
# touches are walked (scripts/ui_antd_inventory.mjs --affected); a change to a
# shared file walks them all. With UI_CHECK_COMPARE=1 the target branch's UI is
# built too and served against the same environment, so the report shows the
# states that look different for a person to confirm.
#
# A local run leaves the checkout alone: it copies the working tree, uncommitted
# files included, to a temporary directory and builds and tests there. The report
# goes to a new temporary directory, or to UI_CHECK_OUT. CI works in its own
# checkout and writes ui-check-report/ there.
#
#   scripts/ui_check_ci.sh                 # every page, no comparison
#   UI_CHECK_BASE_REF=origin/master scripts/ui_check_ci.sh
#   UI_CHECK_COMPARE=1 UI_CHECK_BASE_REF=origin/master scripts/ui_check_ci.sh
#   UI_CHECK_CONCURRENCY=1 scripts/ui_check_ci.sh   # one combination at a time
#
# Two combinations of theme, language and width are walked at once. More on a
# machine with few cores leaves pages half loaded when they are looked at; the
# "! unsettled" lines in the log show that.
#
# Needs Go, Node, Python Playwright and Chromium. CHROME_PATH can select an
# existing Chromium for both browser test runners.
set -euo pipefail

# Git questions go to repo; everything that writes uses root, a copy of it locally.
repo=$(cd "$(dirname "$0")/.." && pwd)
root=$repo
# Reading the repository must not refresh its index either.
export GIT_OPTIONAL_LOCKS=0
work=$(mktemp -d)
port=${UI_CHECK_PORT:-8899}
compare_port=$((port + 1))
pids=()
cleanup() { for pid in ${pids[@]+"${pids[@]}"}; do kill "$pid" 2>/dev/null || true; done; rm -f "$root/ui/node_modules/.ui-check-preview.mjs"; rm -rf "$work"; }
trap cleanup EXIT

if [ -n "${CI:-}" ]; then
  out=${UI_CHECK_OUT:-$root/ui-check-report}
else
  out=${UI_CHECK_OUT:-$(mktemp -d "${TMPDIR:-/tmp}/gpuworks-ui-check-report.XXXXXX")}
  root=$work/repo
  mkdir "$root"
  echo "ui-check: copying the working tree; the checkout itself is not written to"
  # Tracked and new files as they are now, less the deleted ones; then the
  # ignored build outputs worth reusing. Times are kept for the check below.
  (cd "$repo" && git ls-files -coz --exclude-standard | while IFS= read -r -d '' file; do
    if [ -e "$file" ] || [ -L "$file" ]; then printf '%s\0' "$file"; fi
  done | tar --null -T - -cf -) | tar -xpf - -C "$root"
  for dir in internal/server/webui/dist internal/server/agentbin/dl ui/node_modules; do
    if [ -d "$repo/$dir" ]; then mkdir -p "$root/$dir"; cp -pPR "$repo/$dir/." "$root/$dir/"; fi
  done
  (cd "$root/ui" && node ensure-deps.mjs)
fi
mkdir -p "$out"
out=$(cd "$out" && pwd)
cd "$root"
echo "ui-check: report directory: $out"

# CI brings the UI built from this commit (the core-ui artifact). Locally,
# rebuild when the sources are newer than the build, or the check would walk
# an old UI and report faults already fixed.
if [ -z "${CI:-}" ] && { [ ! -f internal/server/webui/dist/index.html ] || [ -n "$(find ui/src ui/index.html -newer internal/server/webui/dist/index.html -print -quit)" ]; }; then
  echo "ui-check: the built UI is older than ui/src; rebuilding"
  (cd ui && npm run build > "$work/ui-build.log" 2>&1) || { tail -30 "$work/ui-build.log" >&2; exit 2; }
fi
for p in "$port" "$compare_port"; do
  if curl -fsS -o /dev/null --max-time 2 "http://127.0.0.1:$p/" 2>/dev/null; then echo "ui-check: port $p is in use; stop what listens there or set UI_CHECK_PORT" >&2; exit 2; fi
done
test -f internal/server/webui/dist/index.html || { echo "ui-check: build the UI first (make ui, or the core-ui artifact)" >&2; exit 2; }

echo "ui-check: checking vendor marks, template detail colours and profile selection"
# Use one executable for both runners. Chrome can also be installed outside
# PATH (for example on macOS), where Playwright resolves the stable channel.
if [ -z "${CHROME_PATH:-}" ]; then
  for name in google-chrome google-chrome-stable chromium chromium-browser; do
    if browser=$(command -v "$name"); then
      export CHROME_PATH="$browser"
      break
    fi
  done
fi
UI_BROWSER_CHANNEL=chrome make test-ui-template-catalog-layout UI_TEMPLATE_CATALOG_TESTS="\
TemplateCatalogLayout.test_vendor_marks_follow_the_theme \
TemplateCatalogLayout.test_detail_profile_list_uses_theme_surface_and_dividers \
TemplateCatalogLayout.test_detail_spec_selection_and_wide_markdown_table"

changed() {
  ! git -C "$repo" diff --quiet "$UI_CHECK_BASE_REF" -- "$@" ||
    [ -n "$(git -C "$repo" ls-files --others --exclude-standard -- "$@")" ]
}

check_gallery() {
  if [ -n "${UI_CHECK_BASE_REF:-}" ] && ! changed ui/ scripts/ui_check_ci.sh scripts/ui_antd_inventory.mjs .github/workflows/ui-check.yml .gitlab-ci.yml; then
    return
  fi
  echo "ui-check: checking component gallery popup geometry"
  (cd ui && node tests/browser/component-gallery.mjs --out "$out/gallery")
}

check_gallery
routes_arg=()
if [ -n "${UI_CHECK_BASE_REF:-}" ]; then
  # It resolves the changed files against the current directory.
  (cd "$repo" && node scripts/ui_antd_inventory.mjs --base "$UI_CHECK_BASE_REF" --affected) > "$work/affected.json"
  # Harness-only changes have no page owner. Exercise the fixtures and a real picker.
  if [ "$(cat "$work/affected.json")" = "[]" ] &&
     changed scripts/ui_check_ci.sh scripts/ui_antd_inventory.mjs .github/workflows/ui-check.yml .gitlab-ci.yml \
       test/e2e/model_picker_height ui/tests/browser/{ui-check,page-states,settle-report,in-parallel,popup-rules,rule-fixtures}.mjs; then
    echo '["/deploy"]' > "$work/affected.json"
  fi
  echo "ui-check: pages to walk: $(cat "$work/affected.json")"
  if [ "$(cat "$work/affected.json")" = "[]" ]; then
    echo "ui-check: no affected pages; running the detail-spacing checks"
    (cd ui && node tests/browser/detail-spacing.mjs "$out/detail-spacing") || exit $?
    test -s "$out/detail-spacing/measurements.json" || { echo "ui-check: the detail-spacing checker produced no measurements; failing" >&2; exit 2; }
    exit 0
  fi
  routes_arg=(--affected "$work/affected.json")
fi

# The experience environment installs this host's agent from the server's
# embedded set (internal/server/agentbin/dl, filled by make cross-agents). A
# fresh checkout, as on CI, has none: embed just the host's. cross-agents
# replaces the whole embedded set, so it runs only when this one is missing.
host_platform="$(go env GOOS)/$(go env GOARCH)"
agent_dir=internal/server/agentbin/dl
host_agent=gpuworks-agent-${host_platform/\//-}
if [[ ! -f "$agent_dir/pack/$host_agent.zst" && ! -f "$agent_dir/$host_agent.zst" && ! -f "$agent_dir/$host_agent" ]]; then
  echo "ui-check: embedding the $host_platform agent"
  make cross-agents PLATFORMS="$host_platform" > "$work/agent-build.log" 2>&1 || { tail -30 "$work/agent-build.log" >&2; exit 2; }
fi
echo "ui-check: building the server"
CGO_ENABLED=0 go build -buildvcs=false -o "$work/gpuworks" ./cmd/gpuworks

if [ -z "${UI_CHECK_BASE_REF:-}" ] || changed scripts/ui_check_ci.sh test/e2e/model_picker_height \
    ui/src/pages/DeployPage.tsx ui/src/pages/deploy \
    ui/src/components ui/src/ui-kit ui/src/theme ui/src/{styles,app}.css 'ui/src/i18n/locales/*/deploy.json'; then
  echo "ui-check: checking model picker height"
  (
    # The case records Git revisions, so use the checkout even on local runs.
    cd "$repo"
    python=${UI_BROWSER_PYTHON:-python3}
    channel=chrome
    if [ -n "${CHROME_PATH:-}" ]; then
      # The case accepts a channel only. Point its private Chromium path at CI's browser.
      export PLAYWRIGHT_BROWSERS_PATH="$work/browsers"
      browser=$("$python" -B -c 'from playwright.sync_api import sync_playwright
with sync_playwright() as p: print(p.chromium.executable_path)')
      mkdir -p "$(dirname "$browser")"
      ln -s "$CHROME_PATH" "$browser"
      channel=chromium
    fi
    for locale in en zh; do
      result=0
      PYTHONPATH=test/e2e "$python" -B -m model_picker_height.case --server-bin "$work/gpuworks" \
        --locale "$locale" --target-ref "${UI_CHECK_BASE_REF:-HEAD}" --browser-channel "$channel" \
        --artifact-dir "$work/model-picker-$locale" || result=$?
      # Only the scanned report belongs in the job artifacts, never the SQLite directory.
      report="$work/model-picker-$locale/report.json"
      if [ -f "$report" ] && grep -q '^  "artifact_scan": "PASS"' "$report"; then
        cp "$report" "$out/model-picker-$locale.json"
      fi
      if [ "$result" -ne 0 ]; then exit "$result"; fi
    done
  )
fi

head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/pw"
"$work/gpuworks" experience --data "$work/data" --password-file "$work/pw" --addr "127.0.0.1:$port" > "$work/server.log" 2>&1 &
pids+=($!)
for _ in $(seq 1 60); do curl -fsS -o /dev/null "http://127.0.0.1:$port/" && break; sleep 1; done
curl -fsS -o /dev/null "http://127.0.0.1:$port/" || { echo "ui-check: the experience server did not start" >&2; tail -40 "$work/server.log" >&2; exit 2; }

compare_arg=()
if [ "${UI_CHECK_COMPARE:-0}" = "1" ] && [ -n "${UI_CHECK_BASE_REF:-}" ]; then
  echo "ui-check: building the UI of $UI_CHECK_BASE_REF for comparison"
  # An export, not a git worktree: that would be registered in the shared .git.
  mkdir "$work/base"
  git -C "$repo" archive "$UI_CHECK_BASE_REF" | tar -xf - -C "$work/base"
  # The offline benchmark report is built first (ui/package.json "build"); the
  # console imports it from node_modules/.cache, here the shared install's, which
  # every build of this checkout rebuilds before use.
  (cd "$work/base/ui" && ln -s "$root/ui/node_modules" node_modules \
    && { [ ! -f vite.report.config.ts ] || npx vite build --config vite.report.config.ts; } \
    && npx vite build --outDir "$work/base-dist" --emptyOutDir) > "$work/base-build.log" 2>&1 \
    || { echo "ui-check: could not build $UI_CHECK_BASE_REF; comparing skipped" >&2; tail -20 "$work/base-build.log" >&2; }
  if [ -f "$work/base-dist/index.html" ]; then
    # Inside ui/node_modules so the script resolves vite from the UI's own install.
    preview="$root/ui/node_modules/.ui-check-preview.mjs"
    cat > "$preview" <<EOF
import { preview } from "vite";
const server = await preview({ root: "$work/base/ui", configFile: false, build: { outDir: "$work/base-dist" },
  preview: { host: "127.0.0.1", port: $compare_port, strictPort: true, proxy: { "^/api(?:/|$)": { target: "http://127.0.0.1:$port", ws: true } } } });
server.printUrls();
EOF
    # exec: the recorded pid is node itself, so cleanup stops it rather than a subshell.
    (cd "$root/ui" && exec node "$preview") > "$work/preview.log" 2>&1 &
    pids+=($!)
    for _ in $(seq 1 30); do curl -fsS -o /dev/null "http://127.0.0.1:$compare_port/" 2>/dev/null && break; sleep 1; done
    if curl -fsS -o /dev/null "http://127.0.0.1:$compare_port/" 2>/dev/null; then
      compare_arg=(--compare "http://127.0.0.1:$compare_port")
    else
      echo "ui-check: the $UI_CHECK_BASE_REF UI did not start; comparing skipped" >&2; tail -20 "$work/preview.log" >&2
    fi
  fi
fi

cd ui
# The menu data need not contain a wide residency block, a long enough
# time series for a slider, or an open editor search panel.
if [[ ",${UI_CHECK_THEMES:-light,dark}," == *,dark,* ]]; then
  node tests/browser/semantic-visuals.mjs "$out/semantic"
fi
status=0
node tests/browser/ui-check.mjs --base "http://127.0.0.1:$port" --password-file "$work/pw" \
  --widths "${UI_CHECK_WIDTHS:-1440,1024}" --locales "${UI_CHECK_LOCALES:-zh,en}" --themes "${UI_CHECK_THEMES:-light,dark}" \
  --concurrency "${UI_CHECK_CONCURRENCY:-2}" --out "$out" ${routes_arg[@]+"${routes_arg[@]}"} ${compare_arg[@]+"${compare_arg[@]}"} || status=$?
# The base checkout still stands here: draw its components beside this one's.
if [ "$status" -eq 0 ] && [ -f "$work/base-dist/index.html" ] && ! git -C "$repo" diff --quiet "$UI_CHECK_BASE_REF" -- ui/src/components/ui ui/src/ui-kit ui/src/theme ui/src/app.css ui/src/styles.css ui/tests/browser/gallery; then
  echo "ui-check: comparing the shared components"
  node tests/browser/component-gallery.mjs --base-src "$work/base/ui/src" --out "$out/components" || status=$?
fi
if [ "$status" -eq 0 ] && [ ! -s "$out/results.json" ]; then echo "ui-check: the checker produced no results; failing" >&2; status=2; fi
if [ "$status" -eq 0 ]; then
  echo "ui-check: checking resource detail spacing and network tables"
  node tests/browser/detail-spacing.mjs "$out/detail-spacing" > "$work/detail-spacing.log" 2>&1 || { status=$?; tail -30 "$work/detail-spacing.log" >&2; }
fi
if [ "$status" -eq 0 ] && [ ! -s "$out/detail-spacing/measurements.json" ]; then echo "ui-check: the detail-spacing checker produced no measurements; failing" >&2; status=2; fi
if [ "$status" -eq 0 ]; then
  echo "ui-check: walking the main operations"
  "${UI_BROWSER_PYTHON:-python3}" -B "$root/test/e2e/ui_flows.py" --server-bin "$work/gpuworks" --out "$out/flows" || status=$?
fi
exit "$status"
