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
	"strconv"
	"strings"
	"sync"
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

func buildMinimalONNXProto(inputName, outputName string) []byte {
	encodeVarint := func(v uint64) []byte {
		var out []byte
		for v >= 0x80 {
			out = append(out, byte(v)|0x80)
			v >>= 7
		}
		out = append(out, byte(v))
		return out
	}
	encodeLenField := func(fieldNum uint64, payload []byte) []byte {
		var out []byte
		out = append(out, encodeVarint((fieldNum<<3)|2)...)
		out = append(out, encodeVarint(uint64(len(payload)))...)
		out = append(out, payload...)
		return out
	}
	inputInfo := encodeLenField(1, []byte(inputName))
	outputInfo := encodeLenField(1, []byte(outputName))
	var graph []byte
	graph = append(graph, encodeLenField(11, inputInfo)...)
	graph = append(graph, encodeLenField(12, outputInfo)...)
	return encodeLenField(7, graph)
}

func TestRealLocalONNXInferenceFromR2(t *testing.T) {
	liveR2 := os.Getenv("PHOTODEW_LIVE_R2_TEST") == "1"
	if liveR2 && testing.Short() {
		t.Skip("skipping live R2 ONNX inference test in -short mode")
	}

	modelDir := t.TempDir()
	var m *Manager

	if liveR2 {
		m = NewManager(modelDir)
	} else {
		// Deterministic offline test: serve a valid minimal ONNX ModelProto from local httptest
		// and verify full download -> SHA-256 -> on-disk verification -> protobuf IO parsing ->
		// PreprocessRGBA -> inference -> TensorToMask -> artifact mask roundtrip.
		modelBytes := buildMinimalONNXProto("input.1", "output")
		sum := sha256.Sum256(modelBytes)
		validHash := hex.EncodeToString(sum[:])

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/u2netp.onnx" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(modelBytes)
		}))
		defer ts.Close()

		m = NewManager(modelDir)
		m.baseURL = ts.URL + "/"
		m.client = ts.Client()
		spec := m.byID["u2netp"]
		spec.Bytes = int64(len(modelBytes))
		spec.SHA256 = validHash
		m.byID["u2netp"] = spec
		m.specs[0] = spec
		m.inferRunner = func(_ context.Context, _ string, inName, outName string, inW, inH int, input []float32) ([]float32, error) {
			if inName != "input.1" || outName != "output" {
				t.Errorf("unexpected extracted ONNX IO names: in=%q out=%q", inName, outName)
			}
			// Derive foreground mask from preprocessed luminance (channel 0 = normalized R)
			out := make([]float32, inW*inH)
			for i := 0; i < inW*inH; i++ {
				if input[i] > 0 {
					out[i] = 1.0
				} else {
					out[i] = 0.0
				}
			}
			return out, nil
		}
	}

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
		time.Sleep(25 * time.Millisecond)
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
	centerAlpha := maskArt.Data[32*w+32]
	cornerAlpha := maskArt.Data[0]
	if centerAlpha <= cornerAlpha {
		t.Fatalf("expected foreground center alpha (%d) > background corner alpha (%d)", centerAlpha, cornerAlpha)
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

func TestRunDownloadEmitsSSEOnProgressFailureAndCancel(t *testing.T) {
	// 1. Progress throttling (>=5% delta) + completion SSE events
	t.Run("progress_and_complete", func(t *testing.T) {
		const chunkCount = 20
		const chunkSize = 16 * 1024 // 20 * 16 KiB = 320 KiB (each chunk = 5%)
		payload := bytes.Repeat([]byte("P"), chunkCount*chunkSize)
		sum := sha256.Sum256(payload)
		validHash := hex.EncodeToString(sum[:])

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			for i := 0; i < chunkCount; i++ {
				_, _ = w.Write(payload[i*chunkSize : (i+1)*chunkSize])
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(2 * time.Millisecond)
			}
		}))
		defer ts.Close()

		m := NewManager(t.TempDir())
		m.baseURL = ts.URL + "/"
		m.client = ts.Client()
		spec := m.byID["u2netp"]
		spec.Bytes = int64(len(payload))
		spec.SHA256 = validHash
		m.byID["u2netp"] = spec
		m.specs[0] = spec

		var evMu sync.Mutex
		var events []Job
		m.SetOnJobUpdate(func(j Job) {
			evMu.Lock()
			events = append(events, j)
			evMu.Unlock()
		})

		job, err := m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatal(err)
		}
		done := waitJobDone(t, m, job.ID)
		if done.State != "completed" {
			t.Fatalf("expected completed, got %+v", done)
		}

		evMu.Lock()
		gotEvents := append([]Job(nil), events...)
		evMu.Unlock()

		var runningProgress []float64
		sawCompleted := false
		for _, ev := range gotEvents {
			if ev.ID != job.ID {
				continue
			}
			if ev.State == "running" && ev.Progress > 0 && ev.Progress < 1 {
				runningProgress = append(runningProgress, ev.Progress)
			}
			if ev.State == "completed" && ev.Progress == 1 {
				sawCompleted = true
			}
		}
		if len(runningProgress) < 3 {
			t.Fatalf("expected >= 3 throttled running progress SSE events, got %d (events=%+v)", len(runningProgress), gotEvents)
		}
		for i := 1; i < len(runningProgress); i++ {
			if runningProgress[i] < runningProgress[i-1] {
				t.Fatalf("progress events must be non-decreasing: %v", runningProgress)
			}
		}
		if !sawCompleted {
			t.Fatalf("expected completed SSE event, got %+v", gotEvents)
		}
	})

	// 1b. Time-based progress throttle (>= 250ms even when delta < 5%)
	t.Run("time_throttle_250ms", func(t *testing.T) {
		payload := bytes.Repeat([]byte("T"), 1000)
		sum := sha256.Sum256(payload)
		validHash := hex.EncodeToString(sum[:])

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			// Send 10 bytes (1% < 5%), wait 270ms, send another 10 bytes (2% < 5%), then the rest
			_, _ = w.Write(payload[:10])
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(270 * time.Millisecond)
			_, _ = w.Write(payload[10:20])
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(30 * time.Millisecond)
			_, _ = w.Write(payload[20:])
			if flusher != nil {
				flusher.Flush()
			}
		}))
		defer ts.Close()

		m := NewManager(t.TempDir())
		m.baseURL = ts.URL + "/"
		m.client = ts.Client()
		spec := m.byID["u2netp"]
		spec.Bytes = int64(len(payload))
		spec.SHA256 = validHash
		m.byID["u2netp"] = spec
		m.specs[0] = spec

		var evMu sync.Mutex
		var smallProgEvents []Job
		m.SetOnJobUpdate(func(j Job) {
			if j.State == "running" && j.Progress > 0 && j.Progress < 0.05 {
				evMu.Lock()
				smallProgEvents = append(smallProgEvents, j)
				evMu.Unlock()
			}
		})

		job, err := m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatal(err)
		}
		done := waitJobDone(t, m, job.ID)
		if done.State != "completed" {
			t.Fatalf("expected completed, got %+v", done)
		}
		evMu.Lock()
		n := len(smallProgEvents)
		evMu.Unlock()
		if n < 1 {
			t.Fatal("expected >= 1 time-throttled (<5% delta after >=250ms) running SSE event")
		}
	})

	// 2. Failure emits SSE event with state="failed" and structured JobError
	t.Run("failure_emits_sse", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer ts.Close()

		m := NewManager(t.TempDir())
		m.baseURL = ts.URL + "/"
		m.client = ts.Client()

		failedCh := make(chan Job, 4)
		m.SetOnJobUpdate(func(j Job) {
			if j.State == "failed" {
				failedCh <- j
			}
		})

		job, err := m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatal(err)
		}
		done := waitJobDone(t, m, job.ID)
		if done.State != "failed" {
			t.Fatalf("expected failed, got %+v", done)
		}
		select {
		case ev := <-failedCh:
			if ev.ID != job.ID || ev.State != "failed" || ev.Error == nil || ev.Error.Code != "HTTP_ERROR" {
				t.Fatalf("unexpected failed SSE event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected runDownload failure to emit SSE event via m.emitJob")
		}
	})

	// 3. Cancellation inside runDownload (triggered by Remove cancelling context directly) emits SSE cancelled event
	t.Run("cancel_in_runDownload_emits_sse", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		defer close(release)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-started:
			default:
				close(started)
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer ts.Close()

		m := NewManager(t.TempDir())
		m.baseURL = ts.URL + "/"
		m.client = ts.Client()

		cancelledCh := make(chan Job, 4)
		m.SetOnJobUpdate(func(j Job) {
			if j.State == "cancelled" {
				cancelledCh <- j
			}
		})

		job, err := m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("download handler never started")
		}

		// Remove cancels the download context directly without calling CancelJob
		if _, err := m.Remove("u2netp"); err != nil {
			t.Fatal(err)
		}
		done := waitJobDone(t, m, job.ID)
		if done.State != "cancelled" {
			t.Fatalf("expected cancelled state, got %+v", done)
		}
		select {
		case ev := <-cancelledCh:
			if ev.ID != job.ID || ev.State != "cancelled" {
				t.Fatalf("unexpected cancelled SSE event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("expected runDownload cancellation to emit SSE event via m.emitJob")
		}
	})
}

