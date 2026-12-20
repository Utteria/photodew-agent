// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/server"
)

func TestListenLoopbackEphemeralPortWriteback(t *testing.T) {
	reg := fonts.NewRegistry()
	srv := server.New("127.0.0.1:0", "ephemeral-test-token", reg, nil)

	ln, actualAddr, err := listenLoopback("127.0.0.1:0", srv)
	if err != nil {
		t.Fatalf("listenLoopback(127.0.0.1:0) failed: %v", err)
	}
	defer ln.Close()

	boundAddr := ln.Addr().String()
	_, portStr, err := net.SplitHostPort(boundAddr)
	if err != nil {
		t.Fatalf("SplitHostPort(%q) failed: %v", boundAddr, err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum <= 0 {
		t.Fatalf("expected ephemeral port > 0, got %q", portStr)
	}
	if actualAddr != boundAddr {
		t.Errorf("expected returned actualAddr=%q, got %q", boundAddr, actualAddr)
	}
	if srv.Addr != boundAddr {
		t.Errorf("expected srv.Addr=%q after listenLoopback writeback, got %q", boundAddr, srv.Addr)
	}

	h := srv.Handler()

	// 1. Assigned ephemeral 127.0.0.1:<port> with local GUI Origin must be accepted (200)
	reqOK := httptest.NewRequest(http.MethodGet, "http://"+boundAddr+"/api/status", nil)
	reqOK.Host = boundAddr
	reqOK.Header.Set("Origin", "http://"+boundAddr)
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for assigned ephemeral Host %q, got %d (%s)", boundAddr, recOK.Code, recOK.Body.String())
	}
	var status struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode /api/status: %v", err)
	}
	if status.Endpoint != "http://"+boundAddr {
		t.Errorf("expected /api/status endpoint=%q, got %q", "http://"+boundAddr, status.Endpoint)
	}

	// 2. Mismatched port must be rejected with 403 Forbidden
	wrongPort := portNum + 1
	if wrongPort > 65535 {
		wrongPort = portNum - 1
	}
	wrongHost := "127.0.0.1:" + strconv.Itoa(wrongPort)
	reqBad := httptest.NewRequest(http.MethodGet, "http://"+wrongHost+"/api/status", nil)
	reqBad.Host = wrongHost
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched port Host %q, got %d", wrongHost, recBad.Code)
	}
}
