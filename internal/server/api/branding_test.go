package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

const brandingChoicesJSON = `"theme_colors":["sky","turquoise","grass","olive","amber","cinnabar","violet","iris"],"theme_modes":["light","dark","system"]`

// The UI has the colours and the server the choices: each has every id of the
// other, in the same order.
func TestBrandingThemeColorsHaveAPalette(t *testing.T) {
	raw, err := os.ReadFile("../../../ui/src/theme/palette.json")
	if err != nil {
		t.Fatal(err)
	}
	var palette struct {
		ThemeColors json.RawMessage `json:"themeColors"`
	}
	if err := json.Unmarshal(raw, &palette); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(palette.ThemeColors))
	if _, err := dec.Token(); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for dec.More() {
		id, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id.(string))
		var values json.RawMessage
		if err := dec.Decode(&values); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(ids, brandingThemeColors) {
		t.Fatalf("palette.json has %v, the server offers %v", ids, brandingThemeColors)
	}
}

// The branding wire: anyone (the sign-in page) reads it, only an admin writes
// it, a patch changes only the fields it names, an empty string restores the
// default, and the generic settings routes neither list nor accept it.
func TestBrandingAPI(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, member := roleTestToken(t, st, "member")
	_, admin := roleTestToken(t, st, "admin")
	router := Router(Deps{Store: st, AuthSigner: signer})
	call := func(token, method, path, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	const empty = `{"product_name":"","console_title":"","login_description":"","logo":"","logo_dark":"","theme_color":"","theme_mode":""}`
	logo := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))

	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); code != http.StatusOK || body != empty {
		t.Fatalf("anonymous default read = %d %s, want %s", code, body, empty)
	}
	if code, _ := call(admin, http.MethodPut, "/api/v1/branding", `{"theme_mode":"system"}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported branding method = %d, want 405", code)
	}
	if code, _ := call(admin, http.MethodPatch, "/api/v1/branding/theme_mode", `{"theme_mode":"system"}`); code != http.StatusNotFound {
		t.Fatalf("unknown branding subroute = %d, want 404", code)
	}
	set := `{"product_name":"  Acme AI  ","console_title":"Acme 算力平台","login_description":"第一行\n第二行","logo":"` + logo + `","logo_dark":"","theme_color":"amber","theme_mode":"dark"}`
	if code, _ := call("", http.MethodPatch, "/api/v1/branding", set); code != http.StatusUnauthorized {
		t.Fatalf("anonymous write = %d, want 401", code)
	}
	if code, body := call(member, http.MethodPatch, "/api/v1/branding", set); code != http.StatusForbidden || !strings.Contains(body, ErrorAdministratorRequired) {
		t.Fatalf("member write = %d %s, want 403", code, body)
	}
	if st.Branding() != (store.Branding{}) {
		t.Fatal("a refused write changed the branding")
	}
	full := `{"product_name":"Acme AI","console_title":"Acme 算力平台","login_description":"第一行\n第二行","logo":"` + logo + `","logo_dark":"","theme_color":"amber","theme_mode":"dark"}`
	if code, body := call(admin, http.MethodPatch, "/api/v1/branding", set); code != http.StatusOK || body != full {
		t.Fatalf("admin write = %d %s, want %s", code, body, full)
	}
	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); code != http.StatusOK || body != full {
		t.Fatalf("anonymous read after write = %d %s", code, body)
	}

	// The old console passes the complete response back, spreading any
	// edited fields over it. An already loaded pre-upgrade draft has four keys.
	code, draft := call("", http.MethodGet, "/api/v1/branding", "")
	if code != http.StatusOK {
		t.Fatalf("get draft = %d", code)
	}
	edited := strings.Replace(draft, "Acme AI", "Changed", 1)
	for _, body := range []string{draft, edited} {
		if code, got := call(admin, http.MethodPatch, "/api/v1/branding", body); code != http.StatusOK || got != body {
			t.Fatalf("round trip = %d %s, want %s", code, got, body)
		}
	}
	legacy := `{"product_name":"Acme AI","console_title":"Acme 算力平台","login_description":"第一行\n第二行","logo":"` + logo + `"}`
	if code, got := call(admin, http.MethodPatch, "/api/v1/branding", legacy); code != http.StatusOK || got != full {
		t.Fatalf("legacy save = %d %s, want %s", code, got, full)
	}
	if code, _ := call(admin, http.MethodPatch, "/api/v1/branding", `{`+brandingChoicesJSON+`}`); code != http.StatusBadRequest {
		t.Fatalf("read-only keys in PATCH = %d, want 400", code)
	}

	bigLogo := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, brandingLogoMaxBytes+1))
	for name, bad := range map[string]string{
		"not json":           `not json`,
		"wrong type":         `{"product_name":7}`,
		"name too long":      `{"product_name":"` + strings.Repeat("名", brandingProductNameMax+1) + `"}`,
		"newline in title":   `{"console_title":"a\nb"}`,
		"control in blurb":   `{"login_description":"a\u0007b"}`,
		"logo not data url":  `{"logo":"https://example.com/logo.png"}`,
		"logo not base64":    `{"logo":"data:image/png,abc"}`,
		"logo html":          `{"logo":"data:text/html;base64,PGI+"}`,
		"logo bad base64":    `{"logo":"data:image/png;base64,***"}`,
		"logo empty payload": `{"logo":"data:image/png;base64,"}`,
		"logo too large":     `{"logo":"` + bigLogo + `"}`,
		"unknown colour":     `{"theme_color":"#ff0000"}`,
		"unknown mode":       `{"theme_color":"iris","theme_mode":"auto"}`,
	} {
		code, body := call(admin, http.MethodPatch, "/api/v1/branding", bad)
		if code != http.StatusBadRequest {
			t.Fatalf("%s = %d %s, want 400", name, code, body)
		}
		if name == "unknown mode" && !strings.Contains(body, `"field":"theme_mode"`) {
			t.Fatalf("invalid mode did not identify its field: %s", body)
		}
		if name != "not json" && name != "wrong type" && !strings.Contains(body, `"code":"FIELD_INVALID"`) {
			t.Fatalf("%s body = %s, want FIELD_INVALID", name, body)
		}
	}
	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); body != full {
		t.Fatalf("refused patches changed the branding: %d %s", code, body)
	}

	// A patch naming one field keeps the others; "" restores that default.
	partial := `{"product_name":"Acme AI","console_title":"","login_description":"第一行\n第二行","logo":"` + logo + `","logo_dark":"","theme_color":"amber","theme_mode":"dark"}`
	if code, body := call(admin, http.MethodPatch, "/api/v1/branding", `{"console_title":""}`); code != http.StatusOK || body != partial {
		t.Fatalf("partial patch = %d %s, want %s", code, body, partial)
	}

	const optionsPath = "/api/v1/branding/options"
	if code, body := call(member, http.MethodGet, optionsPath, ""); code != http.StatusOK || body != `{`+brandingChoicesJSON+`}` {
		t.Fatalf("options = %d %s", code, body)
	}
	if code, _ := call("", http.MethodGet, optionsPath, ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous options = %d, want 401", code)
	}
	if code, _ := call(admin, http.MethodPatch, optionsPath, `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("write options = %d, want 405", code)
	}
	code, listing := call(member, http.MethodGet, "/api/v1/settings", "")
	var settings map[string]json.RawMessage
	if code != http.StatusOK || json.Unmarshal([]byte(listing), &settings) != nil || settings["branding"] != nil || settings["branding_options"] != nil {
		t.Fatalf("settings listing = %d, want no branding", code)
	}
	if code, body := call(admin, http.MethodPut, "/api/v1/settings/branding", `{"product_name":"x"}`); code != http.StatusBadRequest || !strings.Contains(body, `"code":"`+ErrorSettingHasOwnRoute+`"`) {
		t.Fatalf("generic write = %d %s, want 400 %s", code, body, ErrorSettingHasOwnRoute)
	}

	if code, body := call(admin, http.MethodPatch, "/api/v1/branding", `{"product_name":"","login_description":"","logo":"","theme_color":"sky","theme_mode":"light"}`); code != http.StatusOK || body != empty {
		t.Fatalf("reset = %d %s, want %s", code, body, empty)
	}
	if got := st.Branding(); got.ThemeColor != "" || got.ThemeMode != "" {
		t.Fatalf("defaults were not stored as empty strings: %+v", got)
	}
	const system = `{"product_name":"","console_title":"","login_description":"","logo":"","logo_dark":"","theme_color":"","theme_mode":"system"}`
	if code, body := call(admin, http.MethodPatch, "/api/v1/branding", `{"theme_mode":"system"}`); code != http.StatusOK || body != system {
		t.Fatalf("system mode = %d %s, want %s", code, body, system)
	}
	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); code != http.StatusOK || body != system {
		t.Fatalf("anonymous read of system mode = %d %s, want %s", code, body, system)
	}
	if code, body := call(admin, http.MethodPatch, "/api/v1/branding", `{"theme_mode":""}`); code != http.StatusOK || body != empty {
		t.Fatalf("clear mode = %d %s, want %s", code, body, empty)
	}
	if err := st.SetBranding(store.Branding{ThemeColor: "sky", ThemeMode: "light"}); err != nil {
		t.Fatal(err)
	}
	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); code != http.StatusOK || body != empty {
		t.Fatalf("explicit default colour and mode = %d %s, want %s", code, body, empty)
	}
	if err := st.SetBranding(store.Branding{ProductName: "Acme", ThemeColor: "unknown", ThemeMode: "invalid"}); err != nil {
		t.Fatal(err)
	}
	const fallback = `{"product_name":"Acme","console_title":"","login_description":"","logo":"","logo_dark":"","theme_color":"","theme_mode":""}`
	if code, body := call("", http.MethodGet, "/api/v1/branding", ""); code != http.StatusOK || body != fallback {
		t.Fatalf("read with unknown colour and mode = %d %s, want %s", code, body, fallback)
	}
}

