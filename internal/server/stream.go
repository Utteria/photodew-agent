// SPDX-License-Identifier: MIT
package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Utteria/photodew-agent/internal/assets"
	"github.com/Utteria/photodew-agent/internal/fonts"
	"github.com/Utteria/photodew-agent/internal/icc"
)

const (
	maxFontStreamBytes  = 64 << 20
	maxICCStreamBytes   = 32 << 20
	maxAssetStreamBytes = 128 << 20
	maxCachedFontHashes = 1024
)

type cachedFileSHA struct {
	mtime  time.Time
	size   int64
	sha256 string
}

func isWithinAnyDir(target string, dirs []string) bool {
	for _, root := range dirs {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realRoot, target)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

// openRegularFileForStream verifies via Lstat + open fd Stat (os.SameFile) that path is
// a regular file within maxBytes. When allowContainedSymlinkInDirs is non-nil (used for
// system font/ICC registries where OS fonts may symlink between system font directories),
// symlinks are permitted ONLY if their resolved target is a regular file strictly inside
// one of the authorized directories. When nil (assets/models/workspace), symlinks are
// strictly rejected.
func openRegularFileForStream(path string, maxBytes int64, allowContainedSymlinkInDirs []string) (*os.File, os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	openPath := path
	if linfo.Mode()&os.ModeSymlink != 0 {
		if len(allowContainedSymlinkInDirs) == 0 {
			return nil, nil, errors.New("symlinks are not allowed")
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, nil, err
		}
		if !isWithinAnyDir(resolved, allowContainedSymlinkInDirs) {
			return nil, nil, errors.New("symlink target outside authorized directories")
		}
		linfo, err = os.Lstat(resolved)
		if err != nil {
			return nil, nil, err
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			return nil, nil, errors.New("nested symlink rejected")
		}
		openPath = resolved
	}
	if linfo.IsDir() || !linfo.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file")
	}
	if maxBytes > 0 && linfo.Size() > maxBytes {
		return nil, nil, errors.New("file exceeds size limit")
	}
	f, err := os.Open(openPath)
	if err != nil {
		return nil, nil, err
	}
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if finfo.IsDir() || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		_ = f.Close()
		return nil, nil, errors.New("file changed or is not regular")
	}
	if maxBytes > 0 && finfo.Size() > maxBytes {
		_ = f.Close()
		return nil, nil, errors.New("file exceeds size limit")
	}
	return f, finfo, nil
}

func scanRefPaths(dirs []string, prefix string, exts map[string]bool, skipDotFiles bool) map[string]string {
	out := make(map[string]string)
	for _, root := range dirs {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if skipDotFiles && strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if !exts[ext] {
				return nil
			}
			sum := sha256.Sum256([]byte(p))
			ref := prefix + hex.EncodeToString(sum[:8])
			out[ref] = p
			return nil
		})
	}
	return out
}

func (s *Server) lookupOrRefreshRefPath(kind, ref string, dirs []string, prefix string, exts map[string]bool, skipDotFiles bool) (string, bool) {
	s.streamMu.Lock()
	var cache map[string]string
	switch kind {
	case "fonts":
		cache = s.fontPaths
	case "icc":
		cache = s.iccPaths
	case "assets":
		cache = s.assetPaths
	}
	p, ok := cache[ref]
	s.streamMu.Unlock()
	if ok && p != "" {
		if _, err := os.Lstat(p); err == nil {
			return p, true
		}
	}

	rebuilt := scanRefPaths(dirs, prefix, exts, skipDotFiles)
	s.streamMu.Lock()
	switch kind {
	case "fonts":
		s.fontPaths = rebuilt
	case "icc":
		s.iccPaths = rebuilt
	case "assets":
		s.assetPaths = rebuilt
	}
	p, ok = rebuilt[ref]
	s.streamMu.Unlock()
	return p, ok
}

