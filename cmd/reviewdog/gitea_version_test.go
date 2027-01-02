package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGiteaClient_serverVersion(t *testing.T) {
	tests := []struct {
		version string
		wantErr bool
	}{
		{version: "1.17.0"},
		{version: "1.17.0-rc1"},
		{version: "1.25.3"},
		{version: "1.26.0+dev-12-g0123456789"},
		{version: "1.26.0-rc0"},
		{version: "17.0.5+gitea-1.22.0"},
		{version: "18.0.0-dev-447-028734c00e+gitea-1.22.0"},
		{version: "1.16.9", wantErr: true},
		{version: "1.16.0-rc1", wantErr: true},
		{version: "not a version", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/version" {
					t.Errorf("unexpected request: %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"version":%q}`, tt.version)
			}))
			defer ts.Close()

			_, err := giteaClient(t.Context(), ts.URL, "token")
			if gotErr := err != nil; gotErr != tt.wantErr {
				t.Errorf("giteaClient() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
