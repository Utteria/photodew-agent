// SPDX-License-Identifier: MIT
package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFileVersionedSnapshotBeforeTargetRename(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Write v1 successfully
	v1Data := []byte("v1-original-content")
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "doc.psd", v1Data, "manual", "v1"); err != nil {
		t.Fatalf("v1 write failed: %v", err)
	}

	// 2. Verify ordering via hook: history object MUST already exist & contain v2 bytes BEFORE rename!
	var hookCalled bool
	mgr.beforeTargetRename = func(targetPath, objPath string) error {
		hookCalled = true
		objBytes, err := os.ReadFile(objPath)
		if err != nil {
			t.Errorf("history object %s missing before target rename: %v", objPath, err)
		}
		if string(objBytes) != "v2-ordered-content" {
			t.Errorf("history object bytes before rename = %q, want %q", string(objBytes), "v2-ordered-content")
		}
		// Target file on disk must still hold v1 before rename executes.
		curTarget, err := os.ReadFile(targetPath)
		if err != nil || string(curTarget) != string(v1Data) {
			t.Errorf("target file before rename = %q (err=%v), want %q", string(curTarget), err, string(v1Data))
		}
		return nil
	}
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "doc.psd", []byte("v2-ordered-content"), "manual", "v2"); err != nil {
		t.Fatalf("v2 write failed: %v", err)
	}
	mgr.beforeTargetRename = nil
	if !hookCalled {
		t.Fatal("expected beforeTargetRename hook to be invoked")
	}

	// 3. Fault injection: make .photodew-history/objects unwritable (replace with regular file).
	// Attempting to write v3 MUST fail AND MUST NOT overwrite doc.psd (target must still hold v2).
	objDir := filepath.Join(wsDir, ".photodew-history", "objects")
	if err := os.RemoveAll(objDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(objDir, []byte("block-objects-dir"), 0o444); err != nil {
		t.Fatal(err)
	}

	if _, _, err := mgr.WriteFileVersioned(root.RootID, "doc.psd", []byte("v3-should-not-overwrite-target"), "manual", "v3"); err == nil {
		t.Fatal("expected WriteFileVersioned to fail when history objects dir cannot be written")
	}
	gotTarget, err := os.ReadFile(filepath.Join(wsDir, "doc.psd"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotTarget) != "v2-ordered-content" {
		t.Fatalf("fault injection failed: target file was corrupted/overwritten before snapshot succeeded! got=%q, want=%q", string(gotTarget), "v2-ordered-content")
	}
}

func TestReadFilePopulatesRealVersionCount(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 3; i++ {
		if _, _, err := mgr.WriteFileVersioned(root.RootID, "banner.psd", []byte(fmt.Sprintf("rev-%d", i)), "manual", ""); err != nil {
			t.Fatalf("write rev %d: %v", i, err)
		}
	}

	before := mgr.HistoryIndexReadCount()
	data, entry, err := mgr.ReadFile(root.RootID, "banner.psd")
	reads := mgr.HistoryIndexReadCount() - before
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(data) != "rev-3" {
		t.Fatalf("ReadFile data = %q, want rev-3", string(data))
	}
	if entry.VersionCount != 3 {
		t.Fatalf("expected ReadFile VersionCount = 3, got %d", entry.VersionCount)
	}
	if reads != 1 {
		t.Fatalf("expected single index.json read in ReadFile, got %d", reads)
	}

	// OpenFile must also return real VersionCount and reject symlinks
	f, finfo, openEntry, err := mgr.OpenFile(root.RootID, "banner.psd")
	if err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	_ = f.Close()
	if finfo.Size() != int64(len("rev-3")) || openEntry.VersionCount != 3 {
		t.Fatalf("unexpected OpenFile result: size=%d entry=%+v", finfo.Size(), openEntry)
	}

	// Symlink inside workspace must be rejected by OpenFile
	sym := filepath.Join(wsDir, "link.psd")
	if err := os.Symlink(filepath.Join(wsDir, "banner.psd"), sym); err == nil {
		if sf, _, _, err := mgr.OpenFile(root.RootID, "link.psd"); err == nil {
			_ = sf.Close()
			t.Fatal("expected OpenFile to reject symlink")
		}
	}
}

func TestHistoryQuotaMax30VersionsAndByteBudgetPreservesSharedBlobs(t *testing.T) {
	if DefaultMaxVersionsPerFile != 30 {
		t.Fatalf("expected DefaultMaxVersionsPerFile = 30, got %d", DefaultMaxVersionsPerFile)
	}
	if DefaultMaxHistoryBytes != 2<<30 {
		t.Fatalf("expected DefaultMaxHistoryBytes = 2 GiB (%d), got %d", 2<<30, DefaultMaxHistoryBytes)
	}

	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Shared blob preservation across files when one file exceeds 30 versions
	sharedPayload := []byte("SHARED-BLOB-CONTENT-BETWEEN-TWO-FILES")
	_, sharedRecA, err := mgr.WriteFileVersioned(root.RootID, "fileA.psd", sharedPayload, "manual", "shared-a")
	if err != nil {
		t.Fatal(err)
	}
	_, sharedRecB, err := mgr.WriteFileVersioned(root.RootID, "fileB.psd", sharedPayload, "manual", "shared-b")
	if err != nil {
		t.Fatal(err)
	}
	if sharedRecA.SHA256 != sharedRecB.SHA256 {
		t.Fatal("expected identical content to share SHA-256 blob")
	}

	// Write 35 additional unique versions to fileB.psd -> total 36 -> pruned to 30,
	// so fileB.psd's reference to sharedPayload is pruned, while fileA.psd STILL references it!
	var prunedHashes []string
	for i := 1; i <= 35; i++ {
		_, rec, err := mgr.WriteFileVersioned(root.RootID, "fileB.psd", []byte(fmt.Sprintf("fileB-unique-version-%03d", i)), "manual", "")
		if err != nil {
			t.Fatalf("write fileB v%d: %v", i, err)
		}
		if i <= 5 {
			prunedHashes = append(prunedHashes, rec.SHA256)
		}
	}

	versB, err := mgr.ListVersions(root.RootID, "fileB.psd")
	if err != nil {
		t.Fatal(err)
	}
	if len(versB) != 30 {
		t.Fatalf("expected fileB.psd versions capped at 30, got %d", len(versB))
	}

	// Unreferenced oldest blobs from fileB.psd must be GC'd from disk
	objDir := filepath.Join(wsDir, ".photodew-history", "objects")
	for _, h := range prunedHashes {
		if _, err := os.Stat(filepath.Join(objDir, h)); !os.IsNotExist(err) {
			t.Fatalf("expected unreferenced pruned blob %s to be deleted from objects/", h)
		}
	}

	// Shared blob STILL referenced by fileA.psd MUST NOT be deleted!
	if _, err := os.Stat(filepath.Join(objDir, sharedRecA.SHA256)); err != nil {
		t.Fatalf("shared blob %s referenced by fileA.psd was wrongly deleted: %v", sharedRecA.SHA256, err)
	}
	// Restoring fileA.psd using that shared blob must succeed
	if _, _, err := mgr.RestoreVersion(root.RootID, "fileA.psd", sharedRecA.VersionID); err != nil {
		t.Fatalf("RestoreVersion on fileA.psd failed after fileB pruning: %v", err)
	}

	// 2. Per-workspace byte budget pruning (configurable small cap: 250 bytes)
	ws2Dir := filepath.Join(base, "ws2")
	if err := os.MkdirAll(ws2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr2 := NewManager(filepath.Join(base, "workspaces2.json"))
	mgr2.SetHistoryLimits(30, 250)
	root2, err := mgr2.AddRoot(ws2Dir)
	if err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 5; i++ {
		payload := bytes.Repeat([]byte{byte('A' + i)}, 100)
		target := "alpha.psd"
		if i%2 == 0 {
			target = "beta.psd"
		}
		if _, _, err := mgr2.WriteFileVersioned(root2.RootID, target, payload, "manual", ""); err != nil {
			t.Fatalf("ws2 write %d: %v", i, err)
		}
	}

	// Verify total on-disk object bytes <= 250
	objDir2 := filepath.Join(ws2Dir, ".photodew-history", "objects")
	entries, err := os.ReadDir(objDir2)
	if err != nil {
		t.Fatal(err)
	}
	var totalObjBytes int64
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		totalObjBytes += info.Size()
	}
	if totalObjBytes > 250 {
		t.Fatalf("expected total history object bytes <= 250, got %d (%d blobs)", totalObjBytes, len(entries))
	}
	if totalObjBytes != 200 {
		t.Fatalf("expected 2 retained 100-byte blobs (200 bytes), got %d", totalObjBytes)
	}
}

func TestWriteFileVersionedStreamAndLimit(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte("streamed-workspace-document-bytes")
	entry, ver, err := mgr.WriteFileVersionedStream(root.RootID, "streamed.psd", bytes.NewReader(payload), "manual", "stream")
	if err != nil {
		t.Fatalf("WriteFileVersionedStream failed: %v", err)
	}
	if entry.SizeBytes != int64(len(payload)) || entry.VersionCount != 1 || ver.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected stream write metadata: entry=%+v ver=%+v", entry, ver)
	}
	got, readEntry, err := mgr.ReadFile(root.RootID, "streamed.psd")
	if err != nil || !bytes.Equal(got, payload) || readEntry.VersionCount != 1 {
		t.Fatalf("ReadFile after stream write failed: err=%v got=%q entry=%+v", err, string(got), readEntry)
	}
}

