# App Index

An app repository publishes the apps and versions it offers in one `index.json`, with the compose file of each version beside it, checked by sha256. The platform reads indexes from three places: the one embedded in the server (the repository `builtin`, from which the built-in apps are preinstalled), the official repository (`official`, through "Check for updates" on the release channel or an uploaded index bundle), and repositories an administrator adds by address. For how to install, upgrade and roll back see [Running Apps](../how-to/run-apps.md#版本升级与回滚), and for the design rationale [ADR 0151](../adr/0151-app-versions-indexes-and-the-apps-repository.md). The machine-readable structure is [app-index.schema.json](app-index.schema.json).

## Directory Layout

```text
index.json
<app>/<version>/compose.yaml
<app>/icon.svg            optional
```

`gpuworks app index build` writes this layout. Every path is relative to `index.json` and must be clean: it does not start with `/`, contains no `..`, `.`, empty segment, backslash or control character, is at most 256 bytes, and is not `index.json` itself.

## index.json

```json
{
  "format": 1,
  "serial": 3,
  "generated_at": "2026-12-01T08:00:00Z",
  "apps": [
    {
      "name": "hello",
      "title": {"en": "Hello", "zh": "你好"},
      "description": {"en": "The example app", "zh": "示例应用"},
      "icon": {"path": "hello/icon.svg", "sha256": "…"},
      "versions": [
        {
          "version": "0.3.0",
          "schema": 2,
          "requires": {"platform": ">=26.12"},
          "compose": {"path": "hello/0.3.0/compose.yaml", "sha256": "…"},
          "images": [{"ref": "gpuworks/app-example-hello:0.3.0", "sources": []}],
          "capabilities": ["gpus", "api", "pages"],
          "changelog": {"en": "Adds the run page.", "zh": "加上执行页面。"},
          "released_at": "2026-12-01T08:00:00Z"
        }
      ]
    }
  ]
}
```

| Field | Meaning |
|---|---|
| `format` | Required, `1`. Any other value is `APP_INDEX_FORMAT`; another format is never guessed at |
| `serial` | Grows with every publication of the repository; the platform does not take an index with a lower serial number than the one held (`APP_INDEX_SERIAL_OLDER`) |
| `generated_at` | When it was generated (RFC 3339) |
| `apps` | Required (`[]` for an empty repository), sorted by `name`, no name twice, at most 512 |
| `apps[].name` | The app's name, equal to the compose file's `name` |
| `apps[].title`, `description` | `{en, zh}`, both languages present; taken from the file of the newest version |
| `apps[].icon` | Optional, `{path, sha256}` of the icon file (SVG or PNG, at most 256 KiB) |
| `apps[].versions` | Newest first, sorted by semantic version, no version twice, at most 64 |
| `version` | A semantic version, equal to the file's `x-gpuworks.version` |
| `schema` | The file's `x-gpuworks.schema`; a version the platform cannot read is listed as not installable (`APP_INDEX_SCHEMA_UNSUPPORTED`) |
| `requires.platform` | The file's `x-gpuworks.requires.platform`, left out when there is none |
| `compose` | `{path, sha256}` of the compose file (at most 1 MiB) |
| `images` | The images the services use, once each in the services' order: `ref`, an optional `digest` (`sha256:<64 hexadecimal digits>`) and `size_bytes`; `sources` are the addresses in the file's `image_sources` that name this image (same repository path and tag, see [Further pull addresses of the images](app-format.md#镜像的其他拉取地址)), an empty list when none does |
| `capabilities` | The names of the [permissions](app-format.md#权限) the file declares, in the platform's order |
| `changelog` | The release notes of this version, `{en, zh}`, may be empty |
| `released_at` | When it was released |

The platform first checks the structure, then reads each version's file and checks its sha256 (`APP_INDEX_CHECKSUM`; a missing file is `APP_INDEX_FILE_MISSING`), reads the compose file with the same check as `gpuworks app lint` (`APP_INDEX_COMPOSE_INVALID`), and requires that the name, version, schema, `requires`, permissions and images the index states are the ones in the file (`APP_INDEX_COMPOSE_MISMATCH`). When a version's `requires.platform` does not allow this platform, that version is listed as not installable (`APP_NEEDS_NEWER_PLATFORM`).

## Index Bundle

The directory above packed into one tar (it may be gzip-compressed) is an index bundle, with `index.json` at the root:

```bash
gpuworks app index build ./apps --out ./index --bundle apps-index.tar.gz
# or, for an existing directory:
tar -C ./index -czf apps-index.tar.gz .
```

A bundle may hold only regular files and directories: a link, a device or a duplicate member is `APP_INDEX_BUNDLE`, an unclean path is `APP_INDEX_PATH`; unpacked it has at most 4096 files and 64 MiB, and each file at most 4 MiB (`APP_INDEX_LIMIT`). An offline site uploads it under "App repositories" in the app center, as the official repository's index.

## Building and Verifying

```bash
gpuworks app index build DIR --out OUT [--base INDEX] [--only APP,...] [--serial N] [--bundle FILE]
gpuworks app index verify INDEX
```

`build` looks under `DIR` for every directory holding a `compose.yaml` (one directory per app, not looking further inside; hidden directories and `data`, `node_modules`, `vendor` and `testdata` are skipped), checks each as `gpuworks app lint` does, and requires `x-gpuworks.version`. An optional `release.json` in the app directory (`{"changelog": {"en", "zh"}, "released_at"}`) gives the release notes and the release time, and `icon.svg` or `icon.png` is the icon. `--base` is the previously published index (a directory or a bundle): the new index keeps all its versions and its serial number grows by one; a version whose content changed is refused (`APP_INDEX_VERSION_DUPLICATE`), so a changed file needs a new version number. With `SOURCE_DATE_EPOCH` set it is used as the generation time, so the same input gives the same output.

`verify` reads an index directory or bundle and checks each item by the rules above; it exits 0 when it passes, 1 when it does not, and 2 when it cannot be read.

## The Embedded Snapshot and apps.lock

The server embeds an index (`internal/server/appsnapshot/index`) holding one version of each built-in app, pinned by `apps.lock` in the platform repository's root:

```json
{
  "index": "gpuworks-app-references",
  "source": "<the apps repository's commit>",
  "serial": 1,
  "apps": [
    {"name": "acceptance", "version": "0.4.0", "compose_sha256": "…", "preinstall": true},
    {"name": "evalscope", "version": "1.0.0", "compose_sha256": "…", "preinstall": true},
    {"name": "finetune", "version": "0.1.0", "compose_sha256": "…", "preinstall": false}
  ]
}
```

`make apps-snapshot APPS_REPO=../gpuworks-app-references` regenerates the snapshot and the lock from a checkout of the apps repository, for the app names in the lock (taking the versions in the checkout); `go run ./scripts/appsnapshot -index <URL, directory or index bundle>` instead takes the versions the lock names from a published index and checks the digests. The generated files are committed, the build needs no network, and the tests in `internal/server/appsnapshot` check that the snapshot agrees with the lock.

Regeneration is reproducible: the same checkout and lock give byte-identical files. When the lock already records an index name it is kept (whatever the checkout's directory is called, for example a worktree named otherwise); only a lock without one takes the checkout directory's name. The index and the versions the checkout adds are stamped with the checkout's last commit time, while a version the current snapshot already holds with the same compose digest (same app, version and sha256) keeps its `released_at`.

`preinstall` decides whether the server that owns the store installs the app by itself (ADR 0151 amendment):

- `true`: a built-in app, preinstalled when a fresh server starts and raised to the embedded version on a platform upgrade (the rules are in [Run Apps](../how-to/run-apps.md)).
- `false`: only listed as installable in the embedded repository `builtin` (`installed: null` and `action: "install"` in `GET /api/v1/app-catalog/available`), installed automatically neither on a fresh server nor on an upgrade. Once an administrator installs it from the embedded repository it is a built-in app, raised with platform upgrades and uninstallable like the other built-in apps.
- Absent reads as `true`, so a lock written before the field keeps preinstalling every app; `make apps-snapshot` writes it for every app.

An app that was preinstalled before and is later set to `false` is not uninstalled; a built-in app an administrator uninstalled is not installed again.

When generating, the lock is copied into the snapshot unchanged (`internal/server/appsnapshot/index/apps.lock`); the server reads `preinstall` from that copy, and the format of `index.json` does not change. The snapshot test requires the copy to agree with the lock in the root directory.

To embed a new app, add an entry to `apps` in `apps.lock` by hand, in name order, with only its name and whether it is preinstalled, for example `{"name": "finetune", "preinstall": false}`, then run `make apps-snapshot` against a checkout of the apps repository that holds it: the generator takes that app's newest version in the checkout and fills in `version` and `compose_sha256`. Note that `make apps-snapshot` passes `-update`, so every app in the lock is taken at the newest version in the checkout.

<!-- translation-source-sha256: c224883b3bf400bd30d38a47add33ecae2cf7bb9920f196a63228d82f69a2d79 # App Index -->

<!-- translation-source-sha256: 8f26bce9d2a0767dc11a2dcd8d0da7bd3287e77b9a918d9127c3944e15a83ada ## Directory Layout -->

<!-- translation-source-sha256: a671053486a433d921759787425081d5fb28ce664c78344da95c4529fcecd026 ## index.json -->

<!-- translation-source-sha256: cd628890cc374e7805bb61a0fb0f91074e4717afa2a430199e6d0c00b87e592c ## Index Bundle -->

<!-- translation-source-sha256: 19f0fd9c29a64ca9bdfa52a985fc9011586135e28841986bc7bd61b75d3ec860 ## Building and Verifying -->

<!-- translation-source-sha256: be7db17771d15d8b05f5419ecdd33c883a0b62849f96cb6397fc1a6e2dd37f34 ## The Embedded Snapshot and apps.lock -->

<!-- translation-localized-code-block: 4a5f85fd65df4aceabbf405fef52f63cc1bdf47d28fe7499658d06052c32ba6c d89e2d7bd68fc09973bea00fa022ca8bed9f1178537e5c100a74fc2ddb8eab5c -->

<!-- translation-localized-code-block: 845d8638c82546ccadd4c6d97c2da800ac264e16e5b635667f11a2463f8e436b d277ae5ff2a836043acab30468088cc4d87ece73636df4039d1bcee40805bff6 -->

<!-- translation-localized-code-block: 79e4436583d91716f4941f373dde618f15c2525c39e40ba79e7eecb3b554f654 09486c73dee33f1e211f813ccdf43482b23697cd139de089a80238855109aa05 -->
