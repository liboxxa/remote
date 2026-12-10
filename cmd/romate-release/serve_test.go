package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPublicReleaseFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"latest.rmu", "Romate-0.1.16-x64.msi", "release-key.pem"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	handler := releaseHandler(root)
	for _, tc := range []struct {
		method, path, requestRange, cache string
		status                            int
	}{
		{"GET", "latest.rmu", "", "no-store", http.StatusOK},
		{"HEAD", "Romate-0.1.16-x64.msi", "", "public, max-age=31536000, immutable", http.StatusOK},
		{"GET", "", "", "", http.StatusNotFound},
		{"GET", "release-key.pem", "", "", http.StatusNotFound},
		{"GET", "%2e%2e/release-key.pem", "", "", http.StatusNotFound},
		{"GET", "latest.rmu?token=ignored", "", "", http.StatusNotFound},
		{"POST", "latest.rmu", "", "", http.StatusMethodNotAllowed},
		{"GET", "Romate-0.1.16-x64.msi", "bytes=0-0,0-0", "", http.StatusRequestedRangeNotSatisfiable},
	} {
		r := httptest.NewRequest(tc.method, releasePath+tc.path, nil)
		if tc.requestRange != "" {
			r.Header.Set("Range", tc.requestRange)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s %s: status %d, cache %q", tc.method, tc.path, w.Code, w.Header().Get("Cache-Control"))
		}
		if tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Errorf("HEAD returned a body")
		}
	}
}
