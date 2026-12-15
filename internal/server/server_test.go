// SPDX-License-Identifier: MIT
package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Utteria/photodew-agent/internal/fonts"
)

func TestOriginAllowlistAndTokenAuth(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "test-secret-token", reg, nil)
	handler := srv.Handler()

	// 1. Disallowed origin must be rejected (403)
	req := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"1","method":"agent.hello","params":{}}`))
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("X-Photoia-Token", "test-secret-token")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", rec.Code)
	}

	// 2. Non-font RPC without token from photodew.com must still be rejected (401)
	req = httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"2","method":"agent.fs.write","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token for privileged rpc, got %d", rec.Code)
	}

	// 3. Trusted origin read-only hello/fonts succeeds automatically without manual token
	req = httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewBufferString(`{"id":"3","method":"agent.hello","params":{}}`))
	req.Header.Set("Origin", "https://photodew.com")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for trusted origin hello, got %d", rec.Code)
	}
	var reply rpcReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Error != nil {
		t.Fatalf("unexpected rpc error: %+v", reply.Error)
	}
}

func TestCustomFontDirAddAndRemove(t *testing.T) {
	tmpDir := t.TempDir()
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "test-token", reg, nil)
	h := srv.Handler()

	// Add custom directory
	addBody := strings.NewReader(`{"path":` + `"` + strings.ReplaceAll(tmpDir, `\`, `\\`) + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/font-dirs", addBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 adding custom dir, got %d: %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, d := range reg.CustomDirs() {
		if d == tmpDir {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected %s in custom dirs, got %v", tmpDir, reg.CustomDirs())
	}

	// Remove custom directory
	delBody := strings.NewReader(`{"path":` + `"` + strings.ReplaceAll(tmpDir, `\`, `\\`) + `"}`)
	req = httptest.NewRequest(http.MethodDelete, "/api/font-dirs", delBody)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 removing custom dir, got %d", rec.Code)
	}
	for _, d := range reg.CustomDirs() {
		if d == tmpDir {
			t.Fatalf("expected %s removed from custom dirs", tmpDir)
		}
	}
}

func TestLocalDashboardAPIIsolation(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := New("127.0.0.1:43123", "secret-token-xyz", reg, nil)
	h := srv.Handler()

	// External origin (even photodew.com) must NOT read local dashboard /api/status (which exposes token)
	for _, blocked := range []string{"https://photodew.com", "https://evil.example.com", "http://localhost:3000"} {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		req.Header.Set("Origin", blocked)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for /api/status from %s, got %d", blocked, rec.Code)
		}
	}

	// Same-origin (empty Origin), local loopback addr, and Wails origin must succeed
	for _, allowed := range []string{"", "http://127.0.0.1:43123", "wails://wails.localhost"} {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		if allowed != "" {
			req.Header.Set("Origin", allowed)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for /api/status from %q, got %d", allowed, rec.Code)
		}
	}

	// /api/open-url must reject non-https URLs
	for _, bad := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://example.com"} {
		req := httptest.NewRequest(http.MethodPost, "/api/open-url", strings.NewReader(`{"url":"`+bad+`"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for /api/open-url %q, got %d", bad, rec.Code)
		}
	}

	// /api/downloads/import must reject paths outside ~/Downloads
	req := httptest.NewRequest(http.MethodPost, "/api/downloads/import", strings.NewReader(`{"path":"/etc/passwd"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for path outside Downloads, got %d", rec.Code)
	}
}
