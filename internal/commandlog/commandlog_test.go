package commandlog

import (
	"strings"
	"testing"
)

func TestRedactHidesCredentialArguments(t *testing.T) {
	command := "TOKEN=env-secret curl --token 'flag-secret' --password=pass-secret -H 'Authorization: Bearer bearer-secret' 'https://example.test/path?access_key=query-secret&ok=1'"
	got := Redact(command)
	for _, secret := range []string{"env-secret", "flag-secret", "pass-secret", "bearer-secret", "query-secret"} {
		if strings.Contains(got, secret) {
			t.Fatalf("redacted command contains %q: %q", secret, got)
		}
	}
	if strings.Count(got, "<redacted>") != 5 {
		t.Fatalf("redacted command=%q", got)
	}
}

// An engine that prints its own configuration writes credentials as a Python
// dict, an argparse Namespace or JSON; a hang right after that line puts it
// in a failure's evidence. Ordinary text that only resembles one is kept.
func TestRedactHidesCredentialsInPrintedConfiguration(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"python dict, list value", `non-default args: {'model': '/model', 'api_key': ['sk-live-1234567890abcdef'], 'port': 8000}`, `non-default args: {'model': '/model', 'api_key': <redacted>, 'port': 8000}`},
		{"python dict, two keys in the list", `{'api_key': ['k-one', 'k-two'], 'host': '0.0.0.0'}`, `{'api_key': <redacted>, 'host': '0.0.0.0'}`},
		{"python dict, string value", `{'hf_token': 'abc123', 'trust_remote_code': True}`, `{'hf_token': <redacted>, 'trust_remote_code': True}`},
		{"namespace, list value", `Namespace(api_key=['k-one', 'k-two'], host='0.0.0.0', port=8000)`, `Namespace(api_key=<redacted>, host='0.0.0.0', port=8000)`},
		{"namespace, quoted value", `args: Namespace(hf_token='abc 123', model='/model')`, `args: Namespace(hf_token=<redacted>, model='/model')`},
		{"json, string value", `{"api_key": "k-live", "model": "qwen"}`, `{"api_key": <redacted>, "model": "qwen"}`},
		{"json, hyphenated key, no spaces", `{"api-key":"k123","n":1}`, `{"api-key":<redacted>,"n":1}`},
		{"environment assignment is still redacted whole", `HF_TOKEN=abc123 API_KEY='a b' vllm serve`, `HF_TOKEN=<redacted> API_KEY=<redacted> vllm serve`},
		{"json, authorization header", `headers={"Authorization": "Bearer abc.def", "Accept": "*/*"}`, `headers={"Authorization": <redacted>, "Accept": "*/*"}`},
		{"dict, authorization header", `{'Authorization': 'Bearer abc.def'}`, `{'Authorization': <redacted>}`},
		{"a hugging face token by its shape", `Using token hf_AbCdEfGhIjKlMnOpQrStUvWx for download`, `Using token <redacted> for download`},
		{"an sk- key by its shape", `key sk-proj_1234567890abcdefXYZ accepted`, `key <redacted> accepted`},

		{"a count of tokens is not a credential", `{'max_tokens': 512, "max_completion_tokens": 64, 'tokenizer': 'fast'}`, `{'max_tokens': 512, "max_completion_tokens": 64, 'tokenizer': 'fast'}`},
		{"namespace settings", `Namespace(max_tokens=[1, 2], tokenizer_mode='auto', served_model_name=['qwen'])`, `Namespace(max_tokens=[1, 2], tokenizer_mode='auto', served_model_name=['qwen'])`},
		{"prose that names a key", `set 'api_key' in the config, see "token": below`, `set 'api_key' in the config, see "token": below`},
		{"a short hf_ or sk- word", `hf_hub offline; task sk-learn; path /opt/hf_cache`, `hf_hub offline; task sk-learn; path /opt/hf_cache`},
		{"an ordinary log line", `INFO 11-19 04:43:25 [api_server.py:1] Started server process [42]`, `INFO 11-19 04:43:25 [api_server.py:1] Started server process [42]`},
		{"a traceback line", `  File "/usr/lib/python3.12/site-packages/vllm/engine.py", line 12, in start`, `  File "/usr/lib/python3.12/site-packages/vllm/engine.py", line 12, in start`},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("%s:\n got  %s\n want %s", tc.name, got, tc.want)
		}
	}
}

// In text a flag is a credential's by the end of its name, as it is in an
// argv: a prefix does not hide it, and a flag that counts tokens is not one.
func TestRedactReadsPrefixedCredentialFlags(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"serve --hf-token abc --port 1", "serve --hf-token <redacted> --port 1"},
		{"serve --admin-api-key=abc", "serve --admin-api-key=<redacted>"},
		{"serve --max-num-batched-tokens 512 --tokenizer t", "serve --max-num-batched-tokens 512 --tokenizer t"},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A word no pattern can match is returned at once; a token with nothing
