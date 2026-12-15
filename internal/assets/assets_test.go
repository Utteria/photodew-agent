// SPDX-License-Identifier: MIT
package assets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAssetDirsAndClassification(t *testing.T) {
	root := t.TempDir()
	assetDir := filepath.Join(root, "StudioAssets")
	_ = os.MkdirAll(assetDir, 0o755)
	_ = os.WriteFile(filepath.Join(assetDir, "film.cube"), []byte("LUT_3D_SIZE 17\n"), 0o644)
	_ = os.WriteFile(filepath.Join(assetDir, "ink.abr"), []byte("brushdata"), 0o644)
	_ = os.WriteFile(filepath.Join(assetDir, "logo.png"), []byte("pngdata"), 0o644)
	_ = os.WriteFile(filepath.Join(assetDir, "ignore.exe"), []byte("MZ"), 0o644)

	reg := NewRegistry(filepath.Join(root, "assets.json"))
	count, err := reg.AddDir(assetDir)
	if err != nil {
		t.Fatalf("AddDir failed: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 classified assets, got %d", count)
	}
	if luts := reg.List("lut"); len(luts) != 1 || luts[0].Name != "film.cube" {
		t.Fatalf("expected 1 LUT, got %+v", luts)
	}
	if brushes := reg.List("brush"); len(brushes) != 1 || brushes[0].Name != "ink.abr" {
		t.Fatalf("expected 1 brush, got %+v", brushes)
	}
	if reg.RemoveDir(assetDir) != 0 {
		t.Fatal("expected 0 assets after RemoveDir")
	}
}
