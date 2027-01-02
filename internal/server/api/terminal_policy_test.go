package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// TestTerminalCIDRAllowlistWithTrustedProxiesAndAudit verifies Issue #823:
// source CIDR matching uses the IP resolved via TrustedProxies (ignoring
// untrusted X-Forwarded-For spoofing), returns 403 WEBTERM_SOURCE_NOT_ALLOWED
// with typed params, records an audit event, and reflects accurately in the
// typed preflight DTO.
func TestTerminalCIDRAllowlistWithTrustedProxiesAndAudit(t *testing.T) {
	st, memory := auditedStore(t)
	const nodeUUID = "11111111111141118111111111111111"
	node := &store.Node{UUID: nodeUUID, Name: "gpu-cidr", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	signer, admin := roleTestToken(t, st, "admin")
	proxies, _ := auth.NewProxyTrust("10.200.0.1/32", nil)
	mgr := webterm.New(st.WebTermRepo())
	router := Router(Deps{
		Store:      st,
		AuthSigner: signer,
		Log:        slog.New(slog.DiscardHandler),
		NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
		Terminal: TerminalHooks{
			Sessions: mgr,
			Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
		},
	}, auth.SessionPolicy{Proxies: proxies})

	// Configure allowed_cidrs = ["10.50.0.0/16"].
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/settings/terminal",
		strings.NewReader(`{"enabled":true,"host_enabled":true,"container_enabled":true,"allowed_cidrs":["10.50.1.5/16"]}`))
	putReq.Header.Set("Authorization", "Bearer "+admin)
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT terminal settings = %d %s", putRec.Code, putRec.Body.String())
	}
	if got := st.TerminalSettings().AllowedCIDRs; !slices.Equal(got, []string{"10.50.0.0/16"}) {
		t.Fatalf("canonicalized allowed_cidrs = %v, want [10.50.0.0/16]", got)
	}

	doTerm := func(path, remoteAddr, xff string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Direct disallowed IP -> preflight reports source_allowed=false + WEBTERM_SOURCE_NOT_ALLOWED.
	pfRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal/settings", "203.0.113.9:50000", "")
	if pfRec.Code != http.StatusOK {
		t.Fatalf("preflight = %d %s", pfRec.Code, pfRec.Body.String())
	}
	var pf dto.TerminalPreflight
	if err := json.Unmarshal(pfRec.Body.Bytes(), &pf); err != nil {
		t.Fatal(err)
	}
	if pf.CanOpen || pf.SourceAllowed || pf.HostAllowed || pf.ContainerAllowed ||
		pf.ReasonCode != messages.ErrorWebTermSourceNotAllowed || pf.ClientIP != "203.0.113.9" {
		t.Fatalf("disallowed preflight = %+v", pf)
	}

	// 2. Direct disallowed IP attempting to open host terminal -> 403.
	openRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal?target=host", "203.0.113.9:50000", "")
	if openRec.Code != http.StatusForbidden || !strings.Contains(openRec.Body.String(), messages.ErrorWebTermSourceNotAllowed) || !strings.Contains(openRec.Body.String(), `"client_ip":"203.0.113.9"`) {
		t.Fatalf("disallowed direct open = %d %s", openRec.Code, openRec.Body.String())
	}

	// 3. Untrusted proxy spoofing X-Forwarded-For with an allowed IP MUST STILL BE REFUSED.
	spoofRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal?target=host", "198.51.100.7:50000", "10.50.1.2")
	if spoofRec.Code != http.StatusForbidden || !strings.Contains(spoofRec.Body.String(), `"client_ip":"198.51.100.7"`) {
		t.Fatalf("untrusted XFF spoof = %d %s", spoofRec.Code, spoofRec.Body.String())
	}

	// 4. Trusted proxy forwarding a disallowed client IP -> 403 with resolved client_ip.
	trustedBadRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal?target=host", "10.200.0.1:50000", "198.51.100.42")
	if trustedBadRec.Code != http.StatusForbidden || !strings.Contains(trustedBadRec.Body.String(), `"client_ip":"198.51.100.42"`) {
		t.Fatalf("trusted proxy disallowed client = %d %s", trustedBadRec.Code, trustedBadRec.Body.String())
	}

	// 5. Trusted proxy forwarding an allowed client IP passes policy (reaches WebSocket accept, not 403/500).
	pfOkRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal/settings", "10.200.0.1:50000", "10.50.9.8")
	var pfOk dto.TerminalPreflight
	if err := json.Unmarshal(pfOkRec.Body.Bytes(), &pfOk); err != nil {
		t.Fatal(err)
	}
	if !pfOk.CanOpen || !pfOk.SourceAllowed || !pfOk.HostAllowed || !pfOk.ContainerAllowed || pfOk.ClientIP != "10.50.9.8" {
		t.Fatalf("allowed preflight = %+v", pfOk)
	}
	// Plain HTTP GET without WS upgrade header gets past policy and fails WS upgrade with 426 (never 403/500).
	okRec := doTerm("/api/v1/nodes/"+nodeUUID+"/terminal?target=host", "10.200.0.1:50000", "10.50.9.8")
	if okRec.Code != http.StatusUpgradeRequired && okRec.Code != http.StatusBadRequest {
		t.Fatalf("allowed IP expected WS upgrade refusal (426/400), got %d %s", okRec.Code, okRec.Body.String())
	}

	// Flush audit store once at end and assert all three CIDR refusal events were recorded with resolved client_addr/peer_addr.
	events := recorded(t, st, memory)
	var refused []auditlog.Event
	for _, ev := range events {
		if ev.Result == auditlog.ResultRefused && ev.Code == messages.ErrorWebTermSourceNotAllowed {
			refused = append(refused, ev)
		}
	}
	if len(refused) != 3 {
		t.Fatalf("CIDR refusal audit events = %d (%+v), want 3", len(refused), refused)
	}
	if refused[0].ClientAddr != "203.0.113.9" || refused[0].ObjectKind != "node" || refused[0].ObjectID != nodeUUID {
		t.Fatalf("direct refusal audit event = %+v", refused[0])
	}
	if refused[1].ClientAddr != "198.51.100.7" {
		t.Fatalf("spoof refusal audit event = %+v", refused[1])
	}
	if refused[2].ClientAddr != "198.51.100.42" || refused[2].PeerAddr != "10.200.0.1" {
		t.Fatalf("trusted proxy refusal audit event = %+v", refused[2])
	}
}

