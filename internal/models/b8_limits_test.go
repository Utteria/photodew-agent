// SPDX-License-Identifier: MIT
package models

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestArtifactStoreBudgetAndTTLEviction(t *testing.T) {
	if MaxTotalArtifactBytes != 512<<20 {
		t.Fatalf("expected MaxTotalArtifactBytes = 512 MiB (%d), got %d", 512<<20, MaxTotalArtifactBytes)
	}
	if DefaultArtifactTTL != 15*time.Minute {
		t.Fatalf("expected DefaultArtifactTTL = 15m, got %v", DefaultArtifactTTL)
	}

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	// Inject a small 100-byte total budget and 10-second TTL for deterministic testing.
	store := NewArtifactStoreWithLimits(100, 10*time.Second, clock)

	// Insert two 40-byte entries (total 80 <= 100)
	b1 := bytes.Repeat([]byte("A"), 40)
	b2 := bytes.Repeat([]byte("B"), 40)
	m1 := store.PutBytes(b1, "application/octet-stream", 10, 4)
	m2 := store.PutBytes(b2, "application/octet-stream", 10, 4)
	if store.TotalBytes() != 80 {
		t.Fatalf("expected TotalBytes=80, got %d", store.TotalBytes())
	}

	// Touch m1 via Get so m2 becomes least-recently-used.
	if _, ok := store.Get(m1.ArtifactID); !ok {
		t.Fatal("expected m1 to exist")
	}

	// Insert a 40-byte m3 -> total would be 120 > 100, so LRU entry (m2) must be evicted.
	b3 := bytes.Repeat([]byte("C"), 40)
	m3 := store.PutBytes(b3, "application/octet-stream", 10, 4)
	if _, ok := store.Get(m2.ArtifactID); ok {
		t.Fatal("expected LRU entry m2 to be evicted when exceeding byte budget")
	}
	if _, ok := store.Get(m1.ArtifactID); !ok {
		t.Fatal("expected recently accessed m1 to be retained")
	}
	if _, ok := store.Get(m3.ArtifactID); !ok {
		t.Fatal("expected newly inserted m3 to be retained")
	}
	if store.TotalBytes() > 100 {
		t.Fatalf("TotalBytes %d exceeds 100-byte budget", store.TotalBytes())
	}

	// PutBytes takes ownership without full-slice double copy (same backing array pointer).
	ownedBuf := bytes.Repeat([]byte("D"), 20)
	mOwned := store.PutBytes(ownedBuf, "application/octet-stream", 5, 4)
	artOwned, ok := store.Get(mOwned.ArtifactID)
	if !ok {
		t.Fatal("expected mOwned to be stored")
	}
	if &artOwned.Data[0] != &ownedBuf[0] {
		t.Fatal("expected PutBytes to take ownership without unnecessary full-slice double copy")
	}

	// PutBytesCopy makes a defensive copy for callers that mutate their buffer.
	mutBuf := bytes.Repeat([]byte("E"), 20)
	mCopy := store.PutBytesCopy(mutBuf, "application/octet-stream", 5, 4)
	mutBuf[0] = 'Z'
	artCopy, ok := store.Get(mCopy.ArtifactID)
	if !ok || artCopy.Data[0] != 'E' {
		t.Fatalf("expected PutBytesCopy to isolate caller mutations, got ok=%v first=%q", ok, artCopy.Data[0])
	}

	// Advance clock past TTL -> expired entries must be evicted automatically.
	now = now.Add(11 * time.Second)
	if _, ok := store.Get(m1.ArtifactID); ok {
		t.Fatal("expected m1 to be evicted after TTL expiration")
	}
	if _, ok := store.Get(m3.ArtifactID); ok {
		t.Fatal("expected m3 to be evicted after TTL expiration")
	}

	// PutRGBA exceeding configured store byte budget must be rejected cleanly.
	if _, err := store.PutRGBA(make([]byte, 8*8*4), 8, 8); err == nil {
		t.Fatal("expected PutRGBA exceeding store total byte cap to fail")
	}
}

