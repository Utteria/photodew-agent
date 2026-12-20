// SPDX-License-Identifier: MIT
package models

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func buildTestTgz(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range entries {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRuntimeDownloadSHA256MismatchAborts(t *testing.T) {
	// Verify all supported platforms have pinned 64-hex SHA-256 digests
	for _, plat := range []string{"darwin-arm64", "darwin-x64", "linux-x64", "linux-arm64", "win-x64", "win-arm64"} {
		h := runtimeSHA256[plat]
		if len(h) != 64 {
			t.Fatalf("expected 64-char SHA-256 for %s, got %q", plat, h)
		}
	}

	tamperedTgz := buildTestTgz(t, map[string][]byte{
		"onnxruntime-osx-arm64-1.23.1/lib/libonnxruntime.1.23.1.dylib": []byte("tampered-dylib-bytes"),
	})

	m := NewManager(t.TempDir())
	m.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(tamperedTgz)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	spec, err := platformSpecFor("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	destDir := filepath.Join(t.TempDir(), "rt")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.downloadAndExtractRuntime(context.Background(), spec, destDir); err == nil {
		t.Fatal("expected runtime download with mismatched SHA-256 to fail closed")
	}
	if _, err := os.Stat(filepath.Join(destDir, spec.primaryLib)); !os.IsNotExist(err) {
		t.Fatalf("tampered runtime library must not be extracted into destDir, stat err=%v", err)
	}
}

func TestRuntimeExtract256MiBCapAndZipSlip(t *testing.T) {
	spec, err := platformSpecFor("darwin", "arm64")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Tar-slip path traversal must be rejected
	slipTgz := buildTestTgz(t, map[string][]byte{
		"../libonnxruntime.1.23.1.dylib": []byte("evil-dylib"),
	})
	slipPath := filepath.Join(t.TempDir(), "slip.tgz")
	if err := os.WriteFile(slipPath, slipTgz, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractRuntimeTgz(slipPath, spec, t.TempDir()); err == nil {
		t.Fatal("expected tar-slip archive entry to be rejected")
	}

	// 2. 256 MiB total extracted byte cap in tgz (compressible zero bomb: 260 MiB)
	bombPath := filepath.Join(t.TempDir(), "bomb.tgz")
	bf, err := os.Create(bombPath)
	if err != nil {
		t.Fatal(err)
	}
	gw, _ := gzip.NewWriterLevel(bf, gzip.BestSpeed)
	tw := tar.NewWriter(gw)
	const bombSize = 260 << 20
	if err := tw.WriteHeader(&tar.Header{
		Name:     "onnxruntime/lib/libonnxruntime.1.23.1.dylib",
		Mode:     0o755,
		Size:     bombSize,
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	zeroChunk := make([]byte, 1<<20)
	for i := 0; i < 260; i++ {
		if _, err := tw.Write(zeroChunk); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	_ = bf.Close()

	destDir := t.TempDir()
	if err := extractRuntimeTgz(bombPath, spec, destDir); err == nil {
		t.Fatal("expected >256 MiB runtime tgz archive to be rejected")
	}

	// 3. Zip-slip & 256 MiB cap in zip
	winSpec, err := platformSpecFor("windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	zipSlipPath := filepath.Join(t.TempDir(), "slip.zip")
	zf, err := os.Create(zipSlipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	wEntry, _ := zw.Create("../onnxruntime.dll")
	_, _ = wEntry.Write([]byte("evil"))
	_ = zw.Close()
	_ = zf.Close()
	if err := extractRuntimeZip(zipSlipPath, winSpec, t.TempDir()); err == nil {
		t.Fatal("expected zip-slip runtime archive to be rejected")
	}
}

func TestTamperedOnDiskModelRejectedBeforeInference(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)
	// Write tampered bytes to on-disk u2netp.onnx
	if err := os.WriteFile(filepath.Join(dir, "u2netp.onnx"), []byte("tampered-onnx-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	rgba := make([]byte, 4*4*4)
	meta, err := m.Artifacts.PutRGBA(rgba, 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	j, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err == nil {
		m.CancelJob(j.ID)
		t.Fatalf("expected StartInfer to reject tampered on-disk .onnx model before inference")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "sha-256") && !strings.Contains(strings.ToLower(err.Error()), "checksum") {
		t.Fatalf("expected checksum error for tampered on-disk model, got: %v", err)
	}
}

func TestModelDownloadEnforcesSizeLimit(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := bytes.Repeat([]byte("A"), 256*1024)
		// Stream 2 MiB for a spec whose declared size is 16 bytes (cap = 16 + 1 MiB)
		for i := 0; i < 8; i++ {
			_, _ = w.Write(chunk)
		}
	}))
	defer ts.Close()

	m := NewManager(t.TempDir())
	m.baseURL = ts.URL + "/"
	m.client = ts.Client()
	spec := m.byID["u2netp"]
	spec.Bytes = 16
	m.byID["u2netp"] = spec
	m.specs[0] = spec

	j, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatal(err)
	}
	j = waitJobDone(t, m, j.ID)
	if j.State != "failed" || j.Error == nil || j.Error.Code != "SIZE_LIMIT_EXCEEDED" {
		t.Fatalf("expected SIZE_LIMIT_EXCEEDED failure, got %+v", j)
	}
}
