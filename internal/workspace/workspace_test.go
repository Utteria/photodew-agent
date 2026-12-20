// SPDX-License-Identifier: MIT
package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceDirectSaveSecurityAndAtomicity(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "projects")
	outsideDir := filepath.Join(base, "outside")
	_ = os.MkdirAll(wsDir, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)

	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatalf("AddRoot failed: %v", err)
	}

	// 1. Atomic write & read back valid PSD
	payload := []byte("8BPS-mock-photodew-psd-content")
	entry, err := mgr.WriteFile(root.RootID, "banners/hero.psd", payload)
	if err != nil {
		t.Fatalf("WriteFile valid psd failed: %v", err)
	}
	if entry.RelPath != "banners/hero.psd" || entry.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	got, _, err := mgr.ReadFile(root.RootID, "banners/hero.psd")
	if err != nil || string(got) != string(payload) {
		t.Fatalf("ReadFile mismatch: err=%v got=%q", err, string(got))
	}

	// 1b. Atomic write, read, and list native .photoia & .psb files
	for _, rel := range []string{"projects/design.photoia", "projects/huge.psb"} {
		data := []byte("photodew-native-" + rel)
		if _, err := mgr.WriteFile(root.RootID, rel, data); err != nil {
			t.Fatalf("WriteFile %s failed: %v", rel, err)
		}
		gotNative, _, err := mgr.ReadFile(root.RootID, rel)
		if err != nil || string(gotNative) != string(data) {
			t.Fatalf("ReadFile %s mismatch: err=%v got=%q", rel, err, string(gotNative))
		}
	}
	listed, err := mgr.ListFiles(root.RootID)
	if err != nil {
		t.Fatalf("ListFiles failed: %v", err)
	}
	seenExts := map[string]bool{}
	for _, f := range listed {
		seenExts[filepath.Ext(f.RelPath)] = true
	}
	if !seenExts[".photoia"] || !seenExts[".psb"] {
		t.Fatalf("expected .photoia and .psb in ListFiles, got %+v", listed)
	}

	// 2. Reject path traversal
	if _, err := mgr.WriteFile(root.RootID, "../outside/evil.psd", payload); err == nil {
		t.Fatal("expected path traversal write to be rejected")
	}

	// 3. Reject dangerous extension (.sh / .exe)
	if _, err := mgr.WriteFile(root.RootID, "run.sh", []byte("#!/bin/sh")); err == nil {
		t.Fatal("expected .sh write to be rejected")
	}

	// 4. Reject symlink escape
	linkPath := filepath.Join(wsDir, "escape-link")
	if err := os.Symlink(outsideDir, linkPath); err == nil {
		if _, err := mgr.WriteFile(root.RootID, "escape-link/pwn.psd", payload); err == nil {
			t.Fatal("expected symlink escape write to be rejected")
		}
	}

	// 5. Reject unauthorized rootId
	if _, err := mgr.WriteFile("ws_unknown", "a.psd", payload); err == nil {
		t.Fatal("expected unauthorized rootId to be rejected")
	}

	// 6. Unlimited version history + autosave dedup + reversible rollback
	v1Entry, v1Rec, err := mgr.WriteFileVersioned(root.RootID, "poster.psd", []byte("version-1-data"), "manual", "Initial draft")
	if err != nil || v1Entry.VersionCount != 1 {
		t.Fatalf("v1 write failed: err=%v entry=%+v", err, v1Entry)
	}
	// Identical autosave should deduplicate
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "poster.psd", []byte("version-1-data"), "autosave", ""); err != nil {
		t.Fatalf("autosave dedup failed: %v", err)
	}
	// v2 and v3
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "poster.psd", []byte("version-2-data"), "autosave", "Auto"); err != nil {
		t.Fatalf("v2 write failed: %v", err)
	}
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "poster.psd", []byte("version-3-data"), "manual", "Final"); err != nil {
		t.Fatalf("v3 write failed: %v", err)
	}
	versions, err := mgr.ListVersions(root.RootID, "poster.psd")
	if err != nil || len(versions) != 3 {
		t.Fatalf("expected 3 versions, got %d (err=%v)", len(versions), err)
	}

	// Roll back to v1 -> file content becomes v1 AND a 4th reversible "restore" version is recorded
	restoredEntry, _, err := mgr.RestoreVersion(root.RootID, "poster.psd", v1Rec.VersionID)
	if err != nil || restoredEntry.VersionCount != 4 {
		t.Fatalf("restore failed: err=%v entry=%+v", err, restoredEntry)
	}
	gotAfterRestore, _, err := mgr.ReadFile(root.RootID, "poster.psd")
	if err != nil || string(gotAfterRestore) != "version-1-data" {
		t.Fatalf("expected version-1-data after restore, got %q", string(gotAfterRestore))
	}
}

