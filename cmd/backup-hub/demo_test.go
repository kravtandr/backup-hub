package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDemoCredentialsStayOnLoopbackConsole(t *testing.T) {
	const host = "127.0.0.1:18787"
	for _, tc := range []struct {
		name, path, host, origin, console string
		want                              int
	}{
		{"asset", "/", host, "", "", 200},
		{"console", "/v1/status", host, "http://" + host, "console", 200},
		{"no console header", "/v1/status", host, "", "", 403},
		{"foreign origin", "/v1/status", host, "https://other.invalid", "console", 403},
		{"foreign host", "/v1/status", "other.invalid", "", "console", 403},
		{"opaque origin", "/v1/status", host, "null", "console", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.want != 200 {
					t.Fatal("disallowed request reached console")
				}
				want := ""
				if tc.path != "/" {
					want = "Bearer synthetic"
				}
				if r.Header.Get("Authorization") != want || w.Header().Get("X-Backup-Hub-Demo") != "1" {
					t.Fatal("unexpected credentials or demo marker")
				}
				w.WriteHeader(200)
			})
			req := httptest.NewRequest("GET", tc.path, nil)
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("X-Backup-Hub", tc.console)
			rec := httptest.NewRecorder()
			demoAccess(next, host, "synthetic").ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("HTTP %d, want %d", rec.Code, tc.want)
			}
		})
	}
}
