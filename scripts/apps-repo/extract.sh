#!/usr/bin/env bash
# Reproduce the gpuworks-app-references repository from the platform repository's apps/
# tree.
#
#   scripts/apps-repo/extract.sh [--platform DIR] [--apps DIR] [--dest DIR] [--commit]
#
#   --platform DIR  the platform checkout to read the contracts from (appspec,
#                   the golden vectors, the result schema, LICENSE, go.mod);
#                   default: the checkout this script is in
#   --apps DIR      a checkout whose apps/ tree is copied (default: --platform).
#                   The platform repository no longer holds apps/ once they are
#                   extracted; to re-sync, point this at a checkout or worktree
#                   of a commit or branch that still has it (for example the
#                   branch that reworks apps/acceptance)
#   --dest DIR      the apps repository (default: ../gpuworks-app-references beside the
#                   platform checkout); created and `git init -b main` when it
#                   is not a git repository; nothing is ever pushed
#   --commit        commit the result: "Import the first-party apps from
#                   gpuworks <sha>" for the first commit, "Sync from gpuworks
#                   <sha>" after that (nothing when the tree did not change)
#
# The script wipes everything in DEST except .git and rebuilds the tree, so a
# re-run against the same platform tree gives the same files (no diff). The
# generated repository is never edited by hand: what is not copied from the
# platform is in overlay/ and goes in verbatim. Run it again whenever the
# platform's apps/ tree changes (the acceptance app's rework in particular).
#
# What it does, in order:
#   1. copies the tracked and untracked-but-not-ignored files of apps/ (the
#      working tree, not only HEAD): apps/internal/runkit -> sdk/go/runkit,
#      apps/internal/apptest -> sdk/go/apptest, every other directory as it is;
#   2. vendors, unchanged (step 5, through the generated repository's own
#      scripts/vendor-contracts.sh), the files the apps' tests hold themselves
#      to: the platform's own reader (internal/appspec, non-test files), the
#      identity header's golden vectors and the job result schema;
#   3. rewrites the copied files with small perl substitutions (import paths,
#      the golden-vector path, paths into the platform tree, links into the
#      platform's docs, the acceptance image's build context) and injects
#      x-gpuworks.version (versions.txt) and x-gpuworks.requires into every
#      compose.yaml that has none;
#   4. copies overlay/ in verbatim and fills three tokens: @PLATFORM_COMMIT@,
#      @GO_VERSION@ and @YAML_VERSION@ (the platform's go.mod). An overlay file
#      never replaces a copied one; that is an error. The one file with a
#      token that is part of the repository's contract is platform.pin: it
#      pins the platform commit the tree was extracted from;
#   5. writes SOURCE and sdk/go/CONTRACTS (sha256 of every vendored file);
#   6. gofmt, `go mod tidy` offline in every module (falls back to the
#      platform's go.sum lines when tidy needs the network);
#   7. checks the result and fails loudly, printing the lines, when a copied
#      file still names the platform tree (gpuworks.ai/gpuworks/, apps/...,
#      internal/server, ../../docs, pkg/extapi, ...).
#
# No whole-file overlay replaces a platform file: every change to a copied file
# is a substitution that must find its text (a missing one fails the post
# check, or, for the acceptance Dockerfile, an explicit assertion).
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
platform="$(cd "$here/../.." && pwd)"
apps_root=""
dest=""
do_commit=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --platform) platform="$(cd "$2" && pwd)"; shift 2 ;;
    --apps) apps_root="$(cd "$2" && pwd)"; shift 2 ;;
    --dest) dest="$2"; shift 2 ;;
    --commit) do_commit=1; shift ;;
    -h|--help) sed -n '2,45p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$dest" ]] || dest="$(dirname "$platform")/gpuworks-app-references"
[[ -n "$apps_root" ]] || apps_root="$platform"
mkdir -p "$dest"
dest="$(cd "$dest" && pwd)"
overlay="$here/overlay"
versions="$here/versions.txt"

