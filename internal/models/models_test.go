// SPDX-License-Identifier: MIT
package models

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waitJobDone(t *testing.T, m *Manager, jobID string) Job {
	t.Helper()
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := m.GetJob(jobID)
		if ok && (j.State == "completed" || j.State == "failed" || j.State == "cancelled") {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	j, _ := m.GetJob(jobID)
	t.Fatalf("job %s did not finish in time (last state=%+v)", jobID, j)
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

func TestPreprocessTensorAndArtifacts(t *testing.T) {
	store := NewArtifactStore()
	if _, err := store.PutRGBA([]byte{1, 2, 3}, 2, 2); err == nil {
		t.Fatal("expected mismatch error for truncated RGBA buffer")
	}
	rgba := make([]byte, 8*6*4)
	for i := 0; i < len(rgba); i += 4 {
		rgba[i] = 200
		rgba[i+1] = 100
		rgba[i+2] = 50
		rgba[i+3] = 255
	}
	meta, err := store.PutRGBA(rgba, 8, 6)
	if err != nil || meta.Bytes != len(rgba) || meta.ArtifactID == "" {
		t.Fatalf("PutRGBA failed: meta=%+v err=%v", meta, err)
	}
	art, ok := store.Get(meta.ArtifactID)
	if !ok || art.Width != 8 || art.Height != 6 {
		t.Fatalf("Get failed: ok=%v art=%+v", ok, art.ArtifactMeta)
	}

	tensor := PreprocessRGBA(rgba, 8, 6, 4, 4)
	if len(tensor) != 3*4*4 {
		t.Fatalf("unexpected tensor len: %d", len(tensor))
	}
	out := make([]float32, 4*4)
	out[0] = 0.0
	out[15] = 1.0
	mask := TensorToMask(out, 4, 4, 8, 6)
	if len(mask) != 8*6 {
		t.Fatalf("unexpected mask len: %d", len(mask))
	}
	if mask[0] != 0 || mask[len(mask)-1] != 255 {
		t.Fatalf("expected normalized 0..255 endpoints, got %d..%d", mask[0], mask[len(mask)-1])
	}
}

func TestCancelJobReturnsJobSnapshot(t *testing.T) {
	blockCh := make(chan struct{})
	defer close(blockCh)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-blockCh:
		case <-r.Context().Done():
		}
	}))
	defer ts.Close()

	m := NewManager(t.TempDir())
	m.baseURL = ts.URL + "/"
	m.client = ts.Client()
	job, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	cancelledJob, ok := m.CancelJob(job.ID)
	if !ok {
		t.Fatalf("expected CancelJob to return true for active job %s", job.ID)
	}
	if cancelledJob.ID != job.ID || cancelledJob.State != "cancelled" {
		t.Fatalf("expected cancelled job snapshot, got %+v", cancelledJob)
	}
}

func TestRealLocalONNXInferenceFromR2(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live R2 ONNX inference test in -short mode")
	}
	cacheDir := filepath.Join(os.TempDir(), "photodew-agent-test-onnx-cache")
	m := NewManager(cacheDir)
	var dlJob Job
	for attempt := 0; attempt < 2; attempt++ {
		var err error
		dlJob, err = m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatalf("StartDownload u2netp failed: %v", err)
		}
		dlJob = waitJobDone(t, m, dlJob.ID)
		if dlJob.State == "completed" {
			break
		}
	}
	if dlJob.State != "completed" {
		t.Fatalf("u2netp download failed: %+v (err=%+v)", dlJob, dlJob.Error)
	}

	// Build a 64x64 RGBA test image with a bright centered subject on dark background
	w, h := 64, 64
	rgba := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := (y*w + x) * 4
			if x >= 16 && x < 48 && y >= 16 && y < 48 {
				rgba[idx], rgba[idx+1], rgba[idx+2], rgba[idx+3] = 240, 210, 180, 255
			} else {
				rgba[idx], rgba[idx+1], rgba[idx+2], rgba[idx+3] = 20, 24, 30, 255
			}
		}
	}
	meta, err := m.Artifacts.PutRGBA(rgba, w, h)
	if err != nil {
		t.Fatalf("PutRGBA failed: %v", err)
	}

	infJob, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatalf("StartInfer failed: %v", err)
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := m.GetJob(infJob.ID)
		if ok && (j.State == "completed" || j.State == "failed" || j.State == "cancelled") {
			infJob = j
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if infJob.State != "completed" {
		t.Fatalf("expected completed inference job, got %+v", infJob)
	}
	res, ok := infJob.Result.(*InferResult)
	if !ok || res == nil || res.Width != w || res.Height != h || res.ArtifactID == "" {
		t.Fatalf("unexpected inference result: %#v", infJob.Result)
	}
	maskArt, ok := m.Artifacts.Get(res.ArtifactID)
	if !ok || len(maskArt.Data) != w*h {
		t.Fatalf("expected %d-byte mask artifact, got ok=%v len=%d", w*h, ok, len(maskArt.Data))
	}
}