func (s *Server) computeFileSHA256Streaming(path string, f *os.File, finfo os.FileInfo) (string, error) {
	s.streamMu.Lock()
	if s.fontSHACache != nil {
		if cached, ok := s.fontSHACache[path]; ok && cached.size == finfo.Size() && cached.mtime.Equal(finfo.ModTime()) {
			s.streamMu.Unlock()
			return cached.sha256, nil
		}
	}
	s.streamMu.Unlock()

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(hasher, io.LimitReader(f, maxFontStreamBytes+1), buf); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	sumHex := hex.EncodeToString(hasher.Sum(nil))

	s.streamMu.Lock()
	if s.fontSHACache == nil || len(s.fontSHACache) >= maxCachedFontHashes {
		s.fontSHACache = make(map[string]cachedFileSHA)
	}
	s.fontSHACache[path] = cachedFileSHA{
		mtime:  finfo.ModTime(),
		size:   finfo.Size(),
		sha256: sumHex,
	}
	s.streamMu.Unlock()
	return sumHex, nil
}

var (
	fontExts = map[string]bool{
		".ttf": true, ".otf": true, ".woff2": true, ".woff": true,
	}
	iccExts = map[string]bool{
		".icc": true, ".icm": true,
	}
	assetExts = map[string]bool{
		".cube": true, ".3dl": true, ".abr": true, ".grd": true, ".pat": true,
		".png": true, ".webp": true, ".svg": true, ".jpg": true, ".jpeg": true, ".psd": true,
	}
)

func (s *Server) openFontStream(ref string) (*os.File, os.FileInfo, fonts.FontEntry, string, bool) {
	var entry fonts.FontEntry
	found := false
	for _, f := range s.Fonts.List() {
		if f.FontRef == ref {
			entry = f
			found = true
			break
		}
	}
	if !found {
		return nil, nil, fonts.FontEntry{}, "", false
	}
	dirs := s.Fonts.Dirs()
	p, ok := s.lookupOrRefreshRefPath("fonts", ref, dirs, "f_", fontExts, true)
	if !ok {
		return nil, nil, fonts.FontEntry{}, "", false
	}
	f, finfo, err := openRegularFileForStream(p, maxFontStreamBytes, dirs)
	if err != nil {
		return nil, nil, fonts.FontEntry{}, "", false
	}
	shaHex, err := s.computeFileSHA256Streaming(p, f, finfo)
	if err != nil {
		_ = f.Close()
		return nil, nil, fonts.FontEntry{}, "", false
	}
	return f, finfo, entry, shaHex, true
}

func (s *Server) openICCStream(ref string) (*os.File, os.FileInfo, icc.ProfileEntry, bool) {
	var entry icc.ProfileEntry
	found := false
	for _, p := range s.ICC.List() {
		if p.ProfileRef == ref {
			entry = p
			found = true
			break
		}
	}
	if !found {
		return nil, nil, icc.ProfileEntry{}, false
	}
	dirs := s.ICC.Dirs()
	p, ok := s.lookupOrRefreshRefPath("icc", ref, dirs, "icc_", iccExts, false)
	if !ok {
		return nil, nil, icc.ProfileEntry{}, false
	}
	f, finfo, err := openRegularFileForStream(p, maxICCStreamBytes, dirs)
	if err != nil {
		return nil, nil, icc.ProfileEntry{}, false
	}
	return f, finfo, entry, true
}

func (s *Server) openAssetStream(ref string) (*os.File, os.FileInfo, assets.AssetEntry, bool) {
	var entry assets.AssetEntry
	found := false
	for _, a := range s.Assets.List("all") {
		if a.AssetRef == ref {
			entry = a
			found = true
			break
		}
	}
	if !found {
		return nil, nil, assets.AssetEntry{}, false
	}
	dirs := s.Assets.Dirs()
	p, ok := s.lookupOrRefreshRefPath("assets", ref, dirs, "ast_", assetExts, true)
	if !ok {
		return nil, nil, assets.AssetEntry{}, false
	}
	// Assets strictly reject symlinks (nil allowContainedSymlinkInDirs).
	f, finfo, err := openRegularFileForStream(p, maxAssetStreamBytes, nil)
	if err != nil {
		return nil, nil, assets.AssetEntry{}, false
	}
	return f, finfo, entry, true
}
