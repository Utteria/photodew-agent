// SPDX-License-Identifier: MIT
package workspace

import (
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