func TestBrandingThemeAudit(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	for _, step := range []struct {
		field, value string
		events       int
	}{
		{"theme_mode", "light", 0},
		{"theme_mode", "system", 1},
		{"theme_mode", "system", 0},
		{"theme_mode", "", 1},
		{"theme_color", "sky", 0},
		{"theme_color", "amber", 1},
		{"theme_color", "amber", 0},
		{"theme_color", "sky", 1},
	} {
		before := len(memory.Events())
		rec := rig.do(rig.session, http.MethodPatch, "/api/v1/branding", `{"`+step.field+`":"`+step.value+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("patch %s %q = %d", step.field, step.value, rec.Code)
		}
		rows := memory.Events()[before:]
		if len(rows) != step.events {
			t.Fatalf("patch %s %q recorded %d events, want %d", step.field, step.value, len(rows), step.events)
		}
		for _, row := range rows {
			if row.ObjectKind != "setting" || row.ObjectID != "branding" || row.Result != auditlog.ResultOK {
				t.Fatal("expected a successful branding setting event")
			}
		}
	}
}

// Concurrent saves can come from the text and appearance forms independently.
// Check the read boundary too: a stale merge can pass a scheduling-only test.
func TestBrandingConcurrentPatches(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	var outside atomic.Int32
	if err := st.DB().Callback().Query().After("gorm:query").Register("test:branding_read", func(tx *gorm.DB) {
		if tx.Statement.Table == "settings" && strings.Contains(fmt.Sprint(tx.Statement.Clauses["WHERE"].Expression), store.SettingBranding.String()) {
			if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
				outside.Add(1)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, body := range []string{`{"product_name":"Acme"}`, `{"theme_color":"amber","theme_mode":"dark"}`} {
		go func() {
			<-start
			results <- rig.do(rig.session, http.MethodPatch, "/api/v1/branding", body)
		}()
	}
	close(start)
	const want = `{"product_name":"Acme","console_title":"","login_description":"","logo":"","logo_dark":"","theme_color":"amber","theme_mode":"dark"}`
	merged := 0
	for range 2 {
		rec := <-results
		if rec.Code != http.StatusOK {
			t.Errorf("patch = %d", rec.Code)
		}
		if strings.TrimSpace(rec.Body.String()) == want {
			merged++
		}
	}
	if n := outside.Load(); n != 0 {
		t.Errorf("%d branding reads outside a transaction", n)
	}
	if merged != 1 {
		t.Errorf("%d patches returned the merged branding, want one", merged)
	}
	if rec := rig.do("", http.MethodGet, "/api/v1/branding", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Error("concurrent writes did not preserve both changes")
	}
	rows := memory.Events()
	if len(rows) != 2 {
		t.Fatalf("got %d events, want two", len(rows))
	}
	for _, row := range rows {
		if row.ObjectKind != "setting" || row.ObjectID != "branding" || row.Result != auditlog.ResultOK {
			t.Fatal("expected a successful branding setting event")
		}
	}
}

func TestBrandingLogoPair(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	const path = "/api/v1/branding"
	const logo = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	const dark = "data:image/webp;base64,UklGRhwAAABXRUJQVlA4TBAAAAAvAAAAAAfQ/+h//wMR0f8A"
	patch := func(body string, status, events int) string {
		t.Helper()
		n := len(memory.Events())
		before := st.Branding()
		rec := rig.do(rig.session, http.MethodPatch, path, body)
		if rec.Code != status {
			t.Fatalf("PATCH status %d, want %d", rec.Code, status)
		}
		result := strings.TrimSpace(rec.Body.String())
		if status == 400 {
			if !strings.Contains(result, `"code":"FIELD_INVALID"`) || !strings.Contains(result, `"field":"logo_dark"`) || st.Branding() != before {
				t.Fatal("expected refusal naming logo_dark and no stored change")
			}
		} else if get := rig.do("", http.MethodGet, path, ""); get.Code != 200 || strings.TrimSpace(get.Body.String()) != result {
			t.Fatal("independent read differs from PATCH")
		}
		rows := memory.Events()[n:]
		if len(rows) != events {
			t.Fatalf("got %d events, want %d", len(rows), events)
		}
		for _, e := range rows {
			if e.ObjectKind != "setting" || e.ObjectID != "branding" || e.Result != auditlog.ResultOK || strings.Contains(fmt.Sprint(e), "data:image") {
				t.Fatal("invalid branding audit")
			}
		}
		return result
	}
	patch(`{"product_name":"Uncommitted","logo_dark":"`+dark+`"}`, 400, 0)
	const pair = `{"product_name":"","console_title":"","login_description":"","logo":"` + logo + `","logo_dark":"` + dark + `","theme_color":"","theme_mode":""}`
	if patch(`{"logo":"`+logo+`","logo_dark":"  `+dark+` "}`, 200, 1) != pair || patch(pair, 200, 0) != pair {
		t.Fatal("logo pair wire format differs")
	}
	// A client without a dark logo control always sends the main logo.
	if patch(`{"logo":"`+logo+`"}`, 200, 0) != pair {
		t.Fatal("resending the original logo cleared the dark logo")
	}
	patch(`{"logo":"`+dark+`"}`, 200, 1)
	if st.Branding() != (store.Branding{Logo: dark}) {
		t.Fatal("changing the main logo kept the previous dark logo")
	}
	if patch(pair, 200, 1) != pair {
		t.Fatal("replacing both logos dropped the new dark logo")
	}
	patch(`{"logo":"","logo_dark":"`+dark+`"}`, 400, 0)
	for _, bad := range []string{"https://example.com", "data:text/html;base64,AAAA", "data:image/jpeg;base64,", "data:image/svg+xml;base64,***", "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, brandingLogoMaxBytes+1))} {
		patch(`{"logo_dark":"`+bad+`"}`, 400, 0)
	}
	patch(`{"logo_dark":""}`, 200, 1)
	if st.Branding() != (store.Branding{Logo: logo}) {
		t.Fatal("clearing dark changed the main logo")
	}
	patch(`{"logo_dark":"`+dark+`"}`, 200, 1)
	patch(`{"product_name":"Name"}`, 200, 1)
	if st.Branding() != (store.Branding{Logo: logo, LogoDark: dark, ProductName: "Name"}) {
		t.Fatal("unrelated patch changed logos")
	}
	patch(`{"logo":" "}`, 200, 1)
	if st.Branding() != (store.Branding{ProductName: "Name"}) {
		t.Fatal("clearing main did not remove both logos")
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`
	maxLogo := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg+strings.Repeat(" ", brandingLogoMaxBytes-len(svg))))
	got := patch(`{"logo":"`+maxLogo+`","logo_dark":"`+maxLogo+`"}`, 200, 1)
	if patch(got, 200, 0) != got || st.Branding().Logo != maxLogo || st.Branding().LogoDark != maxLogo {
		t.Fatal("maximum logo pair did not round trip")
	}
}

func TestBrandingLogoContentType(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	const path = "/api/v1/branding"
	// Earlier versions accepted any nonempty bytes under an allowed MIME type.
	legacy := store.Branding{Logo: "data:image/png;base64,AQ==", LogoDark: "data:image/webp;base64,Ag=="}
	if err := st.SetBranding(legacy); err != nil {
		t.Fatal(err)
	}
	get := rig.do("", http.MethodGet, path, "")
	var read store.Branding
	if get.Code != 200 || json.Unmarshal(get.Body.Bytes(), &read) != nil || read != legacy {
		t.Fatal("could not read previously stored logos")
	}
	if rec := rig.do(rig.session, http.MethodPatch, path, get.Body.String()); rec.Code != 200 || st.Branding() != legacy {
		t.Fatal("unchanged previous values must round trip")
	}
	// The bytes every JPEG file starts with, then its JFIF marker.
	const jpeg = "data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/2Q=="
	if err := validBrandingLogo(jpeg); err != nil {
		t.Fatalf("a JPEG logo was refused: %v", err)
	}
	for _, field := range []string{"logo", "logo_dark"} {
		for _, invalid := range []string{"data:image/png;base64,Ag==", "data:image/webp;base64,AQ==", "data:image/jpeg;base64,UklGRhwAAABXRUJQVlA4TBAAAAAvAAAAAAfQ/+h//wMR0f8A"} {
			body := fmt.Sprintf(`{"product_name":"Uncommitted","%s":"%s"}`, field, invalid)
			rec := rig.do(rig.session, http.MethodPatch, path, body)
			result := rec.Body.String()
			if rec.Code != 400 || !strings.Contains(result, `"code":"FIELD_INVALID"`) || !strings.Contains(result, `"field":"`+field+`"`) {
				t.Fatalf("expected FIELD_INVALID naming %s, got HTTP %d", field, rec.Code)
			}
			if st.Branding() != legacy || len(memory.Events()) != 0 {
				t.Fatal("invalid logo changed the branding or audit log")
			}
		}
	}
}

// A row that does not decode reads as the default. Any save replaces it, even
// one that asks for the default.
func TestBrandingPatchRepairsCorruptValue(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	for _, step := range []struct {
		body string
		want store.Branding
	}{
		{`{"product_name":"Acme"}`, store.Branding{ProductName: "Acme"}},
		{`{"product_name":""}`, store.Branding{}},
	} {
		if err := st.SetSetting(store.SettingBranding, `{"product_name":`); err != nil {
			t.Fatal(err)
		}
		before := len(memory.Events())
		if rec := rig.do(rig.session, http.MethodPatch, "/api/v1/branding", step.body); rec.Code != http.StatusOK {
			t.Fatalf("patch %s = %d", step.body, rec.Code)
		}
		if raw := st.GetSetting(store.SettingBranding); !json.Valid([]byte(raw)) || st.Branding() != step.want {
			t.Fatalf("patch %s left %q", step.body, raw)
		}
		if n := len(memory.Events()) - before; n != 1 {
			t.Fatalf("patch %s recorded %d events, want one", step.body, n)
		}
	}
}