func TestExtractONNXIONamesMalformedVarintAndOverflow(t *testing.T) {
	// 1. Valid minimal ONNX proto parses cleanly with nil error
	valid := buildMinimalONNXProto("my_input", "my_output")
	inName, outName, err := extractONNXIONames(valid)
	if err != nil {
		t.Fatalf("expected valid ONNX proto to parse without error, got: %v", err)
	}
	if inName != "my_input" || outName != "my_output" {
		t.Fatalf("unexpected IO names: in=%q out=%q", inName, outName)
	}

	// 2. Malformed huge varints & overflowing lengths must return errors cleanly with zero panic/hang.
	malformedCases := []struct {
		name string
		data []byte
	}{
		{
			name: "uint64_max_length_signed_minus1_loop",
			// Field 7 (graph), wire type 2 (tag=0x3a), length = 0xffffffffffffffff (10 bytes)
			data: []byte{0x3a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		},
		{
			name: "int64_min_negative_overflow_length",
			// Field 7, wire type 2, length = 0x8000000000000000 (signed int64 MinInt64)
			data: []byte{0x3a, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01},
		},
		{
			name: "int64_max_length_exceeds_buffer",
			// Field 7, wire type 2, length = 0x7fffffffffffffff
			data: []byte{0x3a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
		},
		{
			name: "uint32_max_length_exceeds_buffer",
			// Field 7, wire type 2, length = 0xffffffff
			data: []byte{0x3a, 0xff, 0xff, 0xff, 0xff, 0x0f},
		},
		{
			name: "varint_overflow_10th_byte_gt_1",
			// 10th byte = 0x02 overflows uint64
			data: []byte{0x3a, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x02},
		},
		{
			name: "truncated_fixed64",
			// Field 1, wire type 1 (64-bit), only 3 bytes remaining
			data: []byte{0x09, 0x01, 0x02, 0x03},
		},
		{
			name: "truncated_fixed32",
			// Field 1, wire type 5 (32-bit), only 2 bytes remaining
			data: []byte{0x0d, 0x01, 0x02},
		},
		{
			name: "invalid_wire_type_6",
			data: []byte{0x0e, 0x00},
		},
		{
			name: "zero_field_number",
			data: []byte{0x02, 0x00},
		},
		{
			name: "nested_graph_overflow_length",
			// Field 7 (graph) with length 12 containing Field 11 with length = 0xffffffffffffffff
			data: []byte{0x3a, 0x0b, 0x5a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01},
		},
	}

	for _, tc := range malformedCases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, _, parseErr := extractONNXIONames(tc.data)
				done <- parseErr
			}()
			select {
			case parseErr := <-done:
				if parseErr == nil {
					t.Fatalf("%s: expected non-nil error for malformed protobuf, got nil", tc.name)
				}
			case <-time.After(1 * time.Second):
				t.Fatalf("%s: extractONNXIONames hung on malformed protobuf!", tc.name)
			}
		})
	}
}

func TestInferConcurrencySemaphoreAndCancelQueued(t *testing.T) {
	if DefaultMaxConcurrentInfer < 1 || DefaultMaxConcurrentInfer > 2 {
		t.Fatalf("expected DefaultMaxConcurrentInfer to be 1 or 2, got %d", DefaultMaxConcurrentInfer)
	}

	dir := t.TempDir()
	m := NewManager(dir)
	m.SetMaxConcurrentInfer(1)

	modelBytes := buildMinimalONNXProto("input.1", "output")
	sum := sha256.Sum256(modelBytes)
	validHash := hex.EncodeToString(sum[:])

	spec := m.byID["u2netp"]
	spec.Bytes = int64(len(modelBytes))
	spec.SHA256 = validHash
	m.byID["u2netp"] = spec
	m.specs[0] = spec
	if err := os.WriteFile(filepath.Join(dir, spec.File), modelBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	var inFlight atomic.Int32
	var maxObserved atomic.Int32
	var totalRuns atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var firstOnce sync.Once

	m.inferRunner = func(ctx context.Context, _ string, _, _ string, inW, inH int, _ []float32) ([]float32, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := maxObserved.Load()
			if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
				break
			}
		}
		runNum := totalRuns.Add(1)
		if runNum == 1 {
			firstOnce.Do(func() { close(firstStarted) })
			select {
			case <-releaseFirst:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return make([]float32, inW*inH), nil
	}

	rgba := make([]byte, 8*8*4)
	meta, err := m.Artifacts.PutRGBA(rgba, 8, 8)
	if err != nil {
		t.Fatal(err)
	}

	// Start job 1 -> occupies the single inference semaphore slot.
	j1, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatalf("StartInfer j1: %v", err)
	}
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("j1 never started running")
	}

	// Start job 2 (queued) and job 3 (queued).
	j2, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatalf("StartInfer j2: %v", err)
	}
	j3, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatalf("StartInfer j3: %v", err)
	}

	// Cancel queued job 2 BEFORE job 1 finishes: must transition to cancelled promptly without running!
	cancelled, ok := m.CancelJob(j2.ID)
	if !ok || cancelled.State != "cancelled" {
		t.Fatalf("expected queued j2 CancelJob to return cancelled immediately, got ok=%v job=%+v", ok, cancelled)
	}

	// Release job 1 so job 3 runs and completes.
	close(releaseFirst)
	done1 := waitJobDone(t, m, j1.ID)
	done3 := waitJobDone(t, m, j3.ID)
	if done1.State != "completed" || done3.State != "completed" {
		t.Fatalf("expected j1 and j3 completed, got j1=%+v j3=%+v", done1, done3)
	}

	// Verify concurrency never exceeded 1 and cancelled queued job never invoked inferRunner.
	if maxObserved.Load() > 1 {
		t.Fatalf("concurrency limit violated: maxObserved=%d > 1", maxObserved.Load())
	}
	if totalRuns.Load() != 2 {
		t.Fatalf("expected exactly 2 inferRunner invocations (j1 and j3, NOT cancelled j2), got %d", totalRuns.Load())
	}
}

