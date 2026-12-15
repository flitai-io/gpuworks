package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const oversizedCatalogExactPackageBytes = "compressed inference catalog package exceeds 16777216 bytes"

// TestOversizedCatalogPackageIsRejectedBeforePersistence exercises the strict
// import and preflight callers plus the tolerant official reader with the
// end-of-tar exact-limit package. Every path must report the size limit without
// writing a package or catalog row.
func TestOversizedCatalogPackageIsRejectedBeforePersistence(t *testing.T) {
	archive := exactOversizedCatalogArchive(t)
	tests := []struct {
		name   string
		status int
		call   func(h *apiHandlers, archive []byte) (int, string)
	}{
		{
			name:   "strict import",
			status: http.StatusBadRequest,
			call: func(h *apiHandlers, archive []byte) (int, string) {
				recorder := httptest.NewRecorder()
				h.importInferenceTemplates(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/inference-templates/import", bytes.NewReader(archive)))
				return recorder.Code, recorder.Body.String()
			},
		},
		{
			name:   "preflight",
			status: http.StatusOK,
			call: func(h *apiHandlers, archive []byte) (int, string) {
				recorder := httptest.NewRecorder()
				h.evaluateInferenceTemplates(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/inference-templates/evaluate", bytes.NewReader(archive)))
				return recorder.Code, recorder.Body.String()
			},
		},
		{
			name:   "tolerant official",
			status: http.StatusBadRequest,
			call: func(h *apiHandlers, archive []byte) (int, string) {
				recorder := httptest.NewRecorder()
				h.applyOfficialInferenceCatalog(recorder, archive)
				return recorder.Code, recorder.Body.String()
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			handler, database, root := newOversizedCatalogHandler(t)
			status, body := test.call(handler, archive)
			if status != test.status || !strings.Contains(body, oversizedCatalogExactPackageBytes) {
				t.Fatalf("status/body=%d %s, want %d containing %q", status, body, test.status, oversizedCatalogExactPackageBytes)
			}
			entries, err := filepath.Glob(filepath.Join(root, "*"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("package storage was written: %v err=%v", entries, err)
			}
			models, err := database.ListInferenceModels()
			if err != nil || len(models) != 0 {
				t.Fatalf("catalog rows were written: %+v err=%v", models, err)
			}
		})
	}
}

func newOversizedCatalogHandler(t *testing.T) (*apiHandlers, *store.Store, string) {
	t.Helper()
	database, err := store.Open(filepath.Join(t.TempDir(), "catalog.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	root := filepath.Join(t.TempDir(), "packages")
	packageStore, err := packages.New(root)
	if err != nil {
		t.Fatal(err)
	}
	return &apiHandlers{d: Deps{Store: database, CatalogPackages: packageStore}}, database, root
}

// exactOversizedCatalogArchive is the reviewer's Go 1.26.11 reproduction: the
// reader's 16 MiB plus one cutoff lands after the two tar end blocks and just
// before gzip's final empty DEFLATE block. The complete gzip is 16,777,230
// bytes.
func exactOversizedCatalogArchive(t *testing.T) []byte {
	t.Helper()
	const (
		blobSize     = 16_774_144
		wantGzipSize = 16_777_230
	)
	var archive bytes.Buffer
	gz, err := gzip.NewWriterLevel(&archive, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	gz.Header.Name = strings.Repeat("n", 246)
	gz.Header.ModTime = time.Unix(0, 0).UTC()
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)
	header := &tar.Header{
		Name:     "blob.bin",
		Mode:     0o644,
		Size:     blobSize,
		ModTime:  time.Unix(0, 0).UTC(),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatUSTAR,
	}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(make([]byte, blobSize)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if archive.Len() != wantGzipSize {
		t.Fatalf("fixture archive is %d bytes, want %d", archive.Len(), wantGzipSize)
	}
	return archive.Bytes()
}