// around it is still found by its shape.
func TestRedactPlainWords(t *testing.T) {
	shaped := "hf_" + strings.Repeat("a", 24)
	for in, want := range map[string]string{
		"--port": "--port", "/models/x": "/models/x", "": "", shaped: Redacted, "sk-" + strings.Repeat("b", 20): Redacted,
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
		if got := RedactScript(in); got != want {
			t.Errorf("RedactScript(%q) = %q, want %q", in, got, want)
		}
	}
}

// A reader's own command keeps a prefixed credential flag, in a script and in
// the script of an argv; a bare one is redacted as everywhere.
func TestRedactOwnCommandKeepsPrefixedFlags(t *testing.T) {
	const in, want = `serve --hf-token "$T" --api-key "$K"`, `serve --hf-token "$T" --api-key <redacted>`
	if got := RedactOwnScript(in); got != want {
		t.Errorf("RedactOwnScript = %q, want %q", got, want)
	}
	if got := RedactOwnArgv([]string{"sh", "-c", in}); len(got) != 3 || got[2] != want {
		t.Errorf("RedactOwnArgv = %q, want %q", got, want)
	}
	if got, all := RedactArgv([]string{"sh", "-c", in}), `serve --hf-token <redacted> --api-key <redacted>`; got[2] != all {
		t.Errorf("RedactArgv = %q, want %q", got, all)
	}
}

func TestRedactHidesEveryValueOfMultiValueFlagsInText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"vllm serve --api-key CANARY_KEY1 CANARY_KEY2 --hf-token CANARY_HF --port 8000", "vllm serve --api-key <redacted> <redacted> --hf-token <redacted> --port 8000"},
		{`vllm serve --api-key 'key one' "key two" --port 8000`, "vllm serve --api-key <redacted> <redacted> --port 8000"},
		{"sh -c 'vllm serve --api-key K1 K2'", "sh -c 'vllm serve --api-key <redacted> <redacted>'"},
		{"vllm serve --api-key --hf-token CANARY_HF", "vllm serve --api-key --hf-token <redacted>"},
		{"vllm serve --api-key=K1 /model", "vllm serve --api-key=<redacted> /model"},
		{"vllm serve --api-key K1 K2\necho ok", "vllm serve --api-key <redacted> <redacted>\necho ok"},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := RedactArgv([]string{"--api-key", "--hf-token", "CANARY_HF"}); strings.Join(got, " ") != "--api-key --hf-token <redacted>" {
		t.Errorf("RedactArgv = %q", got)
	}
	if got := RedactLaunchArgv([]string{"sh", "-c", "vllm serve --api-key K1 K2 --port 8000"}); got[2] != "vllm serve --api-key <redacted> <redacted> --port 8000" {
		t.Errorf("RedactLaunchArgv script = %q", got)
	}
	// Non-credential flags whose single value was redacted for its own content
	// (JSON secret or token shape) must not swallow following positional args.
	for _, argv := range [][]string{
		{"--config", `{"api_key":"secret-json"}`, "/models/qwen"},
		{"--model", "hf_" + strings.Repeat("a", 24), "/models/qwen"},
	} {
		got := RedactLaunchArgv(argv)
		if len(got) != 3 || got[1] != Redacted || got[2] != "/models/qwen" {
			t.Errorf("RedactLaunchArgv(%q) = %q, want positional /models/qwen preserved", argv, got)
		}
	}
}

func TestRedactOwnArgvAndScriptHandleMultiValueAndLiteralSecrets(t *testing.T) {
	if got := RedactOwnArgv([]string{"vllm", "serve", "--api-key", "K1", "K2", "--port", "8000"}); strings.Join(got, " ") != "vllm serve --api-key <redacted> <redacted> --port 8000" {
		t.Errorf("RedactOwnArgv multi-value = %q", got)
	}
	if got := RedactOwnArgv([]string{"vllm", "serve", "--api-key", "-dash-k1", "K2", "--port", "8000"}); strings.Join(got, " ") != "vllm serve --api-key <redacted> <redacted> --port 8000" {
		t.Errorf("RedactOwnArgv leading-dash multi-value = %q", got)
	}
	if got := RedactOwnArgv([]string{"sh", "-c", "vllm serve --api-key K1 K2 --hf-token hf_secret --port 8000"}); got[2] != "vllm serve --api-key <redacted> <redacted> --hf-token <redacted> --port 8000" {
		t.Errorf("RedactOwnArgv shell script = %q", got[2])
	}
	if got := RedactOwnScript("vllm serve --hf-token hf_secret --api-key K1 K2 --port 8000"); got != "vllm serve --hf-token <redacted> --api-key <redacted> <redacted> --port 8000" {
		t.Errorf("RedactOwnScript literal prefixed flag = %q", got)
	}
	if got := RedactOwnScript(`vllm serve --hf-token "$HF_TOKEN" --port 8000`); got != `vllm serve --hf-token "$HF_TOKEN" --port 8000` {
		t.Errorf("RedactOwnScript shell ref = %q", got)
	}
	env := RedactEnv(map[string]string{
		"HTTP_PROXY":          "http://u:pass@host:8080",
		"AUTHORIZATION":       "Bearer auth_tok",
		"PRIVATE_KEY_PEM":     "pem-secret",
		"SSH_PRIVATE_KEY_PEM": "ssh-pem-secret",
		"TOKEN_SHAPE":         "sk-canary1234567890abcdef",
		"REPO_URL":            "https://ghp_SECRET123456@github.com/org/repo?token=SECRET",
		"LOG_LEVEL":           "info",
	})
	for _, secret := range []string{"pass", "auth_tok", "pem-secret", "ssh-pem-secret", "sk-canary1234567890abcdef", "ghp_SECRET123456", "SECRET"} {
		for k, v := range env {
			if strings.Contains(v, secret) {
				t.Errorf("RedactEnv leaked %q in %s=%q", secret, k, v)
			}
		}
	}
	if env["LOG_LEVEL"] != "info" {
		t.Errorf("RedactEnv mutated benign key: %+v", env)
	}
	// JSON arguments with non-credential "*_tokens" count keys (like
	// --speculative-config) must not be falsely redacted as JSON secrets.
	specCfg := `{"method":"mtp","num_speculative_tokens":1,"enforce_eager":true}`
	if got := RedactLaunchArgv([]string{"--speculative-config", specCfg}); len(got) != 2 || got[1] != specCfg {
		t.Errorf("RedactLaunchArgv falsely redacted benign JSON arg: %q", got)
	}
}

