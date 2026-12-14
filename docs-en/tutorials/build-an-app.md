# Build and Package Your First App

**Use case**: you have a tool (a script, a web service, a test program) and want to make it a GPUWorks app: open its page in the console and run its job on idle GPUs.

**Prerequisites**: you can write a Dockerfile and a compose file and have written a little web backend; you can sign in to a GPUWorks console with at least one node that uses the Docker runtime.

**Goal**: build the example app `hello` from scratch, run it locally with `docker compose`, then lint, import and open it and run its job on the platform, and know which parts are plain compose and which the platform adds.

The finished app is in the first-party apps repository (gpuworks-app-references) at `examples/hello`: a `main.go` that uses only the Go standard library, a `Dockerfile` and a `compose.yaml`. Each step below builds part of it in your own directory; at the end, compare with the one there. The example's tests run in the apps repository and check that the snippets this tutorial quotes are its files.

## Before You Begin

| You need | Notes |
|---|---|
| Docker and Compose v2 | `docker compose version` runs; the build happens in a container, so Go is not needed on your machine |
| The `gpuworks` command | The server binary from the release package; only its `gpuworks app lint` is used, which needs no server |
| A GPUWorks console | An administrator account; at least one online node whose agent uses the Docker runtime (apps do not run on the host-process runtime) |
| One idle GPU | For running the job on the platform in step 6; running the job locally needs no GPU |
| A platform token (optional) | To use the API instead of the console, create a read-write token on the console's API Tokens page and put it in the environment variable `GPUWORKS_TOKEN` |

Below, `https://gpuworks.example.com` stands for your console's address; use your own.

## What an App Is

An app is a directory: a standard compose file plus the images it uses. Without the platform, `docker compose up` runs it like any compose project; installed on the platform, the platform reads the file's `x-gpuworks` extensions, opens a web entry for it, assigns data directories, runs its jobs on idle GPUs and lets it reach deployed models. Between the app and the platform there are only environment variables, mounted directories and HTTP; the app links none of the platform's code, like a mobile app on an operating system.

![An app is a compose file and images; the platform provides the web entry, data directories, GPUs for jobs, the model gateway and calls between apps; without the platform the same file runs with every platform variable at its default](../assets/app-anatomy-en.svg)

| | Plain compose | Added by the platform |
|---|---|---|
| File | `services`, `image`, `command`, `environment`, `volumes`, `profiles` | `x-gpuworks` at the top level and on services |
| Ports and network | `ports` publishes to your machine | Host network, ports assigned by the platform, `ports` ignored |
| Image | `build` builds it locally | Only `image` is pulled, `build` ignored |
| Data | `./data` | The app's and the instance's directories on a storage |
| GPU | Device stanzas (`deploy.resources...`) | The scheduler grants idle cards exclusively by `x-gpuworks.job.gpus`; device stanzas ignored |
| Who is calling | No identity | Every request carries a signed `X-GPUWorks-Identity` |

## Step 1: A Minimal Web App

Make a directory and copy the example's program and Dockerfile into it (clone the first-party apps repository gpuworks-app-references, or download these four files from its web page; you can also write them yourself by following the steps below):

```bash
mkdir hello && cd hello
cp <gpuworks-app-references checkout>/examples/hello/{main.go,platform.go,Dockerfile,.dockerignore} .
```

`main.go` and `platform.go` (the part that calls the platform API, see below) build one binary with two roles: `hello serve` is the web page, `hello job` is the job. It reads its settings only from environment variables, each with a default, so it runs with none set. The `Dockerfile` compiles it in the Go image and puts the static binary in an empty image:

```dockerfile
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY main.go platform.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hello main.go platform.go

FROM scratch
COPY --from=build /hello /hello
CMD ["/hello", "serve"]
```

