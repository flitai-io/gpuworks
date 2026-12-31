package liveexpand

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Mount registers the live-expansion endpoints on mux. Mutating calls (/adopt,
// /promote) are serialized under an internal mutex so concurrent invocations
// cannot race.
func Mount(mux *http.ServeMux, hooks Hooks) {
	if mux == nil || hooks == nil {
		return
	}
	var opMu sync.Mutex
	mux.HandleFunc("/expand/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, hooks.Capabilities(r.Context()))
	})
	mux.HandleFunc("/expand/adopt", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req AdoptRequest
		if err := decodeStrictJSON(w, r.Body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
			return
		}
		req.Listen = strings.TrimSpace(req.Listen)
		req.PublicURL = strings.TrimSpace(req.PublicURL)
		req.DatabaseAddress = strings.TrimSpace(req.DatabaseAddress)
		req.StorageTier = strings.TrimSpace(req.StorageTier)
		req.BackupImagePath = strings.TrimSpace(req.BackupImagePath)
		if req.Listen == "" || req.PublicURL == "" || req.DatabaseAddress == "" {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "listen, public_url, and database_address are required")
			return
		}
		opMu.Lock()
		defer opMu.Unlock()
		resp, err := hooks.Adopt(r.Context(), req)
		if err != nil {
			writeHookError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
	mux.HandleFunc("/expand/promote", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req PromoteRequest
		if r.Body != nil {
			if err := decodeStrictJSONAllowEmpty(w, r.Body, &req); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
				return
			}
		}
		opMu.Lock()
		defer opMu.Unlock()
		resp, err := hooks.Promote(r.Context(), req)
		if err != nil {
			writeHookError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
}

// WriteBackupImage atomically writes a live consistent SQLite snapshot image
// to path without overwriting an existing file or following symlinks.
func WriteBackupImage(path string, image []byte) (int64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, errors.New("backup image path is required")
	}
	if len(image) == 0 {
		return 0, errors.New("backup image is empty")
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return 0, fmt.Errorf("backup image path must be absolute: %s", path)
	}
	if _, err := os.Lstat(clean); err == nil {
		return 0, fmt.Errorf("backup image path already exists: %s", clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	dir := filepath.Dir(clean)
	if info, err := os.Lstat(dir); err != nil {
		return 0, err
	} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("backup image parent must be a real directory: %s", dir)
	}
	tmp, err := os.CreateTemp(dir, ".gpuworks-expand-snapshot-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := func(cause error) (int64, error) {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return 0, cause
	}
	if err := tmp.Chmod(0o600); err != nil {
		return cleanup(err)
	}
	n, err := tmp.Write(image)
	if err != nil {
		return cleanup(err)
	}
	if err := tmp.Sync(); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Link(tmpPath, clean); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	_ = os.Remove(tmpPath)
	if parent, err := os.Open(dir); err == nil {
		_ = parent.Sync()
		_ = parent.Close()
	}
	return int64(n), nil
}

func decodeStrictJSON(w http.ResponseWriter, body io.ReadCloser, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func decodeStrictJSONAllowEmpty(w http.ResponseWriter, body io.ReadCloser, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(http.MaxBytesReader(w, body, 16<<10), 16<<10))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

// WriteJSON encodes payload as no-store JSON with status.
func WriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSON(w http.ResponseWriter, status int, payload any) { WriteJSON(w, status, payload) }

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, ErrorBody{Code: code, Error: message})
}

func writeHookError(w http.ResponseWriter, err error) {
	var se *StatusError
	if errors.As(err, &se) && se.Status >= 400 && se.Status < 600 {
		writeError(w, se.Status, se.Code, se.Error())
		return
	}
	if errors.Is(err, ErrUnavailable) {
		writeError(w, http.StatusConflict, "LIVE_EXPAND_UNAVAILABLE", err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, "LIVE_EXPAND_FAILED", err.Error())
}