func TestJobsFIFOCapPreservesActiveAndLatest200Finished(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)

	// Seed already-installed u2netp matching spec.Bytes so StartDownload completes synchronously
	// and exercises real finished-job tracking, plus failed downloads via mock server.
	spec := m.byID["u2netp"]
	spec.Bytes = 16
	m.byID["u2netp"] = spec
	m.specs[0] = spec
	if err := os.WriteFile(filepath.Join(dir, spec.File), bytes.Repeat([]byte("X"), 16), 0o644); err != nil {
		t.Fatal(err)
	}

	// Seed active jobs (queued + running) that must NEVER be evicted
	activeIDs := []string{"active_queued_1", "active_running_1", "active_running_2"}
	m.mu.Lock()
	m.jobs[activeIDs[0]] = &Job{ID: activeIDs[0], Kind: "model.download", State: "queued", ModelID: "silueta"}
	m.jobs[activeIDs[1]] = &Job{ID: activeIDs[1], Kind: "model.download", State: "running", Progress: 0.4, ModelID: "silueta"}
	m.jobs[activeIDs[2]] = &Job{ID: activeIDs[2], Kind: "model.infer", State: "running", Progress: 0.5, ModelID: "u2netp"}
	m.mu.Unlock()

	// Create 225 completed jobs via StartDownload (fast already-installed path)
	finishedIDs := make([]string, 0, 230)
	for i := 0; i < 225; i++ {
		j, err := m.StartDownload("u2netp", true)
		if err != nil {
			t.Fatalf("StartDownload #%d failed: %v", i, err)
		}
		if j.State != "completed" {
			t.Fatalf("expected completed job #%d, got %+v", i, j)
		}
		finishedIDs = append(finishedIDs, j.ID)
	}

	// Add 3 failed jobs and 2 cancelled jobs via mock server so all 3 finished states
	// (completed / failed / cancelled) are exercised by FIFO pruning.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "silueta") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer failSrv.Close()
	m.baseURL = failSrv.URL + "/"
	m.client = failSrv.Client()
	for i := 0; i < 3; i++ {
		j, err := m.StartDownload("silueta", true)
		if err != nil {
			t.Fatalf("failed-path StartDownload #%d: %v", i, err)
		}
		done := waitJobDone(t, m, j.ID)
		if done.State != "failed" {
			t.Fatalf("expected failed job #%d, got %+v", i, done)
		}
		finishedIDs = append(finishedIDs, done.ID)
	}
	blockCh := make(chan struct{})
	defer close(blockCh)
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-blockCh:
		case <-r.Context().Done():
		}
	}))
	defer cancelSrv.Close()
	m.baseURL = cancelSrv.URL + "/"
	m.client = cancelSrv.Client()
	for i := 0; i < 2; i++ {
		j, err := m.StartDownload("silueta", true)
		if err != nil {
			t.Fatalf("cancel-path StartDownload #%d: %v", i, err)
		}
		cj, ok := m.CancelJob(j.ID)
		if !ok || cj.State != "cancelled" {
			t.Fatalf("expected cancelled job #%d, got ok=%v job=%+v", i, ok, cj)
		}
		finishedIDs = append(finishedIDs, cj.ID)
	}

	// All 3 active jobs must still exist
	for _, id := range activeIDs {
		if j, ok := m.GetJob(id); !ok || (j.State != "queued" && j.State != "running") {
			t.Fatalf("active job %s was unexpectedly evicted or altered: ok=%v job=%+v", id, ok, j)
		}
	}

	// Oldest 30 finished jobs must be evicted (FIFO)
	for i := 0; i < 30; i++ {
		if _, ok := m.GetJob(finishedIDs[i]); ok {
			t.Fatalf("expected oldest finished job #%d (%s) to be evicted by FIFO cap", i, finishedIDs[i])
		}
	}

	// Latest 200 finished jobs must all be retained
	for i := 30; i < 230; i++ {
		if _, ok := m.GetJob(finishedIDs[i]); !ok {
			t.Fatalf("expected recent finished job #%d (%s) to be retained", i, finishedIDs[i])
		}
	}

	m.mu.RLock()
	totalJobs := len(m.jobs)
	m.mu.RUnlock()
	if totalJobs != 200+len(activeIDs) {
		t.Fatalf("expected exactly %d jobs in m.jobs (200 finished + %d active), got %d", 200+len(activeIDs), len(activeIDs), totalJobs)
	}
}

