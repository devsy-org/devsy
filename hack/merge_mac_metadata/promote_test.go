package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPromoteToBeta(t *testing.T) {
	tests := []struct {
		name      string
		published string
		status    int
		promoted  bool
		fails     bool
	}{
		{name: "newer than the beta", published: "1.34.0-beta.2", status: 200, promoted: true},
		{name: "same version", published: "1.34.0", status: 200, promoted: true},
		{name: "older than the beta", published: "1.35.0-beta.1", status: 200},
		{name: "no beta yet", status: 404, promoted: true},
		{name: "feed unavailable", status: 500, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(
				func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tt.status)
					_, _ = w.Write([]byte("version: " + tt.published + "\n"))
				}))
			defer server.Close()
			dir := t.TempDir()
			manifest := []byte("version: 1.34.0\n")
			if err := os.WriteFile(filepath.Join(dir, "latest.yml"), manifest, 0o600); err != nil {
				t.Fatal(err)
			}

			err := promoteToBeta(context.Background(), dir, server.URL)

			if (err != nil) != tt.fails {
				t.Fatalf("error = %v", err)
			}
			_, statErr := os.Stat(filepath.Join(dir, "beta.yml"))
			if (statErr == nil) != tt.promoted {
				t.Fatalf("promoted = %v, want %v", statErr == nil, tt.promoted)
			}
		})
	}
}