// TestTerminalSeparateHostAndContainerSwitches verifies that host_enabled and
// container_enabled act independently on node terminals, compute-container
// terminals, preflight DTO, live session kicks, CIDR validation, and step-up
// loosening protection.
func TestTerminalSeparateHostAndContainerSwitches(t *testing.T) {
	st, memory := auditedStore(t)
	node := &store.Node{UUID: "node-split-1", Name: "gpu-split", RuntimeDriver: "docker"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	signer, admin := roleTestToken(t, st, "admin")
	mgr := webterm.New(st.WebTermRepo())
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	router := routerAt(Deps{
		Store:      st,
		AuthSigner: signer,
		Log:        slog.New(slog.DiscardHandler),
		NodeCaps:   func(string) []string { return []string{proto.CapWebterm, proto.CapWebtermContainer} },
		Terminal: TerminalHooks{
			Sessions: mgr,
			Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
		},
	}, func() time.Time { return now })

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "10.1.2.3:12345"
		req.Header.Set("Authorization", "Bearer "+admin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Invalid CIDR and >64 CIDRs return typed 400 errors.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"allowed_cidrs":["bad-cidr"]}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), messages.ErrorTerminalCIDRInvalid) {
		t.Fatalf("bad CIDR = %d %s", rec.Code, rec.Body.String())
	}
	many := make([]string, webterm.MaxAllowedCIDRs+1)
	for i := range many {
		many[i] = "10.0.0.1/32"
	}
	manyRaw, _ := json.Marshal(map[string]any{"enabled": true, "allowed_cidrs": many})
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", string(manyRaw)); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), messages.ErrorTerminalCIDRLimit) {
		t.Fatalf("too many CIDRs = %d %s", rec.Code, rec.Body.String())
	}

	// 2. Disable host_enabled while keeping container_enabled=true.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("disable host_enabled = %d %s", rec.Code, rec.Body.String())
	}
	var pf dto.TerminalPreflight
	if err := json.Unmarshal(do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal/settings", "").Body.Bytes(), &pf); err != nil {
		t.Fatal(err)
	}
	if !pf.CanOpen || pf.HostAllowed || pf.HostReasonCode != messages.ErrorWebTermHostDisabled || !pf.ContainerAllowed || pf.HostEnabled || !pf.ContainerEnabled {
		t.Fatalf("host-disabled preflight = %+v", pf)
	}
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal?target=host", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermHostDisabled) {
		t.Fatalf("host open while host_enabled=false = %d %s", rec.Code, rec.Body.String())
	}
	// Container terminal is still permitted (passes policy check; non-WS request gets 426/400, not 403/500).
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal?target=container&ref=ctr-1", ""); rec.Code != http.StatusUpgradeRequired && rec.Code != http.StatusBadRequest {
		t.Fatalf("container open while host_enabled=false got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Disable container_enabled while keeping host_enabled=true.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":true,"container_enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("disable container_enabled = %d %s", rec.Code, rec.Body.String())
	}
	pf = dto.TerminalPreflight{}
	if err := json.Unmarshal(do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal/settings", "").Body.Bytes(), &pf); err != nil {
		t.Fatal(err)
	}
	if !pf.CanOpen || !pf.HostAllowed || pf.ContainerAllowed || pf.ContainerReasonCode != messages.ErrorWebTermContainerDisabled || !pf.HostEnabled || pf.ContainerEnabled {
		t.Fatalf("container-disabled preflight = %+v", pf)
	}
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal?target=container&ref=ctr-1", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermContainerDisabled) {
		t.Fatalf("container open while container_enabled=false = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal?target=host", ""); rec.Code != http.StatusUpgradeRequired && rec.Code != http.StatusBadRequest {
		t.Fatalf("host open while container_enabled=false got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Selective live session kick: host session kicked when host_enabled turns off; container stays alive.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":true,"container_enabled":true,"allowed_cidrs":["10.0.0.0/8"]}`); rec.Code != http.StatusOK {
		t.Fatalf("enable both = %d %s", rec.Code, rec.Body.String())
	}
	hostSess, err := mgr.Begin(webterm.Request{UserID: 1, Username: "admin", NodeUUID: "node-split-1", Target: "host", ClientIP: "10.1.2.3", ClientAddr: "10.1.2.3"})
	if err != nil {
		t.Fatalf("begin host: %v", err)
	}
	defer hostSess.Close(webterm.ReasonClientClosed)
	ctrSess, err := mgr.Begin(webterm.Request{UserID: 1, Username: "admin", NodeUUID: "node-split-1", Target: "container", Ref: "ctr-1", ClientIP: "10.1.2.3", ClientAddr: "10.1.2.3"})
	if err != nil {
		t.Fatalf("begin container: %v", err)
	}
	defer ctrSess.Close(webterm.ReasonClientClosed)

	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":true,"allowed_cidrs":["10.0.0.0/8"]}`); rec.Code != http.StatusOK {
		t.Fatalf("turn off host_enabled = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-hostSess.Kicked():
	case <-time.After(time.Second):
		t.Fatal("host session was not kicked when host_enabled turned off")
	}
	select {
	case <-ctrSess.Kicked():
		t.Fatal("container session should NOT be kicked when only host_enabled turned off")
	default:
	}

	// Narrowing allowed_cidrs to exclude 10.1.2.3 kicks ctrSess immediately.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":true,"allowed_cidrs":["10.99.0.0/16"]}`); rec.Code != http.StatusOK {
		t.Fatalf("narrow allowed_cidrs = %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-ctrSess.Kicked():
	case <-time.After(time.Second):
		t.Fatal("container session was not kicked when allowed_cidrs narrowed")
	}

	// 5. Step-up loosening guard: enabling host_enabled or widening/clearing allowed_cidrs requires step-up.
	if err := st.SetSecurityPolicy(store.SecurityPolicy{HighRiskActionVerificationMode: store.HighRiskVerificationPassword}); err != nil {
		t.Fatal(err)
	}
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":true,"container_enabled":true,"allowed_cidrs":["10.99.0.0/16"]}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("loosen host_enabled without step-up = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":true,"allowed_cidrs":["10.0.0.0/8"]}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("widen allowed_cidrs without step-up = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":true,"allowed_cidrs":[]}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("clear allowed_cidrs without step-up = %d %s", rec.Code, rec.Body.String())
	}
	// Further tightening (narrower CIDR or turning container off) requires NO step-up.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":true,"host_enabled":false,"container_enabled":false,"allowed_cidrs":["10.99.1.0/24"]}`); rec.Code != http.StatusOK {
		t.Fatalf("tighten terminal settings without step-up = %d %s", rec.Code, rec.Body.String())
	}

	// 6. Partial PUT preserves untouched security controls and never blocks emergency kill switch under high_risk_action_verification_mode.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("emergency kill switch partial PUT under high_risk_action_verification_mode = %d %s", rec.Code, rec.Body.String())
	}
	afterKill := st.TerminalSettings()
	if afterKill.Enabled || afterKill.HostEnabled || afterKill.ContainerEnabled || !slices.Equal(afterKill.AllowedCIDRs, []string{"10.99.1.0/24"}) {
		t.Fatalf("partial kill switch wiped controls: %+v", afterKill)
	}

	// 7. Staging bypass guard: flipping host_enabled false->true while enabled=false still requires step-up.
	if rec := do(http.MethodPut, "/api/v1/settings/terminal", `{"host_enabled":true}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorStepUpRequired) {
		t.Fatalf("staging host_enabled=true while enabled=false = %d %s, want 403 STEP_UP_REQUIRED", rec.Code, rec.Body.String())
	}

	// 8. Fail-closed admission & preflight when stored terminal setting is corrupt in DB.
	if err := st.SetSetting(store.SettingTerminalPolicy, `"corrupt-value"`); err != nil {
		t.Fatal(err)
	}
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal?target=host", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("corrupt terminal setting admission = %d %s, want 500 fail-closed", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/v1/nodes/node-split-1/terminal/settings", ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("corrupt terminal setting preflight = %d %s, want 500 fail-closed", rec.Code, rec.Body.String())
	}
	_ = memory
}

// TestComputeContainerTerminalHonorsSplitSwitchesAndCIDR verifies the unified
// Web Terminal policy applies identically to compute-container web terminals
// (no architectural fragmentation), including refusal auditing.
func TestComputeContainerTerminalHonorsSplitSwitchesAndCIDR(t *testing.T) {
	site := newComputeContainerSite(t)
	computeContainerDoors(site.tokenRig)
	site.deps.Log = slog.New(slog.DiscardHandler)
	site.h = Router(site.deps)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	cc := site.create(ann, "dev", 0, false)
	site.report(cc.ID, proto.ComputeContainerRunning)
	path := "/api/v1/compute-containers/" + cc.ID + "/terminal"

	// Disabling only host_enabled leaves compute-container web terminal working (204).
	if err := site.st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true,"host_enabled":false,"container_enabled":true}`); err != nil {
		t.Fatal(err)
	}
	if rec := site.do(ann, http.MethodGet, path, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("compute container terminal while host_enabled=false = %d %s, want 204", rec.Code, rec.Body.String())
	}

	// Disabling container_enabled blocks compute-container web terminal with 403 WEBTERM_CONTAINER_DISABLED.
	if err := site.st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true,"host_enabled":true,"container_enabled":false}`); err != nil {
		t.Fatal(err)
	}
	if rec := site.do(ann, http.MethodGet, path, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermContainerDisabled) {
		t.Fatalf("compute container terminal while container_enabled=false = %d %s", rec.Code, rec.Body.String())
	}

	// Source CIDR allowlist excluding caller blocks compute-container web terminal with 403 WEBTERM_SOURCE_NOT_ALLOWED.
	if err := site.st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true,"host_enabled":true,"container_enabled":true,"allowed_cidrs":["10.77.0.0/16"]}`); err != nil {
		t.Fatal(err)
	}
	if rec := site.do(ann, http.MethodGet, path, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermSourceNotAllowed) {
		t.Fatalf("compute container terminal outside allowed_cidrs = %d %s", rec.Code, rec.Body.String())
	}
	if !auditsOutcome(http.MethodGet, "/api/v1/compute-containers/{id}/terminal") {
		t.Fatal("compute container terminal GET must be covered by auditOutcome refusal auditing")
	}
}

