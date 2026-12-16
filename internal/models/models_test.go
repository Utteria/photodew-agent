// SPDX-License-Identifier: MIT
package models

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func waitJobDone(t *testing.T, m *Manager, jobID string) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := m.GetJob(jobID)
		if ok && (j.State == "completed" || j.State == "failed" || j.State == "cancelled") {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish in time", jobID)
	return Job{}
}

func TestDownloadVerifyReadAndRemove(t *testing.T) {
	payload := []byte("fake-onnx-model-binary-content-for-testing")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	tamper := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/u2netp.onnx" {
			http.NotFound(w, r)
			return
		}
		if tamper {
			_, _ = w.Write([]byte("corrupted-bytes"))
			return
		}
		_, _ = w.Write(payload)
	}))
	defer ts.Close()

	m := NewManager(t.TempDir())
	m.baseURL = ts.URL + "/"
	m.client = ts.Client()
	// Override expected hash/size for fast test payload
	spec := m.byID["u2netp"]
	spec.Bytes = int64(len(payload))
	spec.SHA256 = validHash
	m.byID["u2netp"] = spec
	m.specs[0] = spec

	// 1. Tampered payload must fail closed and leave model uninstalled
	tamper = true
	jBad, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	jBad = waitJobDone(t, m, jBad.ID)
	if jBad.State != "failed" || jBad.Error == nil || jBad.Error.Code != "CHECKSUM_MISMATCH" {
		t.Fatalf("expected CHECKSUM_MISMATCH failure, got %+v", jBad)
	}
	if _, _, ok := m.ReadModelFile("u2netp"); ok {
		t.Fatal("tampered model must not be readable")
	}

	// 2. Valid payload must succeed, verify SHA-256, and be readable
	tamper = false
	jOk, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatalf("StartDownload valid failed: %v", err)
	}
	jOk = waitJobDone(t, m, jOk.ID)
	if jOk.State != "completed" || jOk.Progress != 1 {
		t.Fatalf("expected completed job, got %+v", jOk)
	}
	gotBytes, info, ok := m.ReadModelFile("u2netp")
	if !ok || !bytes.Equal(gotBytes, payload) || !info.Installed {
		t.Fatalf("expected valid installed model bytes, ok=%v info=%+v", ok, info)
	}

	// 3. Remove must delete model cleanly
	removed, err := m.Remove("u2netp")
	if err != nil || !removed {
		t.Fatalf("expected Remove=true, got removed=%v err=%v", removed, err)
	}
	if _, _, ok := m.ReadModelFile("u2netp"); ok {
		t.Fatal("removed model must not be readable")
	}
}