func TestRedactFlagOrderIdempotencyAndParity(t *testing.T) {
	// Finding 1: redactFlagValues runs before knownTokenShape and allows
	// <redacted> as a value atom, so multi-value secrets after a shaped token
	// or already-redacted first value are still redacted, and Redact is idempotent.
	for _, tc := range []struct{ in, want string }{
		{"vllm serve --api-key sk-canary1234567890abcdef SECOND_KEY --port 8000", "vllm serve --api-key <redacted> <redacted> --port 8000"},
		{"vllm serve --api-key <redacted> SECOND_KEY --port 8000", "vllm serve --api-key <redacted> <redacted> --port 8000"},
		{"cmd -password secret1 -token tok1 --port 8000", "cmd -password <redacted> -token <redacted> --port 8000"},
		{"multi-token prediction enabled; per-token cost", "multi-token prediction enabled; per-token cost"},
		// Finding 2 & 4: prose-safe Bearer/Basic and unquoted AUTHORIZATION=Bearer
		{"Bearer tok", "Bearer <redacted>"},
		{"Basic dXNlcjpwYXNz", "Basic <redacted>"},
		{"Authorization: Basic short", "Authorization: Basic <redacted>"},
		{"AUTHORIZATION=Bearer auth_tok", "AUTHORIZATION=<redacted>"},
		{"Basic configuration for single GPU", "Basic configuration for single GPU"},
		{"use basic mode", "use basic mode"},
		{"basic auth disabled", "basic auth disabled"},
		{"bearer token required", "bearer token required"},
		// Scheme-agnostic URL userinfo and multi-segment query/fragment secrets
		{"socks5://u:p@proxy.test:1080 postgres://u:p@db.test/app redis://:p@cache.test:6379", "socks5://<redacted>@proxy.test:1080 postgres://<redacted>@db.test/app redis://<redacted>@cache.test:6379"},
		{"https://host.test/v1?aws_secret_access_key=S1&apikey=S2&credentials=S3&safe=1#access_token=F1", "https://host.test/v1?aws_secret_access_key=<redacted>&apikey=<redacted>&credentials=<redacted>&safe=1#access_token=<redacted>"},
		{`{"ssh_key":"SSH_VAL","api_key_name":"prod-key","ssh_key_fingerprint":"SHA256:abc"}`, `{"ssh_key":<redacted>,"api_key_name":"prod-key","ssh_key_fingerprint":"SHA256:abc"}`},
	} {
		got := Redact(tc.in)
		if got != tc.want {
			t.Errorf("Redact(%q)\n got  %q\n want %q", tc.in, got, tc.want)
		}
		if again := Redact(got); again != got {
			t.Errorf("Redact not idempotent on %q: first=%q second=%q", tc.in, got, again)
		}
	}
	// -e=AUTHORIZATION=Bearer dock_tok in argv
	if got := RedactLaunchArgv([]string{"docker", "run", "-e=AUTHORIZATION=Bearer dock_tok", "-e=LOG_LEVEL=info"}); strings.Join(got, "|") != "docker|run|-e=AUTHORIZATION=<redacted>|-e=LOG_LEVEL=info" {
		t.Errorf("RedactLaunchArgv -e= = %q", got)
	}
	// sensitiveName parity (positive and negative metadata cases)
	for key, want := range map[string]bool{
		"proxy_authorization": true, "passwd": true, "passphrase": true,
		"ssh_key": true, "ssh_key_pem": true, "ssh_key_content": true,
		"aws_access_key_id": true, "google_application_credentials": true,
		"credential": true, "api_key_value": true, "secret_key": true,
		"api_key_name": false, "api_key_prefix": false, "api_key_id": false,
		"ssh_key_fingerprint": false, "ssh_key_type": false, "ssh_key_path": false,
	} {
		if got := sensitiveName(key); got != want {
			t.Errorf("sensitiveName(%q) = %v, want %v", key, got, want)
		}
	}
}
