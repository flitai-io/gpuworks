#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

check_max() {
  key=$1
  count=$2
  limit=$(awk -F '\t' -v key="$key" '$1 == key && $3 == "max" { print $2 }' scripts/arch-constraints.txt)
  case "$limit" in ''|*[!0-9]*) echo "Missing or invalid max budget for $key" >&2; exit 1 ;; esac
  case "$count" in ''|*[!0-9]*) echo "Invalid count for $key: $count" >&2; exit 1 ;; esac
  echo "$key $count/$limit (max)"
  if [ "$count" -lt "$limit" ]; then
    echo "WARNING: $key is below its budget ($count < $limit); budget can be tightened" >&2
  fi
  [ "$count" -le "$limit" ]
}

# Keep the command status: a failed audit must never look like zero findings.
failed=0
for kind in long caveat helper message sentences clauses command en inlinehelp; do
  count=$(node scripts/ui_copy_audit.mjs "$kind")
  key=ui_copy_${kind}_strings
  [ "$kind" = inlinehelp ] && key=ui_copy_inline_help_refs
  if ! check_max "$key" "$count"; then
    node scripts/ui_copy_audit.mjs list | awk -F '\t' -v kind="$kind" '$1 == kind' >&2
    failed=1
  fi
done
[ "$failed" -eq 0 ] || exit 1

if ! check_max ui_common_locale_keys "$(node scripts/ui_copy_audit.mjs commonkeys)"; then
  echo "common.json grew: put a feature's copy in its own namespace file (ui/src/i18n/locales/<lang>/<feature>.json); common holds only words several features share" >&2
  exit 1
fi

imports=$(node scripts/ui_overlay_imports.mjs)
count=$(printf '%s\n' "$imports" | awk 'NF { n++ } END { print n+0 }')
if ! check_max ee_ui_internal_imports "$count"; then
  printf '%s\n' "$imports" >&2
  exit 1
fi
if ! check_max ui_raw_color "$(node scripts/ui_style_audit.mjs colors)"; then
  node scripts/ui_style_audit.mjs colors --list >&2
  echo "A colour was written as a value: use a token (var(--fg-muted), bg-surface-raised) so that a theme change reaches it" >&2
  exit 1
fi
if ! check_max ui_raw_radius "$(node scripts/ui_style_audit.mjs radii)"; then
  node scripts/ui_style_audit.mjs radii --list >&2
  echo "A corner radius was written as a value: use a token (var(--radius-md), rounded-lg)" >&2
  exit 1
fi
if ! check_max ui_old_tables "$(node scripts/ui_style_audit.mjs oldtables)"; then
  node scripts/ui_style_audit.mjs oldtables --list >&2
  echo "A table was drawn by hand: use ResourceTable (docs/dev/ui.md)" >&2
  exit 1
fi
if ! check_max ui_antd_sites "$(node scripts/ui_antd_inventory.mjs --count sites)"; then
  echo "    antd is forbidden; per file: node scripts/ui_antd_inventory.mjs --check" >&2
  exit 1
fi
if ! check_max ui_antd_css_rules "$(node scripts/ui_antd_inventory.mjs --count antRules)"; then
  echo "    .ant-* rules are forbidden; per file: node scripts/ui_antd_inventory.mjs --check" >&2
  exit 1
fi
node scripts/ui_antd_inventory.mjs --check
node scripts/ui_style_audit.mjs tables
node scripts/ui_style_audit.mjs managed
node scripts/ui_style_audit.mjs vars

# /settings#<tab> tabs live in location.hash; React Router's useSearchParams
# drops the hash when updating query parameters. Keep settings pages off it.
settings_search_params=""
if [ -f ui/src/pages/SettingsPage.tsx ]; then
  settings_search_params=$(grep -nH 'useSearchParams' ui/src/pages/SettingsPage.tsx 2>/dev/null || true)
fi
if [ -d ui/src/pages/settings ]; then
  settings_dir_hits=$(find ui/src/pages/settings -type f \( -name '*.ts' -o -name '*.tsx' \) ! -name '*.test.ts' ! -name '*.test.tsx' -exec grep -nH 'useSearchParams' {} + 2>/dev/null || true)
  if [ -n "$settings_dir_hits" ]; then
    settings_search_params=$(printf '%s\n%s\n' "$settings_search_params" "$settings_dir_hits")
  fi
fi
settings_search_params=$(printf '%s\n' "$settings_search_params" | grep . | grep -vE '^[^:]+:[0-9]+:[[:space:]]*(//|\*|/\*|\{/\*)' || true)
if [ -n "$settings_search_params" ]; then
  echo "FAIL: useSearchParams is forbidden in ui/src/pages/SettingsPage.tsx and ui/src/pages/settings/ (it clears /settings#<tab> hash); preserve location.hash via useNavigate/URLSearchParams" >&2
  printf '%s\n' "$settings_search_params" | sed 's/^/  /' >&2
  exit 1
fi
if [ -f ui/src/pages/SettingsPage.tsx ] || [ -d ui/src/pages/settings ]; then
  echo "✓ settings pages preserve /settings#<tab> hash (no useSearchParams)"
fi