die() { echo "extract.sh: $*" >&2; exit 1; }
[[ -d "$platform/internal/appspec" ]] || die "$platform is not a gpuworks checkout (no internal/appspec)"
[[ -d "$apps_root/apps" ]] || die "$apps_root has no apps/ tree: pass --apps with a checkout that still has it"
[[ "$dest" != "$platform" && "$dest" != "$platform"/* ]] || die "DEST must be outside the platform checkout"
for tool in git perl gofmt go sha256sum; do
  command -v "$tool" > /dev/null || die "$tool is required"
done

# ---- the platform commit this tree comes from ------------------------------------------------
sha="$(git -C "$platform" rev-parse HEAD)"
short="$(git -C "$platform" rev-parse --short=9 HEAD)"
sdate="$(git -C "$platform" log -1 --format=%cs HEAD)"
apps_sha="$(git -C "$apps_root" rev-parse HEAD)"
apps_dirty=no
[[ -z "$(git -C "$apps_root" status --porcelain -- apps)" ]] || apps_dirty=yes
sources=(internal/appspec internal/server/appentry/testdata/identity_golden.json docs/reference/app-result.schema.json LICENSE)
if [[ -n "$(git -C "$platform" status --porcelain -- "${sources[@]}")" ]]; then
  dirty=yes
  echo "warning: the platform's source files have uncommitted changes; SOURCE and CONTRACTS say so, and platform.pin names a commit that does not hold them" >&2
else
  dirty=no
fi

go_version="$(sed -n 's/^go \([0-9][0-9.]*\)$/\1/p' "$platform/go.mod" | head -1)"
yaml_version="$(sed -n 's#^[[:space:]]*gopkg.in/yaml.v3 \(v[^[:space:]]*\).*#\1#p' "$platform/go.mod" | head -1)"
[[ -n "$go_version" && -n "$yaml_version" ]] || die "cannot read the go and gopkg.in/yaml.v3 versions from $platform/go.mod"

# ---- start from an empty tree (keep .git) ------------------------------------------------------
[[ -d "$dest/.git" ]] || git -C "$dest" init -q -b main
first_commit=0
git -C "$dest" rev-parse -q --verify HEAD > /dev/null 2>&1 || first_commit=1
find "$dest" -mindepth 1 -maxdepth 1 ! -name .git -exec rm -rf {} +

# ---- 1. copy apps/ ---------------------------------------------------------------------------------
put() { # put <platform path> <dest path>
  mkdir -p "$(dirname "$dest/$2")"
  cp -p "$platform/$1" "$dest/$2"
}
put_app() { # put_app <apps checkout path> <dest path>
  mkdir -p "$(dirname "$dest/$2")"
  cp -p "$apps_root/$1" "$dest/$2"
}
while IFS= read -r -d '' p; do
  [[ -f "$apps_root/$p" ]] || continue # listed, deleted in the working tree
  case "$p" in
    apps/builtin.go | apps/.gitignore) ;;
    apps/internal/runkit/testdata/identity_golden.json) ;; # vendored from --platform in step 5
    apps/internal/runkit/*) put_app "$p" "sdk/go/runkit/${p#apps/internal/runkit/}" ;;
    apps/internal/apptest/*) put_app "$p" "sdk/go/apptest/${p#apps/internal/apptest/}" ;;
    apps/internal/*) die "unknown shared package $p: add it to extract.sh and the overlay's sdk layout" ;;
    apps/*) put_app "$p" "${p#apps/}" ;;
  esac
done < <(git -C "$apps_root" ls-files -co --exclude-standard -z -- apps)

# ---- 2. licence ---------------------------------------------------------------------------------------
# (The vendored contracts are written in step 5, by the overlay's vendor-contracts.sh.)
put LICENSE LICENSE

# ---- 3. rewrite the copied files -----------------------------------------------------------------------
# Not the vendored reader (verbatim), patches and lock files (not ours to edit).
mapfile -d '' text_files < <(find "$dest" -type f ! -path "$dest/.git/*" ! -path "$dest/sdk/go/appspec/*" \
  ! -name '*.patch' ! -name package-lock.json ! -name '*.lock.json' ! -name identity_golden.json ! -name app-result.schema.json \
  \( -name '*.go' -o -name '*.md' -o -name '*.yaml' -o -name '*.yml' -o -name '*.sh' -o -name '*.py' \
     -o -name '*.toml' -o -name 'Dockerfile*' -o -name '.dockerignore' -o -name NOTICE \) -print0)

rewrite() { # rewrite <perl program> <files...>: the program edits $_ (the whole file)
  local prog="$1"; shift
  perl -0777 -i -pe "$prog" "$@"
}

# Specific rewrites first, then the general "strip apps/" one.
rewrite '
  s{gpuworks\.ai/gpuworks/apps/internal/runkit}{gpuworks.ai/app-references/sdk/go/runkit}g;
  s{gpuworks\.ai/gpuworks/apps/internal/apptest}{gpuworks.ai/app-references/sdk/go/apptest}g;
  s{gpuworks\.ai/gpuworks/internal/appspec}{gpuworks.ai/app-references/sdk/go/appspec}g;
  s{gpuworks\.ai/gpuworks/apps/acceptance}{gpuworks.ai/app-references/acceptance}g;
  s{gpuworks\.ai/gpuworks/apps/examples/hello}{gpuworks.ai/app-references/examples/hello}g;
  s{gpuworks\.ai/gpuworks/apps/evalscope}{gpuworks.ai/app-references/evalscope}g;
  # The identity golden vector: the vendored copy beside the verifier.
  s{"\.\./\.\./\.\./internal/server/appentry/testdata/identity_golden\.json"}{"testdata/identity_golden.json"}g;
  s{filepath\.Join\("\.\.", "\.\.", "\.\.", "internal", "server", "appentry", "testdata", "identity_golden\.json"\)}{filepath.Join("..", "..", "sdk", "go", "runkit", "testdata", "identity_golden.json")}g;
  s{\x27\.\.\x27, \x27\.\.\x27, \x27\.\.\x27, \x27\.\.\x27, \x27internal\x27, \x27server\x27, \x27appentry\x27, \x27testdata\x27, \x27identity_golden\.json\x27}{\x27..\x27, \x27..\x27, \x27..\x27, \x27sdk\x27, \x27go\x27, \x27runkit\x27, \x27testdata\x27, \x27identity_golden.json\x27}g;
  s{\$here/\.\./\.\./internal/server/appentry/testdata/identity_golden\.json}{\$here/../sdk/go/runkit/testdata/identity_golden.json}g;
  s{\.\./internal/runkit/testdata/identity_golden\.json}{../../sdk/go/runkit/testdata/identity_golden.json}g;
  s{apps/internal/runkit}{sdk/go/runkit}g;
  s{internal/server/appentry\x27s TestIdentityGoldenVector}{the platform\x27s TestIdentityGoldenVector}g;
  # Comments in the acceptance app that point at the platform package it mirrors.
  s{\(internal/server/appplatform\)}{(the platform\x27s appplatform package, in the gpuworks repository)}g;
  s{\(internal/server/api/dto/app_platform_test\.go\)}{(the platform\x27s api/dto/app_platform_test.go, in the gpuworks repository)}g;
  s{\(internal/server/api/dto AppJobOptions\)}{(dto.AppJobOptions, in the gpuworks repository)}g;
  # Relative links into the platform docs become prose naming the file there.
  s{\[([^\]]+)\]\((?:\.\./)+docs(?:-en)?/([^)#\s]+)(?:#[^)\s]*)?\)}{$1, in the gpuworks repository at `docs/$2`}g;
  # Commands that assumed the platform checkout.
  s{`go test \./apps/evalscope/ \./internal/appspec/`}{`go test .` in this directory};
  s{^go test \./apps/examples/hello/$}{(cd examples/hello \&\& go test ./...)}mg;
  s{-v "\$PWD/apps":/apps}{-v "\$PWD":/apps}g;
  # The hello test that holds the platform tutorial to the app: the tutorial is not in this repository.
  s{\tfor _, page := range \[\]string\{"docs", "docs-en"\} \{\n\t\ttext := read\(filepath\.Join\("\.\.", "\.\.", "\.\.", page, "tutorials", "build-an-app\.md"\)\)}{\tplatformSrc := os.Getenv("GPUWORKS_PLATFORM_SRC")\n\tif platformSrc == "" {\n\t\tif os.Getenv("GPUWORKS_TEST_STRICT") == "1" {\n\t\t\tt.Fatal("GPUWORKS_PLATFORM_SRC is not set: the tutorial lives in the gpuworks repository")\n\t\t}\n\t\tt.Skip("GPUWORKS_PLATFORM_SRC is not set: it names a gpuworks checkout, whose tutorial quotes this app")\n\t}\n\tfor _, page := range []string{"docs", "docs-en"} \{\n\t\ttext := read(filepath.Join(platformSrc, page, "tutorials", "build-an-app.md"))};
  s{\./apps/(acceptance|evalscope|examples)}{./$1}g;
  s{(?<![/\w.-])apps/(acceptance|evalscope|examples)\b}{$1}g;
' "${text_files[@]}"

if grep -q 'func TestTutorialQuotesTheApp' "$dest"/examples/hello/*_test.go && ! grep -q 'GPUWORKS_PLATFORM_SRC' "$dest"/examples/hello/main_test.go; then
  die "examples/hello's tutorial test no longer has the shape the rewrite expects (it reads the platform's docs); adapt extract.sh"
fi

# The acceptance image builds with the apps repository root as its context.
acc="$dest/acceptance"
if [[ -f "$acc/Dockerfile" ]]; then
  rewrite '
    s{^COPY go\.mod go\.sum \./\n}{}mg;
    s{^COPY pkg/(?:extapi|pluginsdk)/go\.mod [^\n]*\n}{}mg;
    s{^COPY sdk/go/runkit sdk/go/runkit\n}{COPY sdk/go/go.mod sdk/go/go.mod\nCOPY sdk/go/runkit sdk/go/runkit\n}m;
    s{^RUN CGO_ENABLED=0 GOPROXY=off go build ([^\n]*) -o /out/acceptance-app \./acceptance\n}{WORKDIR /src/acceptance\nRUN GOWORK=off CGO_ENABLED=0 GOPROXY=off go build $1 -o /out/acceptance-app .\n}m;
  ' "$acc/Dockerfile"
  grep -q '^WORKDIR /src/acceptance$' "$acc/Dockerfile" && grep -q '^COPY sdk/go/go.mod sdk/go/go.mod$' "$acc/Dockerfile" \
    || die "acceptance/Dockerfile no longer has the shape the rewrite expects (the go build line and its COPY lines); adapt extract.sh"
  rewrite '
    s{^!go\.mod\n}{}mg;
    s{^!go\.sum\n}{}mg;
    s{^!pkg/(?:extapi|pluginsdk)/go\.mod\n}{}mg;
    s{^!sdk/go/runkit\n}{!sdk/go/go.mod\n!sdk/go/runkit\n}m;
  ' "$acc/Dockerfile.dockerignore"
  grep -q '^!sdk/go/go.mod$' "$acc/Dockerfile.dockerignore" || die "acceptance/Dockerfile.dockerignore no longer has the shape the rewrite expects"
  rewrite 's{^(\s*)context: \.\./\.\.\s*$}{$1context: ..}mg' "$acc/compose.yaml"
  grep -q '^      context: \.\.$' "$acc/compose.yaml" || die "acceptance/compose.yaml has no build context to point at the repository root"
fi

# x-gpuworks.version (versions.txt: "<app dir name> <version>") and requires.
declare -A app_version=()
while read -r name ver _; do
  [[ -z "$name" || "$name" == \#* ]] && continue
  app_version[$name]="$ver"
done < "$versions"
requires_line='  requires: {platform: ">=26.12"}'
mapfile -d '' composes < <(find "$dest" -name compose.yaml ! -path "$dest/.git/*" -print0 | sort -z)
for f in "${composes[@]}"; do
  name="$(basename "$(dirname "$f")")"
  ver="${app_version[$name]:-}"
  APP_VERSION="$ver" REQUIRES_LINE="$requires_line" APP_FILE="${f#"$dest"/}" rewrite '
    my ($v, $req, $file) = ($ENV{APP_VERSION}, $ENV{REQUIRES_LINE}, $ENV{APP_FILE});
    my ($block) = m/^x-gpuworks:[ \t]*\n((?:[ \t]+[^\n]*\n|[ \t]*\n)*)/m
      or die "$file: no top-level x-gpuworks block\n";
    my $add = "";
    if ($block !~ m/^  version:/m) {
      die "$file: no x-gpuworks.version and none in versions.txt\n" if $v eq "";
      $add .= "  version: \"$v\"\n";
    }
    $add .= "$req\n" if $block !~ m/^  requires:/m;
    s{^(x-gpuworks:[ \t]*\n(?:[ \t]+[^\n]*\n)*?  schema: 2[ \t]*\n)}{$1$add}m
      or die "$file: x-gpuworks has no \"  schema: 2\" line to anchor the version after\n";
  ' "$f"
done

# ---- 4. overlay ----------------------------------------------------------------------------------------
overlay_files=()
while IFS= read -r -d '' f; do
  rel="${f#"$overlay"/}"
  [[ ! -e "$dest/$rel" ]] || die "overlay/$rel would replace a copied file; overlays only add files"
  mkdir -p "$(dirname "$dest/$rel")"
  cp -p "$f" "$dest/$rel"
  overlay_files+=("$dest/$rel")
done < <(find "$overlay" -type f -print0 | sort -z)
perl -i -pe "s/\@PLATFORM_COMMIT\@/$sha/g; s/\@GO_VERSION\@/$go_version/g; s/\@YAML_VERSION\@/$yaml_version/g" "${overlay_files[@]}"

# ---- 5. SOURCE and CONTRACTS ---------------------------------------------------------------------
cat > "$dest/SOURCE" <<EOF
# Generated by scripts/apps-repo/extract.sh in the gpuworks platform repository; do not edit.
# The platform tree this repository was extracted from.
platform-commit: $sha
platform-commit-date: $sdate
platform-sources-uncommitted-changes: $dirty
apps-commit: $apps_sha
apps-uncommitted-changes: $apps_dirty
EOF
"$dest/scripts/vendor-contracts.sh" "$platform"

# ---- 6. gofmt, modules ---------------------------------------------------------------------------------
mapfile -d '' go_files < <(find "$dest" -name '*.go' ! -path "$dest/.git/*" ! -path "$dest/sdk/go/appspec/*" -print0)
gofmt -w "${go_files[@]}"

# Every app directory with Go code is its own module.
modules=("$dest/sdk/go")
for f in "${composes[@]}"; do
  d="$(dirname "$f")"
  if [[ -n "$(find "$d" -name '*.go' ! -path '*/node_modules/*' ! -path "$d/studio/*" -print -quit)" ]]; then
    [[ -f "$d/go.mod" ]] || die "${d#"$dest"/} has Go code but no go.mod; add overlay/${d#"$dest"/}/go.mod"
    modules+=("$d")
  fi
done
for m in "${modules[@]}"; do
  log="$(mktemp)"
  if ! (cd "$m" && GOWORK=off GOFLAGS=-mod=mod GOPROXY=off go mod tidy > "$log" 2>&1); then
    echo "go mod tidy needs the network in ${m#"$dest"/}; taking go.sum lines from the platform's go.sum instead:" >&2
    sed 's/^/  /' "$log" >&2
    grep -E '^gopkg.in/(yaml.v3|check.v1) ' "$platform/go.sum" | sort -u > "$m/go.sum"
  fi
  rm -f "$log"
done

# ---- 7. post checks ------------------------------------------------------------------------------------
fail=0
forbidden='gpuworks\.ai/gpuworks|(?<![/\w.-])apps/(internal|acceptance|evalscope|examples)\b|internal/(server|appspec|runkit)\b|\.\./\.\./(docs|internal|pkg)|\.\./internal/|pkg/(extapi|pluginsdk)|docs-en/'
while IFS= read -r -d '' f; do
  # SOURCE and CONTRACTS name platform paths on purpose, and so does the script that writes CONTRACTS.
  case "$f" in *.patch | */package-lock.json | "$dest"/SOURCE | "$dest"/sdk/go/CONTRACTS | "$dest"/scripts/vendor-contracts.sh) continue ;; esac
  if hits="$(grep -nIP "$forbidden" "$f" 2> /dev/null)"; then
    echo "post check: ${f#"$dest"/} still names the platform tree:" >&2
    sed "s#^#  ${f#"$dest"/}:#" <<< "$hits" >&2
    fail=1
  fi
done < <(find "$dest" -type f ! -path "$dest/.git/*" -print0)
# The vendored reader may name the platform's docs in its comments, nothing else.
if grep -nP 'gpuworks\.ai/gpuworks' "$dest"/sdk/go/appspec/*.go > /dev/null 2>&1; then
  echo "post check: the vendored reader imports the platform module" >&2
  fail=1
fi
while IFS= read -r -d '' f; do
  echo "post check: ${f#"$dest"/} would make the app index list the sdk" >&2
  fail=1
done < <(find "$dest/sdk" -name compose.yaml -print0)
(( fail == 0 )) || die "the extraction left platform references behind (see above); fix the rewrite rules"

# ---- commit ---------------------------------------------------------------------------------------------
if (( do_commit )); then
  git -C "$dest" add -A
  if [[ -z "$(git -C "$dest" status --porcelain)" ]]; then
    echo "nothing changed; no commit"
  else
    if (( first_commit )); then msg="Import the first-party apps from gpuworks $short"; else msg="Sync from gpuworks $short"; fi
    # The commit uses the caller's git identity (user.name/user.email or GIT_AUTHOR_*).
    git -C "$dest" commit -q -m "$msg"
    echo "committed: $msg"
  fi
fi
echo "extracted gpuworks $short ($sdate, uncommitted source changes: $dirty) into $dest"