type fakeORTSession struct {
	modelPath string
	inName    string
	outName   string
	inW, inH  int
	runs      atomic.Int32
	destroyed atomic.Bool
	onDestroy func()
}

func (f *fakeORTSession) Run(input []float32) ([]float32, error) {
	f.runs.Add(1)
	return make([]float32, f.inW*f.inH), nil
}

func (f *fakeORTSession) Destroy() error {
	if f.destroyed.CompareAndSwap(false, true) && f.onDestroy != nil {
		f.onDestroy()
	}
	return nil
}

func TestORTSessionCachingSwitchAndRemoveLifecycle(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir)

	u2Bytes := buildMinimalONNXProto("u2_in", "u2_out")
	u2Sum := sha256.Sum256(u2Bytes)
	silBytes := buildMinimalONNXProto("sil_in", "sil_out")
	silSum := sha256.Sum256(silBytes)

	u2Spec := m.byID["u2netp"]
	u2Spec.Bytes = int64(len(u2Bytes))
	u2Spec.SHA256 = hex.EncodeToString(u2Sum[:])
	m.byID["u2netp"] = u2Spec
	m.specs[0] = u2Spec

	silSpec := m.byID["silueta"]
	silSpec.Bytes = int64(len(silBytes))
	silSpec.SHA256 = hex.EncodeToString(silSum[:])
	m.byID["silueta"] = silSpec
	m.specs[1] = silSpec

	if err := os.WriteFile(filepath.Join(dir, u2Spec.File), u2Bytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, silSpec.File), silBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	var createCount atomic.Int32
	var destroyCount atomic.Int32
	m.sessionFactory = func(modelPath, inName, outName string, inW, inH int) (ortSessionRunner, error) {
		createCount.Add(1)
		return &fakeORTSession{
			modelPath: modelPath,
			inName:    inName,
			outName:   outName,
			inW:       inW,
			inH:       inH,
			onDestroy: func() { destroyCount.Add(1) },
		}, nil
	}

	rgba := make([]byte, 8*8*4)
	meta, err := m.Artifacts.PutRGBA(rgba, 8, 8)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Two inferences on u2netp must reuse the same single ORT session and cached IO names.
	j1, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJobDone(t, m, j1.ID); done.State != "completed" {
		t.Fatalf("j1 failed: %+v", done)
	}
	m.mu.RLock()
	cachedEntry := m.verifiedCache["u2netp"]
	m.mu.RUnlock()
	if !cachedEntry.hasIONames || cachedEntry.inputName != "u2_in" || cachedEntry.outputName != "u2_out" {
		t.Fatalf("expected cached IO names (u2_in, u2_out), got %+v", cachedEntry)
	}

	j2, err := m.StartInfer("u2netp", meta.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJobDone(t, m, j2.ID); done.State != "completed" {
		t.Fatalf("j2 failed: %+v", done)
	}
	if createCount.Load() != 1 || destroyCount.Load() != 0 {
		t.Fatalf("expected 1 reused session and 0 destroys for repeated u2netp, got creates=%d destroys=%d", createCount.Load(), destroyCount.Load())
	}

	// 2. Switching to silueta must destroy the u2netp session before creating silueta's session.
	j3, err := m.StartInfer("silueta", meta.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJobDone(t, m, j3.ID); done.State != "completed" {
		t.Fatalf("j3 failed: %+v", done)
	}
	if createCount.Load() != 2 || destroyCount.Load() != 1 {
		t.Fatalf("expected 2 creates and 1 destroy after model switch, got creates=%d destroys=%d", createCount.Load(), destroyCount.Load())
	}

	// 3. Removing silueta must destroy the active cached session.
	removed, err := m.Remove("silueta")
	if err != nil || !removed {
		t.Fatalf("Remove(silueta) failed: removed=%v err=%v", removed, err)
	}
	if destroyCount.Load() != 2 {
		t.Fatalf("expected Remove(silueta) to destroy cached session (destroyCount=2), got %d", destroyCount.Load())
	}
}