func assertIndexHasNoDanglingBlobs(t *testing.T, wsDir string) historyIndex {
	t.Helper()
	indexPath := filepath.Join(wsDir, ".photodew-history", "index.json")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var idx historyIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	objDir := filepath.Join(wsDir, ".photodew-history", "objects")
	for rel, versions := range idx.Files {
		for _, v := range versions {
			objPath := filepath.Join(objDir, v.SHA256)
			st, err := os.Stat(objPath)
			if err != nil || !st.Mode().IsRegular() {
				t.Fatalf("dangling blob reference in index.json: rel=%q versionId=%q sha256=%q err=%v", rel, v.VersionID, v.SHA256, err)
			}
		}
	}
	return idx
}

func TestDedupAutosaveCrossFilePrunePersistsIndexBeforeGC(t *testing.T) {
	t.Run("byte-budget-prunes-other-file", func(t *testing.T) {
		base := t.TempDir()
		wsDir := filepath.Join(base, "ws")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(filepath.Join(base, "workspaces.json"))
		root, err := mgr.AddRoot(wsDir)
		if err != nil {
			t.Fatal(err)
		}

		otherPayload := bytes.Repeat([]byte("O"), 100)
		cleanPayload := bytes.Repeat([]byte("C"), 100)

		_, otherRec, err := mgr.WriteFileVersioned(root.RootID, "other.psd", otherPayload, "manual", "other-v1")
		if err != nil {
			t.Fatalf("write other.psd: %v", err)
		}
		_, cleanRec, err := mgr.WriteFileVersioned(root.RootID, "clean.psd", cleanPayload, "manual", "clean-v1")
		if err != nil {
			t.Fatalf("write clean.psd: %v", err)
		}

		// Lower total byte budget so only clean.psd (100 B) fits; other.psd (100 B) must be pruned.
		mgr.SetHistoryLimits(30, 120)

		// Deduplicated autosave on clean.psd leaves clean.psd unchanged in idx,
		// while pruneHistoryLocked evicts other.psd in memory.
		if _, _, err := mgr.WriteFileVersioned(root.RootID, "clean.psd", cleanPayload, "autosave", "dedup"); err != nil {
			t.Fatalf("dedup autosave on clean.psd: %v", err)
		}

		// Reload index.json from disk and verify zero dangling blob references.
		idx := assertIndexHasNoDanglingBlobs(t, wsDir)
		if len(idx.Files["other.psd"]) != 0 {
			t.Fatalf("expected other.psd to be pruned from persisted index.json, got %d versions", len(idx.Files["other.psd"]))
		}
		if len(idx.Files["clean.psd"]) != 1 || idx.Files["clean.psd"][0].SHA256 != cleanRec.SHA256 {
			t.Fatalf("expected clean.psd to retain its single version in index.json, got %+v", idx.Files["clean.psd"])
		}
		objDir := filepath.Join(wsDir, ".photodew-history", "objects")
		if _, err := os.Stat(filepath.Join(objDir, otherRec.SHA256)); !os.IsNotExist(err) {
			t.Fatalf("expected pruned other.psd blob %s to be GC'd from disk, stat err=%v", otherRec.SHA256, err)
		}
	})

	t.Run("max-versions-prunes-other-file", func(t *testing.T) {
		base := t.TempDir()
		wsDir := filepath.Join(base, "ws")
		if err := os.MkdirAll(wsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(filepath.Join(base, "workspaces.json"))
		root, err := mgr.AddRoot(wsDir)
		if err != nil {
			t.Fatal(err)
		}

		_, otherV1, err := mgr.WriteFileVersioned(root.RootID, "other.psd", []byte("other-v1-payload"), "manual", "v1")
		if err != nil {
			t.Fatalf("write other.psd v1: %v", err)
		}
		_, otherV2, err := mgr.WriteFileVersioned(root.RootID, "other.psd", []byte("other-v2-payload"), "manual", "v2")
		if err != nil {
			t.Fatalf("write other.psd v2: %v", err)
		}
		cleanPayload := []byte("clean-v1-payload")
		if _, _, err := mgr.WriteFileVersioned(root.RootID, "clean.psd", cleanPayload, "manual", "v1"); err != nil {
			t.Fatalf("write clean.psd: %v", err)
		}

		// Lower maxVersionsPerFile to 1 so other.psd loses otherV1 during clean.psd dedup autosave.
		mgr.SetHistoryLimits(1, DefaultMaxHistoryBytes)

		if _, _, err := mgr.WriteFileVersioned(root.RootID, "clean.psd", cleanPayload, "autosave", "dedup"); err != nil {
			t.Fatalf("dedup autosave on clean.psd: %v", err)
		}

		idx := assertIndexHasNoDanglingBlobs(t, wsDir)
		if len(idx.Files["other.psd"]) != 1 || idx.Files["other.psd"][0].SHA256 != otherV2.SHA256 {
			t.Fatalf("expected other.psd to retain only v2 in persisted index.json, got %+v", idx.Files["other.psd"])
		}
		objDir := filepath.Join(wsDir, ".photodew-history", "objects")
		if _, err := os.Stat(filepath.Join(objDir, otherV1.SHA256)); !os.IsNotExist(err) {
			t.Fatalf("expected pruned otherV1 blob %s to be GC'd from disk, stat err=%v", otherV1.SHA256, err)
		}
	})
}