Now write a minimal `compose.yaml`. Apart from the top-level `x-gpuworks` (format version `schema: 2` and the title and description in English and Chinese, which the platform's app list shows), it is plain compose:

```yaml
name: hello
x-gpuworks:
  schema: 2
  title:
    en: "Hello app"
    zh: "Hello 示例应用"
  description:
    en: "The example app of the app tutorial."
    zh: "应用教程的示例应用。"
services:
  web:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    command: ["/hello", "serve"]
    ports:
      - "8080:8080"
```

Build and start it:

```bash
docker compose build
docker compose up -d
curl -s http://127.0.0.1:8080/healthz
```

```text
 Image gpuworks/app-example-hello:0.2.0 Built
 Container hello-web-1 Started
ok
```

Open <http://127.0.0.1:8080/> in a browser: the page says `Signed in: nobody: not on the platform, so no identity to trust` and `No runs yet` — no platform yet, and no job yet. Stop it with `docker compose down`.

## Step 2: Make It Platform-Ready

On the platform the app's container runs in the node's host network with a port the platform assigns; the page may be served below a sub-path of the console; every request carries a signed identity header. The program learns these from four platform variables, which the compose file hands to the process. Change the `web` service to:

```yaml
  web:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    command: ["/hello", "serve"]
    environment:
      GPUWORKS_WEB_HOST: ${GPUWORKS_WEB_HOST:-0.0.0.0}
      GPUWORKS_WEB_PORT: ${GPUWORKS_WEB_PORT:-8080}
      GPUWORKS_BASE_PATH: ${GPUWORKS_BASE_PATH:-/}
      GPUWORKS_IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    ports:
      - "127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
```

- `x-gpuworks.web` says the service has a web page: the platform does an HTTP GET of `health_path` to tell whether it is up, and `base_path: true` says the page works below a sub-path (step 4).
- **Every platform variable needs a default** (`${GPUWORKS_WEB_PORT:-8080}`). The platform always substitutes its own value; without the platform compose uses the default, which is what lets the same file run with plain `docker compose up`. The defaults are also what you test with locally: listen on all addresses, port 8080, the root path, an empty identity secret.
- `ports` only publishes the port to your machine without the platform, and the platform ignores it; that is why it has exactly the form above, the same port variable with its default on both sides.

`gpuworks app lint` checks the format. It is the same check the platform runs on import and needs no server. Make two mistakes on purpose — the port variable without a default, and `ports` as a fixed port — and see what it says:

```bash
gpuworks app lint .
```

```text
compose.yaml:17:26: services.web.environment.GPUWORKS_WEB_PORT: APP_PLATFORM_DEFAULT_MISSING: ${GPUWORKS_WEB_PORT} needs a default, as in ${GPUWORKS_WEB_PORT:-...}, so plain `docker compose up` runs the file
compose.yaml:21:9: services.web.ports[0]: APP_PORTS_SHAPE: "8080:8080" is not the accepted form; on the platform the containers use the host network and ports is ignored, it only publishes the web port under plain compose: write exactly one entry "${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}", optionally prefixed with "127.0.0.1:"
compose.yaml: 2 problems
```

Each line is `file:line:column: YAML path: code: description`; all problems are listed at once, and the exit status is 1 when there are any. The codes are stable and the descriptions are only English fallback text; see [Problem Codes](../reference/app-format.md#问题码). Fixed as shown above:

```text
compose.yaml: app hello is valid (resident service: web; jobs: none)
note: services.web.build: accepted, ignored on the platform: the platform runs the published image; build is for `docker compose build` while developing
note: services.web.ports: accepted, ignored on the platform: the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose
```

The `note:` lines list the keys the platform ignores and why. `docker compose up -d` still works as before, with the same page as in step 1.

## Step 3: Install and Iterate

### Import

On the console's App center page, click Import app at the top right and pick `compose.yaml` or paste its text. When the file has problems nothing is installed, and the dialog lists each problem's location, description and code (descriptions in the console's language):

![The import dialog lists the file's two problems; nothing was installed](../assets/screenshots/en/app-tutorial-import-problems.png)

Importing through the API is the same thing; the body is the file's text and the permissions you grant it (at this point the file declares only `web.base_path`, which is `console_origin`):

```bash
jq -Rs '{compose: ., grants: ["console_origin"]}' compose.yaml \
  | curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
      -d @- https://gpuworks.example.com/api/v1/app-catalog \
  | jq -c '{name: .app.name, created, recreated, entry_mode: .app.entry_mode}'
```

```text
{"name":"hello","created":true,"recreated":0,"entry_mode":"path"}
```

With problems it returns 422 `APP_FILE_INVALID`, and `problems` match lint's output one for one (`path`, `line`, `column`, `code`).

### Permissions Decide the Entry

On import the platform lists the permissions the file declares, and you grant the risky ones one by one (see [Approving an app's permissions](../how-to/run-apps.md#批准应用的权限)). Of them `console_origin` is not granted by default, and it decides how the page opens (`entry_mode`):

| | Where the page is | `GPUWORKS_BASE_PATH` |
|---|---|---|
| Declares `web.base_path: true` and granted `console_origin` (`path`) | `/app/<instance name>/` on the console's own origin, with the console's sign-in session | `/app/<instance name>` |
| Any other app with a web page (`port`) | An entry port and an origin of its own per instance; the server must open a port pool in `apps_listen` | `/` |

A page on the console's origin can call the console's API as the signed-in administrator, so grant `console_origin` only to apps whose code has been reviewed. Your own app under development can have it; an app you got from someone else starts without it and still opens on a port of its own. See [Opening an instance's web page](../how-to/run-apps.md#打开实例的网页).

### Create an Instance and Open It

Click Create instance on the app's card: leave the name empty to use the app's name, and let the platform choose the node. Once the instance runs, click Open on the app's card (or the instance's name under My apps): the page is embedded in the console at `/app/hello/` and this time says `Signed in: admin (admin)` — the platform forwards requests with your identity. Through the API:

```bash
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
  -d '{"app":"hello"}' https://gpuworks.example.com/api/v1/app-instances \
  | jq -c '{id, name, state, entry_path}'
```

```text
{"id":"app-abae1cd2e387","name":"hello","state":"pending","entry_path":"/app/hello/"}
```

The instance's `state` goes `pending`, `pulling` (the node pulls the image), `starting`, `running`.

### Health Check: the Platform Probes the Port's Root

On the node, the platform does an HTTP GET of `http://127.0.0.1:<web port><health_path>`, **without the sub-path and without an identity header**; a status below 400 is healthy. An app that only answers at `/app/hello/healthz`, or answers requests without an identity with 401, never passes: the instance stays `starting`, its step is "waiting for the app to answer its health check", with what the probe saw last below it; after 10 minutes it fails with `APP_UNHEALTHY`, which keeps the last probe result:

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387 | jq -c '{state, step, code, probe}'
```

```text
{"state":"starting","step":"awaiting_health","code":"","probe":{"port":28200,"path":"/healthz","status":401,"error":"","hint":"identity"}}
{"state":"failed","step":"","code":"APP_UNHEALTHY","probe":{"port":28200,"path":"/healthz","status":401,"error":"","hint":"identity"}}
```

`status` is the HTTP status of the last answer; when there was none, `error` is the class of the connection error. `hint` is the platform's reading of it, which the console puts into words: 401 or 403 means the health path asks for an identity (`identity`), 404 that it is only answered below the sub-path (`base_path`), and `connection_refused` that nothing listens on the web port — the app listens on a port or address other than `GPUWORKS_WEB_HOST:GPUWORKS_WEB_PORT` (`listen`).

So `main.go` answers the health check both at the port's root and below the sub-path, before it checks any identity:

```go
		// The platform probes health_path at the root of the port, not below
		// the base path, and without an identity: answer it in both places.
		if r.URL.Path == "/healthz" || r.URL.Path == prefix+"/healthz" {
			fmt.Fprintln(w, "ok")
			return
		}
```

The app's own log is on the Logs tab of the instance's details (`GET /api/v1/app-instances/<ID>/logs`). After a failure the container stays on the node, and its log readable, until the node tries again after a backoff, or you restart or delete the instance.

### When You Change the Code

The development loop is: change the code → build the image → have the platform use the new image. When the platform replaces the container depends on what you changed:

| What changed | What to do | Result |
|---|---|---|
| The content of `compose.yaml`, or the permissions granted to it (`grants`) | Import it again; for permissions alone, Change permissions in the app's Details in the App center also works | Every instance gets a new generation (`generation` plus one) and the node recreates its container from the new content; `recreated` in the response is the number of instances renewed |
| Only the image, same tag | Importing the same file again does **nothing**: the response carries `notice` (`APP_IMPORT_UNCHANGED`), and the import dialog says nothing was replaced or restarted and offers Restart 1 instance (the number is how many instances a restart recreates); or click Restart on the instance | A restart is a new generation, and the node recreates the container from the local image the tag names now; a node that already has the tag does not pull it again |
| The image's tag | Change `image` and import again | The node pulls the new tag |
| A newly declared `web`, `gateway` or `calls` | Import it again | In the import's own transaction the platform gives the existing instances the ports they need; `recreated_instances` says what each got |
| A newly declared `x-gpuworks.data` | Import it again | When instances were created without a storage, the import is refused with 409 `APP_INSTANCES_LACK_STORAGE`, listing them: delete them and create them again with a storage, or keep the earlier declaration |

On a single node, `docker compose build` on that node followed by Restart is fastest: the node finds the tag locally and does not pull. With several nodes, other nodes may keep an old image under the same tag and will not pull it again, so change the tag before others use it (see [Packaging and Shipping](#打包与发布)). This is what this tutorial did after fixing the health check:

```bash
docker compose build
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387/restart >/dev/null
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387 | jq -c '{state, generation}'
```

```text
{"state":"running","generation":2}
```

### Where States, Logs and Failure Codes Show

- My apps lists each instance's state, with the description of its failure code when it failed; the Settings tab of the instance's page has the web entry, data directories, ports on the node and the generation.
- A failed instance's `code` is a stable code: `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_PORT_IN_USE`, `APP_START_FAILED`, `APP_UNHEALTHY`, `APP_SPEC_UNRESOLVED`; see [Instance states](../how-to/run-apps.md#实例的状态).
- The resident service's standard output is the container log: the Logs tab of the instance's details, or `GET /api/v1/app-instances/<ID>/logs` (SSE). Job run logs are in the job run's details (step 6).

## Step 4: Serve Below a Base Path and Know the User

### The Base Path

An app granted `console_origin` (entry mode `path`) opens at `/app/<instance name>/`, and the platform **forwards the path as it is, prefix included**: when the browser asks for `/app/hello/api/runs`, the app receives `/app/hello/api/runs`. The app reads the prefix from `GPUWORKS_BASE_PATH` (no trailing `/`; `/` without the platform or with entry mode `port`). The example strips it before routing and uses only relative links in its pages (`run?id=...`, `./`), so the same routes are right in both cases:

```go
	prefix := strings.TrimSuffix(base, "/")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, readRuns()) })
```

```go
	strip := http.StripPrefix(prefix, mux)
```

`StripPrefix` answers paths outside the prefix with 404; the platform redirects `/app/hello` (no trailing `/`) to `/app/hello/`. When the console embeds the page it adds `?lang=zh` or `?lang=en` to the address, which the app can use to pick a language.

### The Identity Header

Every request the platform forwards to the app carries `X-GPUWorks-Identity`; a header of that name sent by the browser is replaced. Its value is `<payload>.<signature>`:

```text
payload   = base64url(JSON), no padding
signature = base64url(HMAC-SHA256(key = GPUWORKS_IDENTITY_SECRET as a string, message = <payload> as ASCII)), no padding
```

In the JSON, `usr` and `role` are the signed-in account; with `sub` set to `app`, another app is calling (`app` and `ins_from` are its app and instance name); `exp` is the expiry (60 seconds after issue). Check three things: compare the signature in constant time, refuse a `sub` you do not know, refuse when now is not before `exp`. The full field table and the compatibility rules are in [Identity Header](../reference/app-format.md#身份头). The example's verifier:

```go
// verify checks a header value: base64url(JSON) "." base64url(HMAC-SHA256
// keyed with the secret string, over the first part), both unpadded.
func verify(header, secret string, now time.Time) (identity, error) {
	var id identity
	if secret == "" {
		return id, errors.New("no identity secret: not running on the platform")
	}
	payload, sig, _ := strings.Cut(header, ".")
	got, err := base64.RawURLEncoding.DecodeString(sig)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return id, errors.New("missing or invalid identity header")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &id) != nil || (id.Sub != "" && id.Sub != "app") {
		return id, errors.New("invalid identity payload")
	}
	if now.Unix() >= id.Expires {
		return id, errors.New("identity header has expired")
	}
	return id, nil
}
```

Any language can do the same: HMAC-SHA256, unpadded base64url, JSON. The platform repository's `internal/server/appentry/testdata/identity_golden.json` holds a fixed secret, payloads and header values (a copy with a checked checksum is in the apps repository's `sdk/go/runkit/testdata/`); the platform's signer and the first-party apps' verifiers are tested against it, and yours should be too — the example's `main_test.go` does so.

### When the Secret Is Empty

An empty `GPUWORKS_IDENTITY_SECRET` means the app is not running on the platform (`docker compose up`): there is no trustworthy identity, so **trust no identity header** — anyone can forge one. The example then checks no identity and the page says `nobody`; on the platform (secret set), every request other than the health check without a valid identity header gets 401, which keeps out processes on the node that go to the web port directly instead of through the entry.

You can try both cases locally: give compose a prefix and a random secret, and sign a header yourself:

```bash
export GPUWORKS_BASE_PATH=/app/hello GPUWORKS_IDENTITY_SECRET=$(openssl rand -hex 32)
docker compose up -d
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/app/hello/healthz
curl -s -w '%{http_code}\n' http://127.0.0.1:8080/app/hello/
PAYLOAD=$(printf '{"uid":1,"usr":"dev","role":"admin","ins":"hello","exp":%d}' $(( $(date +%s) + 60 )) | basenc --base64url | tr -d '=\n')
SIG=$(printf %s "$PAYLOAD" | openssl dgst -sha256 -hmac "$GPUWORKS_IDENTITY_SECRET" -binary | basenc --base64url | tr -d '=\n')
curl -s -H "X-GPUWorks-Identity: $PAYLOAD.$SIG" http://127.0.0.1:8080/app/hello/ | grep Signed
docker compose down; unset GPUWORKS_BASE_PATH GPUWORKS_IDENTITY_SECRET
```

```text
200
missing or invalid identity header
401
<p>Signed in: <b>dev (admin)</b></p>
```

## Step 5: Keep Data

The job's results must be written down and the page must read them. The platform provides the data directories; bind one of two platform variables in `volumes`:

| Variable | What it is | Without the platform |
|---|---|---|
| `GPUWORKS_APP_DATA` | The directory all instances of the app share: `.gpuworks/apps/<app name>/` under the storage's root | The default you write, such as `./data` |
| `GPUWORKS_INSTANCE_DATA` | Each instance's own directory: `<instance ID>/` under the one above | The same |

The example keeps the job's results in the instance directory, mounted read-only for the page and read-write for the job. Add to `web`:

```yaml
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data:ro
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
      volume_labels:
        /data:
          en: "Job results (read-only)"
          zh: "任务结果（只读）"
```

and say in the top-level `x-gpuworks` what kind of storage the data goes on:

```yaml
  data:
    prefer: shared
    allow_local: true
```

- `prefer: shared` prefers a shared storage (`nfs`, `nfs_cache`, `shared_dir`), so jobs can run on any node that reaches it; `allow_local: true` also accepts a local storage, at the cost of pinning the instance and its jobs to that node.
- A bind source can only be one of these two variables (optionally followed by `/sub-path`), never a host path; `:ro` is read-only. The node creates the directories before it starts the container (mode 0775), so a fresh storage needs no manual setup. Deleting an instance does not delete its data.
- `volume_labels` is the description next to each directory in the console's instance details.

Creating an instance now **requires a storage**: the console's create dialog gains Storage, and the API needs `storage_id`; without it:

```text
{"code":"APP_STORAGE_UNAVAILABLE","error":"storage 0 cannot hold app hello's data (required)","params":{"app":"hello","reason":"required","storage":0}}
```

**Adding data directories to an app that already has instances**: those instances were created without a storage, and the platform cannot choose one for them, so the re-import is refused, installs nothing, and lists the instances that lack a storage:

```text
{"code":"APP_INSTANCES_LACK_STORAGE","error":"app hello now keeps data, but instance hello was created without a storage: delete and recreate it with a storage, or keep the earlier declaration","instances":[{"id":"app-abae1cd2e387","name":"hello","lacks":["storage"]}],"params":{"app":"hello","count":1,"instances":"hello"}}
```

Delete them, import again, then create them again with a storage; or leave `data` out for now. The other way round, adding `gateway`, `calls` or a web interface later needs nothing from you: the import gives the existing instances the ports they need.

Two instances of the same app each have their own instance directory: on a new instance `hello-2`, `GET /api/runs` is `[]` and does not show `hello`'s results; put what all instances should share (a downloaded dataset, say) in `GPUWORKS_APP_DATA`.

## Step 6: Add a Job

A job is a service that runs to completion, and its result is its exit code. Add to `compose.yaml`:

```yaml
  greet:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    profiles: [job]
    command: ["/hello", "job"]
    environment:
      GREETING: ${GREETING:-hello}
      DURATION: ${DURATION:-10}
      FAIL: ${FAIL:-false}
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data
    x-gpuworks:
      job:
        title:
          en: "Greet"
          zh: "问候"
        description:
          en: "Print GREETING once a second for DURATION seconds and write the result to runs/<id>.json; FAIL=true makes the run fail."
          zh: "每秒打印一次 GREETING，持续 DURATION 秒，结果写进 runs/<id>.json；FAIL=true 让这次执行失败。"
        gpus:
          min: 1
        params:
          - name: GREETING
            type: string
            default: hello
            title:
              en: "Greeting"
              zh: "问候语"
          - name: DURATION
            type: int
            default: 10
            min: 1
            max: 3600
            title:
              en: "Duration (seconds)"
              zh: "时长（秒）"
          - name: FAIL
            type: bool
            default: false
            title:
              en: "Fail on purpose"
              zh: "故意失败"
```

- **`profiles` and `x-gpuworks.job` together mark a job.** `profiles` keeps `docker compose up` from starting it; `x-gpuworks.job` tells the platform what it needs.
- **Parameters are typed environment variables.** The platform builds its form from the declarations, checks the values (type, range, options) and hands them to the container as environment variables of the same name; reference each parameter in `environment` with the same default it declares, so a run without the platform and a run on the platform with the defaults behave the same.
- **The exit code is the verdict.** The example uses 0 passed, 1 failed (`FAIL=true`), 2 bad parameters, 143 canceled; the platform only tells 0 from non-zero (`APP_JOB_EXITED`, with `exit_code`).
- **SIGTERM is cancel.** To cancel a job run, the platform sends SIGTERM to the container's process 1, then SIGKILL after the grace period (`x-gpuworks.job.cancel_grace_seconds`, 1–3600, 30 seconds by default). The example records the run as `canceled` and exits; a long job (training) should save a checkpoint within the grace period, and if it needs longer, write a longer grace period. A process 1 that does not handle SIGTERM can only wait for SIGKILL.
- **Results go to the data directory, and the page shows them.** The platform keeps only the exit code and the log. The example writes `runs/<job run ID>.json` (the ID comes from `GPUWORKS_JOB_RUN_ID`, which the platform injects; without the platform a timestamp is used), writing a temporary file and renaming it so the page never reads half a file.

Lint catches a parameter that does not match its references. For example, with `DURATION`'s default written as 5 and `FAIL` as a literal:

```bash
gpuworks app lint .
```

```text
compose.yaml:59:17: services.greet.environment.DURATION: APP_PARAM_DEFAULT_DIFFERS: ${DURATION} defaults to "5" here but the parameter declares "10"; plain compose and the platform would run with different values
compose.yaml:88:13: services.greet.x-gpuworks.job.params[2]: APP_PARAM_UNREFERENCED: parameter FAIL is never used; reference ${FAIL} in the environment, command or entrypoint
compose.yaml: 2 problems
```

### Run It Locally

```bash
docker compose run --rm greet; echo "exit=$?"
```

```text
run local-20261202T052758Z: 0 GPU device(s) visible []
hello, step 1/10
...
hello, step 10/10
run local-20261202T052758Z: passed
exit=0
```

Parameters are environment variables, and compose substitutes what you set in the shell:

```bash
GREETING=bonjour DURATION=3 FAIL=true docker compose run --rm greet; echo "exit=$?"
DURATION=0 docker compose run --rm greet; echo "exit=$?"
```

```text
run local-20261202T052815Z: 0 GPU device(s) visible []
bonjour, step 1/3
bonjour, step 2/3
bonjour, step 3/3
run local-20261202T052815Z: failed
exit=1
DURATION must be an integer from 1 to 3600
exit=2
```

Cancel is SIGTERM, which is what `docker stop` sends:

```bash
docker compose run -d --name hello-cancel-demo -e DURATION=600 greet
docker stop hello-cancel-demo
docker logs hello-cancel-demo
docker inspect -f '{{.State.ExitCode}}' hello-cancel-demo
docker rm hello-cancel-demo
```

```text
run local-20261202T052828Z: 0 GPU device(s) visible []
hello, step 1/600
hello, step 2/600
hello, step 3/600
run local-20261202T052828Z: canceled
143
```

Run `docker compose up -d` and open <http://127.0.0.1:8080/> again: all three runs are listed on the page. The results are in `./data/runs/`, written by the container as root; clean them up with `docker run --rm -v "$PWD:/app" busybox rm -rf /app/data`.

### GPUs: Device Stanzas and the Platform's Grant

This job does no GPU work and runs to the end on a machine without a GPU; it only records the NVIDIA device files the container can see. To give it your machine's GPUs locally, write an override file only compose uses, `compose.gpu.yaml` (needs the NVIDIA Container Toolkit):

```yaml
services:
  greet:
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              count: all
              capabilities: [gpu]
```

```bash
docker compose -f compose.yaml -f compose.gpu.yaml run --rm greet
```

The platform reads only `compose.yaml`, so this file never reaches it. A device stanza can also sit on the job in `compose.yaml`, and the platform ignores it there too (lint prints a `note:`); but then `docker compose run` fails on a machine without a GPU:

```text
Error response from daemon: could not select device driver "nvidia" with capabilities: [[gpu]]
```

On the platform, GPUs come only from `x-gpuworks.job.gpus`: `min: 1` means at least one card, and the platform grants the chosen **idle** cards to the run **exclusively** — cards of that node that can take work and that no instance or other job run holds — and releases them as soon as the run ends; the card visibility variables (such as `CUDA_VISIBLE_DEVICES`) are set by the platform for the vendor. `min: 0` makes the cards optional: the form still lists the idle cards, a run with none picked uses the CPU only and can run on a node without a GPU, and cards picked are held exclusively as usual. If none of your nodes has a GPU, change `min` to `0` and import again to finish this step on the platform.

### Run It on the Platform

Import the updated file again (the instance gets a new generation; if the instance was created before step 5, recreate it as step 5 says). On the instance's Jobs tab, click Run next to Greet: the form is built entirely from the options the platform gives — parameters by type with their titles, defaults and ranges; the nodes that can reach the instance's data; the idle GPUs of the chosen node.

![The form for running Greet: parameters, node and idle GPUs](../assets/screenshots/en/app-tutorial-job-form.png)

Through the API it is two steps: ask where it can run, then start it:

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  "https://gpuworks.example.com/api/v1/app-instances/app-d57fd49eb2a2/job-options?job=greet" \
  | jq -c '.nodes[] | {node_name, eligible, reason, cards: [.cards[].index]}'
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
  -d '{"job":"greet","params":{"GREETING":"bonjour","DURATION":"3","FAIL":"true"},"gpu_indexes":[1]}' \
  https://gpuworks.example.com/api/v1/app-instances/app-d57fd49eb2a2/job-runs | jq -c '{id, state, params, gpu_indexes}'
```

```text
{"node_name":"gpu-node-1","eligible":true,"reason":"","cards":[0,1]}
{"id":"jobrun-e27bd88255c8","state":"pending","params":{"DURATION":"3","FAIL":"true","GREETING":"bonjour"},"gpu_indexes":[1]}
```

Parameter values are always strings; a value that does not match its declaration is refused when the run is started, and nothing runs:

```text
{"code":"APP_JOB_PARAMS_INVALID","error":"the job's parameters have 1 problems","params":{"count":1},"problems":[{"path":"params.DURATION","line":0,"column":0,"code":"APP_PARAM_VALUE_RANGE","params":{"max":"3600","min":"1","param":"DURATION","value":"0"},"message":"DURATION = 0 is outside [1, 3600]"}]}
```

The lower part of the Jobs tab lists the instance's job runs; click an ID for its details: state, failure code, exit code, the parameters as given, the image and the live log. The run with `FAIL=true` failed with `APP_JOB_EXITED`:

![Job run details: exit code 1, APP_JOB_EXITED, the parameters as given and the log](../assets/screenshots/en/app-tutorial-job-run.png)

The same information through the API:

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8 | jq -c '{state, exit_code, failure}'
curl -sN -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8/logs
```

```text
{"state":"failed","exit_code":1,"failure":{"code":"APP_JOB_EXITED","params":{"exit_code":"1"},"message":"the job exited with code 1"}}
data: run jobrun-e27bd88255c8: 0 GPU device(s) visible []

data: bonjour, step 1/3

data: bonjour, step 2/3

data: bonjour, step 3/3

data: run jobrun-e27bd88255c8: failed
```

A job run canceled while running (`POST /api/v1/app-job-runs/<ID>/cancel`) ends `canceled` with `exit_code` 143. Back on the app's page, every run is in the list — the app writes its results and shows them itself:

![The app's page lists the results of the job runs and who is signed in](../assets/screenshots/en/app-tutorial-app-page.png)

**What changes on a real GPU node.** The GPUs column above is 0: the node used for the screenshots had no real GPU device to inject. On an NVIDIA node with the NVIDIA Container Toolkit, the platform injects the chosen card into the container, the job's first line lists the `/dev/nvidia<N>` it can see, and the GPUs column is the number of cards granted; while the run lasts the card takes no inference placement, and it is released as soon as the run ends.

**Opening the results of one run.** The example's resident service has a page `run` that takes a parameter `id` (step 9); the job ends with:

```yaml
        result_page: run
```

and the platform fills that parameter with the run's ID (`GPUWORKS_JOB_RUN_ID` inside the job, which also names the result file): the job run carries `result_url`, and Open results in the job run's details opens `/apps/open/hello/run?id=<job run ID>` directly; without it, it opens the instance's home page. The page must take exactly one required `string` parameter, or lint reports `APP_JOB_RESULT_PAGE_PARAMS`; a name that is not a declared page is `APP_JOB_RESULT_PAGE_UNKNOWN`.

## Step 7: Write a Result File

The results on the app's page are the app's own; the platform also takes a small structured result, shown beside the job run and gathered by card on the node page. Before it exits the job writes it to `$GPUWORKS_RESULT_FILE`: the platform binds a directory of each run's own into the container, and the variable is the path of `result.json` in it; without the platform it is empty and nothing is written. The example's job writes one as it ends:

```go
func writeResultFile(getenv func(string) string, r result, passed bool) {
	path := getenv("GPUWORKS_RESULT_FILE")
	if path == "" {
		return
	}
```

It holds a verdict, one figure worth showing and checks (the full format: [Result file](../reference/app-format.md#结果文件)). A few rules: **the exit code still decides success**, the file only explains; write the file whole (a temporary file, then a rename); write cards by their host index: the container's card i is item i of `$GPUWORKS_GPU_INDEXES`, so the app reports the card numbers the console shows. A file that does not pass is not taken, the run still ends by its exit code, and its details gain an `APP_JOB_RESULT_INVALID` saying what was wrong.

Import again, run "Greet" once, and the job run's details carry a `result`:

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8 | jq -c '.result'
```

```text
{"verdict":"pass","consistent":true,"headline":{"label":{"en":"Greetings","zh":"问候次数"},"value":3,"unit":""},"checks":[{"id":"greet","status":"pass","entity":{"kind":"node","gpu_index":null},"code":"","params":{},"metrics":[{"name":"steps","value":3,"unit":""}],"title":{"en":"","zh":""}}]}
```

### Reporting Progress

A job that runs for a long time can tell the platform how far it has got: write `{"schema":1,"step":120,"total":1000,"eta_seconds":340,"message":{"en":"Epoch 2 of 8"},"metrics":[{"name":"loss","value":1.23}]}` whole into `$GPUWORKS_PROGRESS_FILE` (a temporary file renamed over it again, at most 4 KiB). The node reads the file when it changed, and the platform keeps only the latest one, shown in the run's `progress_detail` (the full format is in [Progress File](../reference/app-format.md#进度文件)). Without the platform the variable is empty and there is nothing to do:

```go
func writeProgress(getenv func(string) string, step, total int) {
	path := getenv("GPUWORKS_PROGRESS_FILE")
	if path == "" {
		return
	}
	raw, _ := json.Marshal(map[string]any{"schema": 1, "step": step, "total": total})
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}
```

## Step 8: Start Your Own Job Runs from the Resident Service

One user action is often more than one job: a suite of acceptance tests, a few parameter sets run together. That orchestration stays in the app, and the platform gives the resident service an interface to start job runs of **its own instance**. The resident service's `environment` references two platform variables, and the end of its `x-gpuworks` declares that it uses the platform API:

```yaml
      GPUWORKS_PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      GPUWORKS_PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
```

```yaml
          zh: "任务结果（只读）"
      platform: [jobs]
```

On import the administrator grants `platform.jobs` (it can run jobs on idle cards by itself). The example's page gains a button "Run 3 greetings as a group": it starts three "Greet" runs through the platform API in one run group, each on an idle card the platform picks, forwarding the identity of whoever pressed it:

```go
		req.Header.Set("Authorization", "Bearer "+p.token)
		req.Header.Set("Content-Type", "application/json")
		if identity != "" {
			req.Header.Set("X-GPUWorks-On-Behalf-Of", identity)
		}
```

The body is the console's start request plus `group` and the card rule `{"rule": "count", "count": 1}`. The platform records these runs as `created_via: "app"`, with `created_by` the user who pressed the button; the console's job run list shows them like any other, filters by group and cancels a whole group. With too few cards the third answers 409 `APP_JOB_CARDS_SHORT` and the page shows it: by default the platform does not queue, and when to retry is the app's call; to have the platform wait for cards, add `wait: {"timeout_seconds": N}` to the request, and a run short of cards is stored as `waiting` and sent to its node once cards are free (see [Waiting for Cards](../reference/app-format.md#等卡)). The whole interface (listing nodes, reading a group, cancelling, a log tail): [Platform API](../reference/app-format.md#平台-api).

## Step 9: Optional Capabilities

Each part below adds to `compose.yaml` and passes `gpuworks app lint`; the example app itself uses only the API and page.

### Calling Deployed Models

With `gateway: true` on the resident service, the platform gives it a model gateway address and a key of the instance's own:

```yaml
  web:
    environment:
      GPUWORKS_GATEWAY_URL: ${GPUWORKS_GATEWAY_URL:-}
      GPUWORKS_GATEWAY_KEY: ${GPUWORKS_GATEWAY_KEY:-}
    x-gpuworks:
      gateway: true
```

The gateway is OpenAI-compatible (`$GPUWORKS_GATEWAY_URL` ends in `/v1`), and the platform also injects `OPENAI_BASE_URL` and `OPENAI_API_KEY`, so OpenAI SDKs work without code changes; usage is attributed to `app:<instance name>`. Without the platform both variables are empty, and the app should turn off its model features or let the user enter an address of their own. A job may write `gateway: true` too (and `calls`, `platform`): each of its runs gets an endpoint and a key of its own, which stop working when the run ends, and usage is recorded under the instance's name as well (see [A job's node-local endpoint](../reference/app-format.md#任务的节点本地端点)).

### Models as Input

A job such as training or evaluation that needs a model declares a parameter with `type: model`, and the form can pick a model on the platform; the platform mounts its directory read-only at `/gpuworks/models/<parameter name>`, and the path is in `<parameter name>_PATH`:

```yaml
    command: ["train", "--base", "${BASE_PATH:-./models/base}"]
    x-gpuworks:
      job:
        params:
          - name: BASE
            type: model
            required: true
            title: {en: "Base model", zh: "基础模型"}
```

Without the platform `${BASE_PATH:-./models/base}` takes its default, a directory on your machine. The platform does not download models for a job: the files of the model must already be on the node it runs on. To hand the output of the training back to the platform, declare `platform: [models]` and register the output directory as a model through the platform API (see [Registering a model](../reference/app-format.md#登记模型)).

### Multi-Node Jobs and shm_size

A job declares how many nodes it can span; the platform runs one copy (a rank) on each node and sets the rank variables. Rank variables need defaults too, with `NNODES` defaulting to `1` and `NODE_RANK` to `0`, so `docker compose run` without the platform is a single-node run:

```yaml
  train:
    image: example/trainer:1.0
    profiles: [job]
    command: ["torchrun", "--nnodes=${NNODES:-1}", "--node-rank=${NODE_RANK:-0}", "--master-addr=${MASTER_ADDR:-127.0.0.1}", "--master-port=${MASTER_PORT:-29500}", "--nproc-per-node=gpu", "train.py"]
    shm_size: 8g
    x-gpuworks:
      job:
        title:
          en: "Train"
          zh: "训练"
        network: host
        nodes:
          min: 1
          max: 8
```

`nodes.max` above 1 requires `network: host`. The platform chooses the network between ranks by the rules of multi-node inference and sets `NCCL_SOCKET_IFNAME` and related variables; if any rank fails, the others are canceled and the whole run fails. `shm_size` sets the container's `/dev/shm` (Docker's default is only 64 MiB, which breaks NCCL's shared-memory transport) and works on resident services and jobs; `ipc: host` is not accepted. See [Multi-Node Jobs](../reference/app-format.md#多节点任务).

### Offering an API and Pages to Other Apps

The example's resident service declares an API and a page that opens with parameters:

```yaml
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
        pages:
          - key: run
            path: /run
            title:
              en: "Greeting run"
              zh: "问候运行"
            params:
              - name: id
                type: string
                required: true
      api:
        - name: runs
          path: /api/runs
          methods: [GET, HEAD]
          title:
            en: "Greeting runs"
            zh: "问候运行记录"
```

Only requests below a declared path and with an accepted method reach the app through the platform; `/api/runs` covers `/api/runs` and `/api/runs/<id>`. Administrators and tools can call it through the main API, and the app sees that account's identity:

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/apps/hello/api/runs | jq -c '.[] | {id, greeting, status}'
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" https://gpuworks.example.com/api/v1/apps/hello/
```

```text
{"id":"jobrun-606ba5a4fef7","greeting":"hello","status":"canceled"}
{"id":"jobrun-e27bd88255c8","greeting":"bonjour","status":"failed"}
{"id":"jobrun-441530be9458","greeting":"hi from the console","status":"passed"}
{"id":"jobrun-0ded95ccc3b3","greeting":"hello","status":"passed"}
{"code":"APP_CALL_API_NOT_OFFERED","error":"instance hello offers no API covering /","params":{"name":"hello","path":"/"}}
```

The page `run` opens in the console as `/apps/open/hello/run?id=jobrun-e27bd88255c8`; the platform checks the parameters against the declaration first (a missing `id` is `APP_PARAM_REQUIRED`). The format is in [api](../reference/app-format.md#api) and [web.pages](../reference/app-format.md#webpages).

### Calling Another App

The caller's resident service declares `calls: true` and gets a call address and token; this minimal caller can be tried with the busybox image:

```yaml
name: hello-client
x-gpuworks:
  schema: 2
  title:
    en: "Hello client"
    zh: "Hello 调用方"
  description:
    en: "Calls the API of a hello instance through the platform."
    zh: "经平台调用 hello 实例的 API。"
services:
  web:
    image: busybox:1.36
    command: ["sleep", "infinity"]
    environment:
      GPUWORKS_APPS_URL: ${GPUWORKS_APPS_URL:-}
      GPUWORKS_APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
```

After importing it and creating an instance, inside its container (`docker exec gwapp-<instance ID> sh` on the node):

```bash
wget -q -O- --header "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/hello/api/runs"
```

```text
[{"id":"jobrun-a85f9930583f","greeting":"你好","seconds":20,"done":20,"status":"passed",...}]
```

The identity header `hello` receives has `sub` `app` and `app` `hello-client`. **Tolerate the other app being absent**: the instance you call is named by an administrator and may not exist yet or may have been deleted (404 `APP_INSTANCE_NAME_UNKNOWN`), may not be running (503 `APP_CALL_NOT_RUNNING`), or may be a different version without that API (404 `APP_CALL_API_NOT_OFFERED`); an empty `GPUWORKS_APPS_URL` means there is no platform. In these cases the app should degrade the feature rather than fail or retry over and over; decide by the `code` in the response, and make the target instance name a setting. The full table of codes is in [Calling another app](../how-to/run-apps.md#调用另一个应用).

## Packaging and Shipping

**What an app directory holds.** One `compose.yaml` (the only file the platform reads), the `Dockerfile` and sources that build the image, and optionally a `README` and override files for compose only. The platform builds no images and reads no other file in the directory.

**Images.**

- `image` is a literal reference the nodes must be able to pull: put it in a registry the nodes can reach (a public registry or your own), and in offline environments configure a source in the pull settings. When it cannot be pulled, the instance or job run fails with `APP_IMAGE_PULL_FAILED`. The top-level `x-gpuworks.image_sources` can list copies of the images in other registries; each address is used only for the image with the same repository path and tag (see [Further pull addresses of the images](../reference/app-format.md#镜像的其他拉取地址)), so when an image's tag changes its addresses change with it.
- Use immutable version tags (`0.1.0`, `0.1.1`), a new one for every build, not `latest`, and never overwrite a tag you have shipped: a node that already has a tag uses its local copy and does not pull again, so other nodes keep running the old image.
- The resident service and the jobs can share one image (the example does) and tell their roles apart by `command`.

**Versions.** Write `version: "0.2.0"` (a quoted semantic version) in the top-level `x-gpuworks`, and `requires: {platform: ">=26.12"}` when you use a newer platform capability; write `data.downgrade: refused` when the app's data cannot be read back after a version change. An app is installed by its `name`, and importing a file of the same name moves it to another version: when the content changed, instances get a new generation and their containers are recreated; the platform keeps the earlier versions, so you can roll back; job runs not yet started start with the version they were created with, while those already running are not affected. Shipping a new version = push the image under a new tag + change `image` + change `version` + import again. See [Version Upgrades and Rollbacks](../how-to/run-apps.md#版本升级与回滚).

**Publishing to an app index.** For other platforms to install and upgrade your app from a repository, build an [app index](../reference/app-index.md) with `gpuworks app index build <directory> --out index --base <the previously published index>` (every version must have `version`, and a published version never changes its content), put the `index` directory on any static HTTP server, and a platform administrator adds the address of its `index.json` under "App repositories"; an offline site uploads the bundle `--bundle` writes. An optional `release.json` in the app directory holds the release notes of this version.

**Pre-flight checklist.**

- [ ] `gpuworks app lint .` reports no problem, `docker compose config` parses the file, and `x-gpuworks.version` has changed
- [ ] Without the platform: the page opens with `docker compose up`, and `docker compose run --rm <job>` finishes with the default parameters and the expected exit code
- [ ] The health path answers 2xx at the port's root without an identity
- [ ] With `GPUWORKS_BASE_PATH=/app/<name>`, pages, assets and APIs are all below the prefix, and links are relative
- [ ] With a secret set, requests without a valid identity header are refused; with an empty secret no identity header is trusted
- [ ] Jobs handle SIGTERM, save a checkpoint and exit within the grace period (30 seconds by default)
- [ ] Results are written to the data directory (as whole files) and the page shows them
- [ ] The image is pushed to a registry the nodes can pull from, under a new tag
- [ ] Features that call other apps or models degrade when the other side is absent or the variables are empty

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| Lint or import reports `APP_PLATFORM_DEFAULT_MISSING` | A platform variable has no default | Write `${GPUWORKS_WEB_PORT:-8080}` |
| `APP_PORTS_SHAPE`, `APP_PORTS_WITHOUT_WEB` | `ports` is a fixed port, or the service has no `x-gpuworks.web` | Write only `"127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"`, and declare `web` |
| `APP_PARAM_DEFAULT_DIFFERS`, `APP_PARAM_REFERENCE_NO_DEFAULT`, `APP_PARAM_UNREFERENCED` | A job parameter's declaration and references do not match | Reference it as `${NAME:-declared default}`, and reference every parameter |
| `APP_PROFILES_WITHOUT_JOB`, `APP_JOB_WITHOUT_PROFILES` | Only one of a job's two marks is written | Write both `profiles` and `x-gpuworks.job` |
| `APP_RESIDENT_EXTRA` | A second service without `profiles` | An app has at most one resident service: make it a job, or split it into another app |
| `APP_DEVICES_ON_RESIDENT` | The resident service has a device stanza | Resident services get no GPU; make GPU work a job |
| `APP_KEY_UNSUPPORTED` | A compose key the platform does not accept (`depends_on`, `healthcheck`, `restart`, `networks`, `ipc` and others) | Replace it as [App Format](../reference/app-format.md#服务字段) says; a health check is `x-gpuworks.web.health_path` |
| Import returns 409 `APP_BUILTIN` | Same name as a built-in app | Change `name` |
| Creating an instance returns 400 `APP_STORAGE_UNAVAILABLE` | The app keeps data and no storage was chosen, or the storage does not qualify (`reason`) | Choose an enabled storage; an app that only accepts shared storage needs a shared one |
| Instance stays `starting` (waiting for the health check), then `APP_UNHEALTHY` after 10 minutes | The health check did not answer 2xx/3xx: the probe saw 401/403 (the path requires an identity), 404 (it is only answered below the sub-path) or a refused connection (the process does not listen on `GPUWORKS_WEB_HOST:GPUWORKS_WEB_PORT`) | Answer `health_path` at the port's root without checking identity; read the app's log on the Logs tab of the instance's details |
| Instance `APP_IMAGE_PULL_FAILED` | The node cannot pull the image | Push it to a registry the node reaches, or configure a pull source; for single-node development, build on the node first |
| Import answers 409 `APP_INSTANCES_LACK_STORAGE` | The app gained data directories and the instances listed were created without a storage | Delete those instances and create them again with a storage, or keep the earlier declaration |
| Instance `APP_START_FAILED` | The container does not start or exits at once | The Logs tab of the instance's details; check `command` and the image |
| Instance `APP_PORT_IN_USE` | Another process on the node holds the port the platform assigned | Stop the process that holds the port, then restart the instance |
| Instance `APP_GPU_DRIVER_MISMATCH` | The node's NVIDIA driver libraries were upgraded (by automatic updates, say) while its kernel module is still the old one | Reboot the node, or reload the nvidia kernel module, then start the instance |
| Instance `APP_GPU_RUNTIME_MISSING` | The node lacks a working NVIDIA container runtime (nvidia-container-toolkit), or its driver is not loaded | Install or repair nvidia-container-toolkit and the driver on the node, restart the container runtime |
| Instance `APP_DISK_FULL` | The disk holding the node's container runtime storage is full | Remove unused images and containers |
| Instance `APP_SPEC_UNRESOLVED` | The file cannot be turned into what the node runs | Fix the file as the failure code says and import it again |
| Changed the image, re-imported, nothing changed | The file's content did not change, so the import does nothing (`APP_IMPORT_UNCHANGED`) | Restart instances from the import dialog; before others use it, change the tag and `image` and import again |
| Page returns 401 `missing or invalid identity header` | The request did not come through the platform's entry, or the header expired | Open it from the console; for local tests sign a header yourself or leave the secret empty |
| Opening the page shows a 503 page | The instance is not running | Check the instance's state and failure code |
| Job run fails with `APP_JOB_EXITED` | The job exited non-zero | Read the job run's log; this is the app's own verdict |
| Starting a job returns 422 `APP_JOB_PARAMS_INVALID` | Parameters do not match their declarations | Fix each `params.<name>` listed in `problems` |
| Starting a job returns 409 `APP_JOB_CARD_BUSY`, `APP_JOB_NODE_INELIGIBLE` | The card is taken, or the node cannot run it (`reason`: `offline`, `agent`, `storage`, `local`, `cards`) | Read `job-options` again and choose other cards or another node |
| Starting a job returns 409 `APP_JOB_MODEL_NOT_PRESENT` | The node cannot read the model a model parameter picked | Download or copy the model to that node on the Models page first, or pick another node |
| Job run `APP_JOB_OOM_KILLED` | Out of memory | Use less memory |
| Job run `APP_JOB_CONTENT_CHANGED` | Before the run started, the app version it was created from was no longer kept (dropped after several upgrades) | Start it again |
| Cancel takes the whole grace period, `exit_code` 137 | Process 1 does not handle SIGTERM | Handle SIGTERM and exit within the grace period |
| Locally `could not select device driver "nvidia"` | The job has a device stanza and the machine has no NVIDIA Container Toolkit | Move the device stanza into an override file only compose uses |
| Cannot delete `./data` locally | Files written by the container as root | `docker run --rm -v "$PWD:/app" busybox rm -rf /app/data` |

## What the Platform Will Not Do for You

- **Build images.** `build` is only for `docker compose build`; the platform only pulls `image`.
- **Use compose device stanzas.** GPUs go to jobs only by `x-gpuworks.job.gpus`; resident services get no GPU.
- **Run more than one resident service per app.** For two long-running processes, put them in one container, or split them into two apps that call each other's APIs.
- **Give you a network of your own.** In this version app containers use the node's host network, and services reach each other over the loopback address; `networks`, `expose` and `links` are not accepted. Use only the port the platform gives in `GPUWORKS_WEB_PORT`.
- **Parse results.** The platform keeps only the exit code and the log; the results' format and display belong to the app.
- **Retry jobs.** A job run creates its container once; a failure is a failure, and to run again you start another run.

## Next Steps

- Every detail of the format and the problem codes: [App Format](../reference/app-format.md)
- How the platform installs, runs and calls apps: [Install Apps and Run Instances](../how-to/run-apps.md)
- Exit statuses of `gpuworks app lint`: [CLI reference](../reference/cli.md#gpuworks-app)
- Fuller examples: the built-in apps `evalscope` (a resident service with two interfaces, the model gateway, a code sandbox and data directories) and `acceptance` (a resident service that runs its eight acceptance jobs as suites through the platform API, with result files, pages with parameters and an API for other apps), both with their sources in the first-party apps repository, gpuworks-app-references

<!-- translation-source-sha256: 8a49fc500f3d2e9ca618b00544b5e4e1aa4d1188e28d49b24c1870e3dd654765 # Build and Package Your First App -->

<!-- translation-source-sha256: 8f224ca9a2bed4f5832b22278f8c8d0ddc20c3da1f99fbfde1b1d5c7ddaedbee ## Before You Begin -->

<!-- translation-source-sha256: 1ec12eb8586c954d1544a84f4105b351c7a28f68cacc0cf310132bf9faeeaa8e ## What an App Is -->

<!-- translation-source-sha256: 53b192d1da7e8754fab5471034513f4a81cec3d1cd19bda1deed951aae12c1c8 ## Step 1: A Minimal Web App -->

<!-- translation-source-sha256: a18d8858777ccaca9a22ea27e30de058cde28b7f2f14e1676eafb88b61a21318 ## Step 2: Make It Platform-Ready -->

<!-- translation-source-sha256: f48da774055e4f98bd18ed6b5c7065b4a6c61b9b28af3ae9f74067aebbbdb309 ## Step 3: Install and Iterate -->

<!-- translation-source-sha256: 0474ddd23c44854d87f407328102dc96911e6427a22e2275fbd39f16a9e97492 ### Import -->

<!-- translation-source-sha256: e58d8708f8f9207004b1ea1bd1c8d1c39a83d1e422d87a68de9fdb2b00fa297c ### Permissions Decide the Entry -->

<!-- translation-source-sha256: 058e0d18a57fd0fcc3c35b076cae06981aac0543235eede0f753a4c971cb9a31 ### Create an Instance and Open It -->

<!-- translation-source-sha256: 794c74af806f6b2a6701d6d0dac4f5715ad728ca3f37e771acee8676f27f4958 ### Health Check: the Platform Probes the Port's Root -->

<!-- translation-source-sha256: 3d5980dc16b7a662027c51a4bc1ed908a703867b6290f10a049fb5e0c06596a8 ### When You Change the Code -->

<!-- translation-source-sha256: f0a0bef9ad8b4fb0b93341e8725867e0b60bcada4d7ebca4365683b085e75fd4 ### Where States, Logs and Failure Codes Show -->

<!-- translation-source-sha256: 3d9d514d792b451046203aa46cc0653c1847c59d0f64a6be561e90ae68ab143b ## Step 4: Serve Below a Base Path and Know the User -->

<!-- translation-source-sha256: acf96c6a398e31fdd92f09eb6352b1bb6d98a148dd5ad293fe6815172e523b6c ### The Base Path -->

<!-- translation-source-sha256: 018676e8a6c8b1482fb60105334fa815b94526f9f6eeccb2528ee7c90d4f3d79 ### The Identity Header -->

<!-- translation-source-sha256: 6df5ad6abf54a0cddb9e65533574ca2d80e19af5a23d04e9f7af80c89a8be3c2 ### When the Secret Is Empty -->

<!-- translation-source-sha256: 4897fb9ab1e6ae056edc2f91d01fdc33c0d40542e2ead55fc55888b7917340d9 ## Step 5: Keep Data -->

<!-- translation-source-sha256: 0620efd83805f84c8f872aa2f8ed4e31c23d05374d594670eafb92f0d2fe4cd0 ## Step 6: Add a Job -->

<!-- translation-source-sha256: 18a8cc9eb13610e3eda0a07137f313480fc9bd46a89a2011828bd51587d44ab6 ### Run It Locally -->

<!-- translation-source-sha256: 9fca7321b55734777cfc7ed9d2052f749bf0121e32cca253fed8a5c8c7d66293 ### GPUs: Device Stanzas and the Platform's Grant -->

<!-- translation-source-sha256: 1ba4601077a748aacf3bf942ae26af0968ca035372bcbc64fcfa06dd70d09600 ### Run It on the Platform -->

<!-- translation-source-sha256: 085e369346b35a1a5c4f7e7a77438d196eba80f62609752cbff5c955cc148433 ## Step 7: Write a Result File -->

<!-- translation-source-sha256: 678e0101e7d7d9244b904455975dcd91b24a993983339e5ad622b25609934722 ### Reporting Progress -->

<!-- translation-source-sha256: 4ad7725d457ba4da8b0655ee2bf0dfd86aa6acc9f7af87a5393cc9ba498e40cb ## Step 8: Start Your Own Job Runs from the Resident Service -->

<!-- translation-source-sha256: 4ab12ae884aef91d99d43084deeb77c972ac045fcc562850b24ae1c3feec26e5 ## Step 9: Optional Capabilities -->

<!-- translation-source-sha256: f67ce91e7c5f085bb733533bf5ea2d2da353625758de5d12f7dba9a17bb2c16d ### Calling Deployed Models -->

<!-- translation-source-sha256: def64453cbd13f5ca3dc8281926fe182ac27895d5773840efb02485774424d20 ### Models as Input -->

<!-- translation-source-sha256: 6ddc2d4851aceae4293b11c9c0758aa101a03ead889838b7e62dbf847d48d87a ### Multi-Node Jobs and shm_size -->

<!-- translation-source-sha256: 51a3963e7869d196a03b0a3a5d4a7798911a1f93263e8ac24964d4c46ac5b71e ### Offering an API and Pages to Other Apps -->

<!-- translation-source-sha256: 2ff242718fc9fe11206c8bbf68684d8749ab9f29dd31c0a80dd72ce3e3f9d0ed ### Calling Another App -->

<!-- translation-source-sha256: 2ff6d38b91e6babe0f07512df4c995cd17179d33460fb90081a9695fc31ec980 ## Packaging and Shipping -->

<!-- translation-source-sha256: fa528557fc6219ac9db8bbf1dacbd126f4aeef2d1eb748e4e6ed7d1006b47923 ## Troubleshooting -->

<!-- translation-source-sha256: 80f82ee86a51fb828949b9f3c55609d941be12cbe85ba999b902dfdceac4f6ba ## What the Platform Will Not Do for You -->

<!-- translation-source-sha256: 09bc31c387b8526e24b3df4ff64951231cb721c0af5255c2528e898999f4e50f ## Next Steps -->