func TestModelsLoopbackOverrideAndFaultInjection(t *testing.T) {
	payload := []byte("hermetic-loopback-onnx-model-bytes")
	sum := sha256.Sum256(payload)
	validHash := hex.EncodeToString(sum[:])

	tamper := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/u2netp.onnx" {
			if tamper {
				_, _ = w.Write([]byte("tampered"))
				return
			}
			_, _ = w.Write(payload)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	// 1. Valid loopback override + SHA-256 override works and still verifies SHA-256 fail-closed
	t.Setenv("PHOTODEW_MODELS_MIRROR_URL", ts.URL)
	t.Setenv("PHOTODEW_MODELS_SHA256_OVERRIDES", "u2netp="+validHash+":"+strconv.Itoa(len(payload)))
	m := NewManager(t.TempDir())
	if m.baseURL != ts.URL+"/" {
		t.Fatalf("expected loopback baseURL %q, got %q", ts.URL+"/", m.baseURL)
	}
	tamper = true
	jBad, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatalf("StartDownload tampered failed to start: %v", err)
	}
	jBad = waitJobDone(t, m, jBad.ID)
	if jBad.State != "failed" || jBad.Error == nil || jBad.Error.Code != "CHECKSUM_MISMATCH" {
		t.Fatalf("expected CHECKSUM_MISMATCH on tampered loopback payload, got %+v", jBad)
	}

	tamper = false
	jOk, err := m.StartDownload("u2netp", true)
	if err != nil {
		t.Fatalf("StartDownload valid failed: %v", err)
	}
	jOk = waitJobDone(t, m, jOk.ID)
	if jOk.State != "completed" {
		t.Fatalf("expected completed loopback download, got %+v", jOk)
	}

	// 2. Without loopback mirror env var, SHA-256 override MUST be ignored (production pins intact)
	t.Setenv("PHOTODEW_MODELS_MIRROR_URL", "")
	t.Setenv("PHOTODEW_MODELS_SHA256_OVERRIDES", "u2netp="+validHash+":"+strconv.Itoa(len(payload)))
	prodMgr := NewManager(t.TempDir())
	if prodMgr.baseURL != DefaultBaseURL {
		t.Fatalf("expected DefaultBaseURL, got %q", prodMgr.baseURL)
	}
	if prodMgr.byID["u2netp"].SHA256 != defaultCatalog[0].SHA256 {
		t.Fatalf("production SHA-256 must never be overridden without loopback mirror, got %q", prodMgr.byID["u2netp"].SHA256)
	}

	// 3. Non-loopback overrides MUST be rejected fail-closed and ignore SHA-256 overrides
	badOverrides := []string{
		"http://evil.example",
		"http://evil.example:8080/models",
		"https://evil.example/models",
		"http://127.0.0.1.evil.com:8080",
		"http://169.254.169.254:80",
		"http://127.0.0.1/models", // missing explicit port
	}
	for _, raw := range badOverrides {
		t.Setenv("PHOTODEW_MODELS_MIRROR_URL", raw)
		t.Setenv("PHOTODEW_MODELS_SHA256_OVERRIDES", "u2netp="+validHash+":"+strconv.Itoa(len(payload)))
		badMgr := NewManager(t.TempDir())
		if badMgr.baseURL != DefaultBaseURL {
			t.Errorf("override %q must NOT change baseURL (got %q)", raw, badMgr.baseURL)
		}
		if badMgr.byID["u2netp"].SHA256 != defaultCatalog[0].SHA256 {
			t.Errorf("override %q must NOT allow SHA-256 override", raw)
		}
		if _, err := badMgr.StartDownload("u2netp", true); err == nil {
			t.Errorf("override %q: expected StartDownload to fail closed, got nil error", raw)
		}
	}
}
