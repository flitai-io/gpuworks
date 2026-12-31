package api

import (
	"compress/gzip"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestBrandingConditionalRead(t *testing.T) {
	st, _ := auditedStore(t)
	rig := newTokenRigOn(t, st)
	logo := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg">`+strings.Repeat("<g/>", 2000)+`</svg>`))
	if err := st.SetBranding(store.Branding{Logo: logo}); err != nil {
		t.Fatal(err)
	}
	// Anonymous, as the sign-in page reads it.
	get := func(header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/branding", nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Add(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		rig.h.ServeHTTP(rec, req)
		return rec
	}
	first := get()
	etag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || etag == "" || first.Header().Get("Cache-Control") != "no-cache" || first.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("first read = %d %v", first.Code, first.Header())
	}
	for _, match := range []string{etag, strings.TrimPrefix(etag, "W/"), `"other", ` + etag, "*"} {
		for _, encoding := range []string{"", "gzip"} {
			rec := get("If-None-Match", match, "Accept-Encoding", encoding)
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag {
				t.Fatalf("If-None-Match %s (%s) = %d with %d bytes", match, encoding, rec.Code, rec.Body.Len())
			}
		}
	}
	if rec := get("If-None-Match", `"other"`, "If-None-Match", etag); rec.Code != http.StatusNotModified {
		t.Fatalf("a tag on the second If-None-Match line = %d", rec.Code)
	}
	if rec := get("If-None-Match", `"other"`); rec.Code != http.StatusOK || rec.Body.String() != first.Body.String() {
		t.Fatalf("a stale tag = %d", rec.Code)
	}

	packed := get("Accept-Encoding", "gzip")
	if packed.Header().Get("Content-Encoding") != "gzip" || packed.Body.Len() >= first.Body.Len()/2 {
		t.Fatalf("compressed read = %d bytes of %d, %v", packed.Body.Len(), first.Body.Len(), packed.Header())
	}
	zr, err := gzip.NewReader(packed.Body)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(zr); err != nil || string(body) != first.Body.String() {
		t.Fatalf("the compressed answer differs: %v", err)
	}

	for _, body := range []string{`{"product_name":"Acme"}`, `{"theme_color":"amber"}`, `{"theme_mode":"dark"}`, `{"logo":""}`} {
		if rec := rig.do(rig.session, http.MethodPatch, "/api/v1/branding", body); rec.Code != http.StatusOK {
			t.Fatalf("save %s = %d", body, rec.Code)
		}
		rec := get("If-None-Match", etag)
		if rec.Code != http.StatusOK || rec.Header().Get("ETag") == etag {
			t.Fatalf("read after saving %s = %d, want the new branding", body, rec.Code)
		}
		etag = rec.Header().Get("ETag")
	}
}