// TestComputeContainerTerminalRefusalsAreAudited verifies that persisted ADR 0104
// audit events are written with object_kind="compute_container", object_id,
// resolved client_addr, and exact refusal codes when compute-container Web
// Terminal requests are denied by container_enabled or allowed_cidrs.
func TestComputeContainerTerminalRefusalsAreAudited(t *testing.T) {
	st, memory := auditedStore(t)
	node, err := st.RegisterNode("22222222222242228222222222222222", store.HashToken("tok-cc-audit"), "cc-audit-host")
	if err != nil {
		t.Fatal(err)
	}
	signer, adminToken := roleTestToken(t, st, "admin")
	cc := seedComputeContainer(t, st, store.DefaultTenantID, 1, node.ID, "dev-audit")
	reportComputeContainer(t, st, cc, proto.ComputeContainerRunning)

	proxies, _ := auth.NewProxyTrust("10.200.0.1/32", nil)
	mgr := webterm.New(st.WebTermRepo())
	router := Router(Deps{
		Store:             st,
		AuthSigner:        signer,
		Log:               slog.New(slog.DiscardHandler),
		Online:            func(string) bool { return true },
		ComputeContainers: computeContainersOn(st),
		Terminal: TerminalHooks{
			Sessions: mgr,
			Open: func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
		},
	}, auth.SessionPolicy{Proxies: proxies})

	path := "/api/v1/compute-containers/" + cc.ID + "/terminal"
	call := func(remoteAddr, xff string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	if err := st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true,"host_enabled":true,"container_enabled":false}`); err != nil {
		t.Fatal(err)
	}
	if rec := call("203.0.113.10:40000", ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermContainerDisabled) {
		t.Fatalf("container disabled = %d %s", rec.Code, rec.Body.String())
	}

	if err := st.SetSetting(store.SettingTerminalPolicy, `{"enabled":true,"host_enabled":true,"container_enabled":true,"allowed_cidrs":["10.77.0.0/16"]}`); err != nil {
		t.Fatal(err)
	}
	if rec := call("10.200.0.1:40000", "198.51.100.88"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), messages.ErrorWebTermSourceNotAllowed) {
		t.Fatalf("source not allowed = %d %s", rec.Code, rec.Body.String())
	}

	events := recorded(t, st, memory)
	var refused []auditlog.Event
	for _, ev := range events {
		if ev.Result == auditlog.ResultRefused && ev.ObjectKind == "compute_container" && ev.ObjectID == cc.ID {
			refused = append(refused, ev)
		}
	}
	if len(refused) != 2 {
		t.Fatalf("compute_container refusal audit events = %d (%+v), want 2", len(refused), refused)
	}
	if refused[0].Code != messages.ErrorWebTermContainerDisabled || refused[0].ClientAddr != "203.0.113.10" {
		t.Fatalf("first compute_container refusal audit = %+v", refused[0])
	}
	if refused[1].Code != messages.ErrorWebTermSourceNotAllowed || refused[1].ClientAddr != "198.51.100.88" || refused[1].PeerAddr != "10.200.0.1" {
		t.Fatalf("second compute_container refusal audit = %+v", refused[1])
	}
}