func TestRestoreVersionRejectsPathTraversalSHA256(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secretPath := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP-SECRET-OUTSIDE-WORKSPACE"), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "doc.psd", []byte("legit"), "manual", "v1"); err != nil {
		t.Fatal(err)
	}

	// Tamper .photodew-history/index.json with path traversal SHA256 values
	idxPath := filepath.Join(wsDir, ".photodew-history", "index.json")
	idx := historyIndex{
		Files: map[string][]VersionRecord{
			"doc.psd": {
				{
					VersionID: "v_evil_secret",
					RelPath:   "doc.psd",
					SHA256:    "../../../secret.txt",
					Kind:      "manual",
				},
				{
					VersionID: "v_evil_passwd",
					RelPath:   "doc.psd",
					SHA256:    "../../etc/passwd",
					Kind:      "manual",
				},
			},
		},
	}
	raw, _ := json.MarshalIndent(idx, "", "  ")
	if err := os.WriteFile(idxPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := mgr.RestoreVersion(root.RootID, "doc.psd", "v_evil_secret"); err == nil {
		t.Fatal("expected RestoreVersion with ../../../secret.txt SHA256 to be rejected")
	}
	if _, _, err := mgr.RestoreVersion(root.RootID, "doc.psd", "v_evil_passwd"); err == nil {
		t.Fatal("expected RestoreVersion with ../../etc/passwd SHA256 to be rejected")
	}

	got, _, err := mgr.ReadFile(root.RootID, "doc.psd")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "legit" {
		t.Fatalf("workspace file was overwritten by traversal restore: %q", string(got))
	}
}

func TestVersionCountsSingleReadAccuracy(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	if err := os.MkdirAll(filepath.Join(wsDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-existing file with 0 versions in history
	if err := os.WriteFile(filepath.Join(wsDir, "untracked.png"), []byte("raw-png"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(filepath.Join(base, "workspaces.json"))
	root, err := mgr.AddRoot(wsDir)
	if err != nil {
		t.Fatal(err)
	}

	// File with 1 version
	if _, _, err := mgr.WriteFileVersioned(root.RootID, "one.psd", []byte("v1"), "manual", "v1"); err != nil {
		t.Fatal(err)
	}
	// Nested file with 3 versions
	for i, content := range []string{"a", "b", "c"} {
		if _, _, err := mgr.WriteFileVersioned(root.RootID, "sub/three.psd", []byte(content), "manual", "rev"); err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}

	// Single read by directory path
	before := mgr.HistoryIndexReadCount()
	countsByDir := mgr.VersionCounts(wsDir)
	readsByDir := mgr.HistoryIndexReadCount() - before
	if readsByDir != 1 {
		t.Fatalf("expected VersionCounts(dir) to read index.json exactly once, got %d reads", readsByDir)
	}
	if countsByDir["one.psd"] != 1 || countsByDir["sub/three.psd"] != 3 || countsByDir["untracked.png"] != 0 {
		t.Fatalf("unexpected counts by dir: %+v", countsByDir)
	}

	// Single read by rootID
	beforeID := mgr.HistoryIndexReadCount()
	countsByID := mgr.VersionCounts(root.RootID)
	readsByID := mgr.HistoryIndexReadCount() - beforeID
	if readsByID != 1 {
		t.Fatalf("expected VersionCounts(rootID) to read index.json exactly once, got %d reads", readsByID)
	}
	if countsByID["one.psd"] != 1 || countsByID["sub/three.psd"] != 3 {
		t.Fatalf("unexpected counts by rootID: %+v", countsByID)
	}

	// Directory without .photodew-history returns empty non-nil map
	emptyCounts := mgr.VersionCounts(t.TempDir())
	if emptyCounts == nil || len(emptyCounts) != 0 {
		t.Fatalf("expected empty non-nil map for directory without history, got %#v", emptyCounts)
	}
}
