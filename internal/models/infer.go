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
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/amikos-tech/pure-onnx/ort"
)

const (
	DefaultRuntimeBaseURL    = "https://downloads.photodew.com/runtime/"
	FallbackRuntimeBaseURL   = "https://github.com/microsoft/onnxruntime/releases/download/"
	OnnxRuntimeVersion       = "1.23.1"
	maxRuntimeArchiveBytes   = 128 << 20
	maxRuntimeExtractedBytes = 256 << 20
)

// Official SHA-256 digests for Microsoft ONNX Runtime v1.23.1 release archives,
// verified from https://api.github.com/repos/microsoft/onnxruntime/releases/tags/v1.23.1.
var runtimeSHA256 = map[string]string{
	"darwin-arm64": "24b9d8ad4b45e481d36cd24f766d4f257834dd0254d168c11c5cb8103b2ab7b6",
	"darwin-x64":   "06a105c0936accea5ad26ef9b835d3cfb76387e98075c652219d479362ab5ab9",
	"linux-x64":    "ddb1f137cd9c662df971ae84f05f5873f0181bac9fdd99b1ea4d60362be72cb3",
	"linux-arm64":  "263267fa063c1a86d755268f492eabbc62887542c4a9417a21d628219805061a",
	"win-x64":      "d57817ee1e1aec8a7b4973ded0536f9be19ce0aa2152ff06a07952ed44790ed7",
	"win-arm64":    "1890c8b84791d796c49c4a615d0b746c0272fcca64da6be03d03952c2c1a495e",
}

type InferResult struct {
	ArtifactID string `json:"artifactId"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

var (
	ortInitMu   sync.Mutex
	ortReady    bool
	ortLibPath  string
)

type ortPlatformSpec struct {
	platformKey string
	archiveName string
	libPrefix   string
	libExt      string
	primaryLib  string
}

func platformSpecFor(goos, goarch string) (ortPlatformSpec, error) {
	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			return ortPlatformSpec{
				platformKey: "darwin-arm64",
				archiveName: fmt.Sprintf("onnxruntime-osx-arm64-%s.tgz", OnnxRuntimeVersion),
				libPrefix:   "libonnxruntime",
				libExt:      ".dylib",
				primaryLib:  "libonnxruntime.dylib",
			}, nil
		case "amd64":
			return ortPlatformSpec{
				platformKey: "darwin-x64",
				archiveName: fmt.Sprintf("onnxruntime-osx-x86_64-%s.tgz", OnnxRuntimeVersion),
				libPrefix:   "libonnxruntime",
				libExt:      ".dylib",
				primaryLib:  "libonnxruntime.dylib",
			}, nil
		}
	case "windows":
		switch goarch {
		case "amd64":
			return ortPlatformSpec{
				platformKey: "win-x64",
				archiveName: fmt.Sprintf("onnxruntime-win-x64-%s.zip", OnnxRuntimeVersion),
				libPrefix:   "onnxruntime",
				libExt:      ".dll",
				primaryLib:  "onnxruntime.dll",
			}, nil
		case "arm64":
			return ortPlatformSpec{
				platformKey: "win-arm64",
				archiveName: fmt.Sprintf("onnxruntime-win-arm64-%s.zip", OnnxRuntimeVersion),
				libPrefix:   "onnxruntime",
				libExt:      ".dll",
				primaryLib:  "onnxruntime.dll",
			}, nil
		}
	case "linux":
		switch goarch {
		case "amd64":
			return ortPlatformSpec{
				platformKey: "linux-x64",
				archiveName: fmt.Sprintf("onnxruntime-linux-x64-%s.tgz", OnnxRuntimeVersion),
				libPrefix:   "libonnxruntime.so",
				libExt:      ".so",
				primaryLib:  "libonnxruntime.so",
			}, nil
		case "arm64":
			return ortPlatformSpec{
				platformKey: "linux-arm64",
				archiveName: fmt.Sprintf("onnxruntime-linux-aarch64-%s.tgz", OnnxRuntimeVersion),
				libPrefix:   "libonnxruntime.so",
				libExt:      ".so",
				primaryLib:  "libonnxruntime.so",
			}, nil
		}
	}
	return ortPlatformSpec{}, fmt.Errorf("unsupported platform for ONNX inference: %s/%s", goos, goarch)
}

func (m *Manager) runtimeDir() string {
	return filepath.Join(filepath.Dir(m.dir), "runtime", "v"+OnnxRuntimeVersion)
}

func findBundledRuntime(spec ortPlatformSpec) string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	exeDir := filepath.Dir(exe)
	candidates := []string{
		// macOS .app bundle: PhotoDew Agent.app/Contents/Frameworks/libonnxruntime.dylib
		filepath.Join(exeDir, "..", "Frameworks", spec.primaryLib),
		// Windows / portable / same-dir layout: <exeDir>/onnxruntime.dll or libonnxruntime.so
		filepath.Join(exeDir, spec.primaryLib),
		// Linux .deb system layout
		filepath.Join("/usr/local/lib/photodew-agent", spec.primaryLib),
	}
	for _, p := range candidates {
		clean := filepath.Clean(p)
		if st, err := os.Stat(clean); err == nil && !st.IsDir() && st.Size() > 0 {
			return clean
		}
	}
	return ""
}

func (m *Manager) ensureRuntime(ctx context.Context) error {
	ortInitMu.Lock()
	defer ortInitMu.Unlock()
	if ortReady {
		return nil
	}

	spec, err := platformSpecFor(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}

	// Prefer the bundled, first-party signed ONNX Runtime shipped inside the app package
	// (strict macOS Hardened Runtime, zero hidden runtime download, 100% offline ready).
	libPath := findBundledRuntime(spec)
	if libPath == "" {
		rdir := m.runtimeDir()
		libPath = filepath.Join(rdir, spec.primaryLib)
		if st, err := os.Stat(libPath); err != nil || st.Size() == 0 {
			if err := os.MkdirAll(rdir, 0o755); err != nil {
				return fmt.Errorf("create runtime dir: %w", err)
			}
			if err := m.downloadAndExtractRuntime(ctx, spec, rdir); err != nil {
				return err
			}
		}
	}

	if err := ort.SetSharedLibraryPath(libPath); err != nil {
		return fmt.Errorf("set onnxruntime path: %w", err)
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return fmt.Errorf("init onnxruntime: %w", err)
	}
	ortLibPath = libPath
	ortReady = true
	return nil
}

// VerifyBundledRuntime locates the bundled ONNX Runtime shared library next to
// the running executable (never downloading from the network) and initializes
// the ONNX Runtime environment to verify dynamic library loading (e.g. macOS
// Hardened Runtime dlopen / Team ID validation).
func VerifyBundledRuntime() (string, error) {
	ortInitMu.Lock()
	defer ortInitMu.Unlock()

	spec, err := platformSpecFor(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	libPath := findBundledRuntime(spec)
	if libPath == "" {
		return "", fmt.Errorf("bundled %s not found alongside executable", spec.primaryLib)
	}
	if !ortReady {
		if err := ort.SetSharedLibraryPath(libPath); err != nil {
			return libPath, fmt.Errorf("set onnxruntime path %s: %w", libPath, err)
		}
		if err := ort.InitializeEnvironment(); err != nil {
			return libPath, fmt.Errorf("initialize onnxruntime %s: %w", libPath, err)
		}
		ortLibPath = libPath
		ortReady = true
	}
	return libPath, nil
}

func (m *Manager) downloadAndExtractRuntime(ctx context.Context, spec ortPlatformSpec, destDir string) error {
	expectedHash := strings.ToLower(strings.TrimSpace(runtimeSHA256[spec.platformKey]))
	if len(expectedHash) != 64 {
		return fmt.Errorf("missing pinned ONNX Runtime SHA-256 for platform %s", spec.platformKey)
	}
	if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
		return err
	}

	urls := []string{
		fmt.Sprintf("%sv%s/%s", DefaultRuntimeBaseURL, OnnxRuntimeVersion, spec.archiveName),
		fmt.Sprintf("%sv%s/%s", FallbackRuntimeBaseURL, OnnxRuntimeVersion, spec.archiveName),
	}
	var archivePath string
	var lastErr error
	for _, u := range urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "PhotoDew-Agent/0.7.0")
		resp, err := m.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("runtime download HTTP %d from %s", resp.StatusCode, u)
			continue
		}
		tmp, err := os.CreateTemp(filepath.Dir(destDir), "ort-*.archive")
		if err != nil {
			resp.Body.Close()
			return err
		}
		hasher := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxRuntimeArchiveBytes+1))
		resp.Body.Close()
		closeErr := tmp.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmp.Name())
			if copyErr != nil {
				lastErr = copyErr
			} else {
				lastErr = closeErr
			}
			continue
		}
		if n > maxRuntimeArchiveBytes {
			_ = os.Remove(tmp.Name())
			lastErr = fmt.Errorf("runtime archive exceeds %d byte limit", maxRuntimeArchiveBytes)
			continue
		}
		gotHash := hex.EncodeToString(hasher.Sum(nil))
		if gotHash != expectedHash {
			_ = os.Remove(tmp.Name())
			lastErr = fmt.Errorf("ONNX Runtime SHA-256 mismatch for %s: expected %s, got %s", spec.archiveName, expectedHash[:12], gotHash[:12])
			continue
		}
		archivePath = tmp.Name()
		break
	}
	if archivePath == "" {
		return fmt.Errorf("failed to download ONNX Runtime: %w", lastErr)
	}
	defer os.Remove(archivePath)

	if strings.HasSuffix(spec.archiveName, ".zip") {
		return extractRuntimeZip(archivePath, spec, destDir)
	}
	return extractRuntimeTgz(archivePath, spec, destDir)
}

func isArchivePathTraversal(name string) bool {
	if name == "" {
		return true
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.IsAbs(name) {
		return true
	}
	normalized := strings.ReplaceAll(name, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func commitStagedRuntimeDir(stageDir, destDir string) error {
	if _, err := os.Stat(destDir); os.IsNotExist(err) {
		return os.Rename(stageDir, destDir)
	}
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		src := filepath.Join(stageDir, entry.Name())
		dst := filepath.Join(destDir, entry.Name())
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func isRuntimeLibFile(base string, spec ortPlatformSpec) bool {
	if !strings.HasPrefix(base, spec.libPrefix) {
		return false
	}
	if spec.libExt == ".so" {
		return strings.Contains(base, ".so")
	}
	return strings.HasSuffix(base, spec.libExt)
}

func extractRuntimeTgz(archivePath string, spec ortPlatformSpec, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(destDir), ".ort-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	var largestName string
	var largestSize int64
	var totalExtracted int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if isArchivePathTraversal(hdr.Name) {
			return fmt.Errorf("archive entry path traversal rejected: %s", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if !isRuntimeLibFile(base, spec) {
			continue
		}
		remaining := int64(maxRuntimeExtractedBytes) - totalExtracted
		if remaining <= 0 {
			return errors.New("runtime archive exceeds 256 MiB extracted size limit")
		}
		outPath := filepath.Join(stageDir, base)
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(tr, remaining+1))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		totalExtracted += n
		if totalExtracted > maxRuntimeExtractedBytes {
			return errors.New("runtime archive exceeds 256 MiB extracted size limit")
		}
		if n > largestSize {
			largestSize = n
			largestName = outPath
		}
	}
	if largestName == "" {
		return errors.New("no ONNX Runtime shared library found in archive")
	}
	primaryPath := filepath.Join(stageDir, spec.primaryLib)
	if _, err := os.Stat(primaryPath); err != nil {
		if totalExtracted+largestSize > maxRuntimeExtractedBytes {
			return errors.New("runtime archive exceeds 256 MiB extracted size limit")
		}
		// Copy versioned library (e.g. libonnxruntime.1.23.1.dylib) to primary name
		data, err := os.ReadFile(largestName)
		if err != nil {
			return err
		}
		if err := os.WriteFile(primaryPath, data, 0o755); err != nil {
			return err
		}
	}
	st, err := os.Stat(primaryPath)
	if err != nil || st.Size() == 0 {
		return errors.New("verified primary ONNX Runtime library missing")
	}
	return commitStagedRuntimeDir(stageDir, destDir)
}

func extractRuntimeZip(archivePath string, spec ortPlatformSpec, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(destDir), ".ort-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	foundPrimary := false
	var totalExtracted int64
	for _, zf := range zr.File {
		if isArchivePathTraversal(zf.Name) {
			return fmt.Errorf("archive entry path traversal rejected: %s", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(zf.Name)
		if !isRuntimeLibFile(base, spec) {
			continue
		}
		remaining := int64(maxRuntimeExtractedBytes) - totalExtracted
		if remaining <= 0 {
			return errors.New("runtime archive exceeds 256 MiB extracted size limit")
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		outPath := filepath.Join(stageDir, base)
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		totalExtracted += n
		if totalExtracted > maxRuntimeExtractedBytes {
			return errors.New("runtime archive exceeds 256 MiB extracted size limit")
		}
		if base == spec.primaryLib {
			foundPrimary = true
		}
	}
	if !foundPrimary {
		return errors.New("onnxruntime.dll not found in zip archive")
	}
	st, err := os.Stat(filepath.Join(stageDir, spec.primaryLib))
	if err != nil || st.Size() == 0 {
		return errors.New("verified primary ONNX Runtime library missing")
	}
	return commitStagedRuntimeDir(stageDir, destDir)
}

const maxONNXIONameBytes = 4096

type protoStreamReader struct {
	rs     io.ReadSeeker
	size   int64
	pos    int64
	buf    [4096]byte
	bufOff int
	bufLen int
}

func newProtoStreamReader(rs io.ReadSeeker, size int64) *protoStreamReader {
	return &protoStreamReader{rs: rs, size: size}
}

func (p *protoStreamReader) readByte(limit int64) (byte, error) {
	if p.pos >= limit {
		return 0, io.ErrUnexpectedEOF
	}
	if p.bufOff >= p.bufLen {
		n, err := p.rs.Read(p.buf[:])
		if n == 0 {
			if err == nil || errors.Is(err, io.EOF) {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
		p.bufOff = 0
		p.bufLen = n
	}
	b := p.buf[p.bufOff]
	p.bufOff++
	p.pos++
	return b, nil
}

func (p *protoStreamReader) readVarint(limit int64) (uint64, error) {
	var val uint64
	var shift uint
	for {
		b, err := p.readByte(limit)
		if err != nil {
			return 0, fmt.Errorf("malformed onnx protobuf: truncated varint: %w", err)
		}
		if shift == 63 && b > 1 {
			return 0, errors.New("malformed onnx protobuf: varint overflow")
		}
		val |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return val, nil
		}
		shift += 7
		if shift >= 64 {
			return 0, errors.New("malformed onnx protobuf: varint exceeds 64 bits")
		}
	}
}

func (p *protoStreamReader) skip(n uint64, limit int64) error {
	if p.pos > limit || n > uint64(limit-p.pos) {
		return fmt.Errorf("malformed onnx protobuf: length %d exceeds remaining %d bytes", n, limit-p.pos)
	}
	remBuf := uint64(p.bufLen - p.bufOff)
	if n <= remBuf {
		p.bufOff += int(n)
		p.pos += int64(n)
		return nil
	}
	target := p.pos + int64(n)
	if _, err := p.rs.Seek(target, io.SeekStart); err != nil {
		return err
	}
	p.pos = target
	p.bufOff = 0
	p.bufLen = 0
	return nil
}

func (p *protoStreamReader) readBytes(n uint64, limit int64, maxCopy int) ([]byte, error) {
	if p.pos > limit || n > uint64(limit-p.pos) {
		return nil, fmt.Errorf("malformed onnx protobuf: length %d exceeds remaining %d bytes", n, limit-p.pos)
	}
	if n > uint64(maxCopy) {
		return nil, fmt.Errorf("malformed onnx protobuf: string field length %d exceeds %d limit", n, maxCopy)
	}
	out := make([]byte, int(n))
	filled := 0
	for filled < len(out) {
		if p.bufOff < p.bufLen {
			copied := copy(out[filled:], p.buf[p.bufOff:p.bufLen])
			p.bufOff += copied
			p.pos += int64(copied)
			filled += copied
			continue
		}
		nr, err := p.rs.Read(p.buf[:])
		if nr == 0 {
			if err == nil || errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		p.bufOff = 0
		p.bufLen = nr
	}
	return out, nil
}

func (p *protoStreamReader) walkFields(end int64, onField func(fn uint64, wt uint64, valEnd int64) error) error {
	for p.pos < end {
		tag, err := p.readVarint(end)
		if err != nil {
			return err
		}
		fn, wt := tag>>3, tag&7
		if fn == 0 {
			return errors.New("malformed onnx protobuf: invalid field number 0")
		}
		switch wt {
		case 0:
			if _, err := p.readVarint(end); err != nil {
				return err
			}
		case 1:
			if err := p.skip(8, end); err != nil {
				return err
			}
		case 2:
			l, err := p.readVarint(end)
			if err != nil {
				return err
			}
			if p.pos > end || l > uint64(end-p.pos) {
				return fmt.Errorf("malformed onnx protobuf: length %d exceeds remaining %d bytes", l, end-p.pos)
			}
			valEnd := p.pos + int64(l)
			if err := onField(fn, wt, valEnd); err != nil {
				return err
			}
			if p.pos < valEnd {
				if err := p.skip(uint64(valEnd-p.pos), valEnd); err != nil {
					return err
				}
			}
		case 5:
			if err := p.skip(4, end); err != nil {
				return err
			}
		default:
			return fmt.Errorf("malformed onnx protobuf: unsupported wire type %d", wt)
		}
	}
	return nil
}

// extractONNXIONamesFromReader streams an ONNX ModelProto from rs, skipping large
// weight initializer fields via Seek so model weights are never loaded into Go heap.
func extractONNXIONamesFromReader(rs io.ReadSeeker, size int64) (inputName, outputName string, err error) {
	if size < 0 {
		return "", "", errors.New("invalid negative onnx model size")
	}
	p := newProtoStreamReader(rs, size)
	err = p.walkFields(size, func(fn, wt uint64, ge int64) error {
		if fn != 7 || wt != 2 { // ModelProto.graph
			return nil
		}
		return p.walkFields(ge, func(gfn, gwt uint64, ve int64) error {
			if (gfn != 11 && gfn != 12) || gwt != 2 { // GraphProto.input (11), output (12)
				return nil
			}
			return p.walkFields(ve, func(vfn, vwt uint64, ne int64) error {
				if vfn == 1 && vwt == 2 { // ValueInfoProto.name
					raw, rErr := p.readBytes(uint64(ne-p.pos), ne, maxONNXIONameBytes)
					if rErr != nil {
						return rErr
					}
					name := string(raw)
					if gfn == 11 && inputName == "" {
						inputName = name
					} else if gfn == 12 && outputName == "" {
						outputName = name
					}
				}
				return nil
			})
		})
	})
	if err != nil {
		return "", "", err
	}
	if inputName == "" {
		inputName = "input.1"
	}
	if outputName == "" {
		outputName = "output"
	}
	return inputName, outputName, nil
}

// extractONNXIONames reads the first graph input and first graph output name
// directly from ONNX ModelProto protobuf bytes with unsigned bounds checks.
func extractONNXIONames(data []byte) (inputName, outputName string, err error) {
	return extractONNXIONamesFromReader(bytes.NewReader(data), int64(len(data)))
}

func extractONNXIONamesFromFile(modelPath string) (string, string, error) {
	f, err := os.Open(modelPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	if st.IsDir() || st.Size() == 0 {
		return "", "", errors.New("invalid onnx model file")
	}
	return extractONNXIONamesFromReader(f, st.Size())
}

func (m *Manager) getModelIONames(spec catalogSpec, modelPath string) (string, string, error) {
	st, err := os.Stat(modelPath)
	if err != nil {
		return "", "", err
	}
	expected := strings.ToLower(strings.TrimSpace(spec.SHA256))

	m.mu.RLock()
	cached, ok := m.verifiedCache[spec.ID]
	m.mu.RUnlock()
	if ok && cached.hasIONames && cached.size == st.Size() && cached.mtime.Equal(st.ModTime()) && cached.sha256 == expected {
		return cached.inputName, cached.outputName, nil
	}

	inName, outName, err := extractONNXIONamesFromFile(modelPath)
	if err != nil {
		return "", "", err
	}

	m.mu.Lock()
	if m.verifiedCache == nil {
		m.verifiedCache = make(map[string]verifiedModelEntry)
	}
	entry := m.verifiedCache[spec.ID]
	if entry.size == st.Size() && entry.mtime.Equal(st.ModTime()) && entry.sha256 == expected {
		entry.inputName = inName
		entry.outputName = outName
		entry.hasIONames = true
		m.verifiedCache[spec.ID] = entry
	}
	m.mu.Unlock()
	return inName, outName, nil
}

type realORTSession struct {
	inTensor  *ort.Tensor[float32]
	outTensor *ort.Tensor[float32]
	session   *ort.AdvancedSession
}

func newRealORTSession(modelPath, inName, outName string, inW, inH int) (ortSessionRunner, error) {
	inTensor, err := ort.NewEmptyTensor[float32](ort.NewShape(1, 3, int64(inH), int64(inW)))
	if err != nil {
		return nil, fmt.Errorf("create input tensor: %w", err)
	}
	outTensor, err := ort.NewEmptyTensor[float32](ort.NewShape(1, 1, int64(inH), int64(inW)))
	if err != nil {
		_ = inTensor.Destroy()
		return nil, fmt.Errorf("create output tensor: %w", err)
	}
	session, err := ort.NewAdvancedSession(
		modelPath,
		[]string{inName},
		[]string{outName},
		[]ort.Value{inTensor},
		[]ort.Value{outTensor},
		nil,
	)
	if err != nil {
		_ = outTensor.Destroy()
		_ = inTensor.Destroy()
		return nil, fmt.Errorf("create onnx session: %w", err)
	}
	return &realORTSession{
		inTensor:  inTensor,
		outTensor: outTensor,
		session:   session,
	}, nil
}

func (s *realORTSession) Run(input []float32) ([]float32, error) {
	if s == nil || s.session == nil || s.inTensor == nil || s.outTensor == nil {
		return nil, errors.New("onnx session is closed")
	}
	dst := s.inTensor.GetData()
	if len(input) != len(dst) {
		return nil, fmt.Errorf("onnx input tensor length mismatch: got %d, want %d", len(input), len(dst))
	}
	copy(dst, input)
	if err := s.session.Run(); err != nil {
		return nil, fmt.Errorf("run onnx inference: %w", err)
	}
	src := s.outTensor.GetData()
	out := make([]float32, len(src))
	copy(out, src)
	return out, nil
}

func (s *realORTSession) Destroy() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.session != nil {
		if err := s.session.Destroy(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.session = nil
	}
	if s.outTensor != nil {
		if err := s.outTensor.Destroy(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.outTensor = nil
	}
	if s.inTensor != nil {
		if err := s.inTensor.Destroy(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.inTensor = nil
	}
	return firstErr
}

// ReleaseSession destroys the currently cached ORT session (if any).
func (m *Manager) ReleaseSession() {
	m.sessionMu.Lock()
	if m.activeSession != nil {
		_ = m.activeSession.session.Destroy()
		m.activeSession = nil
	}
	m.sessionMu.Unlock()
}

func (m *Manager) releaseSessionForModel(modelID string) {
	m.sessionMu.Lock()
	if m.activeSession != nil && m.activeSession.modelID == modelID {
		_ = m.activeSession.session.Destroy()
		m.activeSession = nil
	}
	m.sessionMu.Unlock()
}

func (m *Manager) runWithCachedSession(spec catalogSpec, modelPath, inName, outName string, inW, inH int, inputData []float32) ([]float32, error) {
	factory := m.sessionFactory
	if factory == nil {
		factory = newRealORTSession
	}

	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()

	sha := strings.ToLower(strings.TrimSpace(spec.SHA256))
	if m.activeSession != nil {
		cur := m.activeSession
		if cur.modelID != spec.ID || cur.modelPath != modelPath || cur.sha256 != sha ||
			cur.inName != inName || cur.outName != outName || cur.inW != inW || cur.inH != inH {
			_ = cur.session.Destroy()
			m.activeSession = nil
		}
	}
	if m.activeSession == nil {
		sess, err := factory(modelPath, inName, outName, inW, inH)
		if err != nil {
			return nil, err
		}
		m.activeSession = &cachedORTSession{
			modelID:   spec.ID,
			modelPath: modelPath,
			sha256:    sha,
			inName:    inName,
			outName:   outName,
			inW:       inW,
			inH:       inH,
			session:   sess,
		}
	}
	out, err := m.activeSession.session.Run(inputData)
	if err != nil {
		_ = m.activeSession.session.Destroy()
		m.activeSession = nil
		return nil, err
	}
	return out, nil
}

// StartInfer runs local ONNX cutout inference asynchronously on an uploaded RGBA artifact.
func (m *Manager) StartInfer(modelID, artifactID string) (Job, error) {
	m.mu.RLock()
	spec, ok := m.byID[modelID]
	m.mu.RUnlock()
	if !ok {
		return Job{}, fmt.Errorf("unknown model: %s", modelID)
	}
	modelPath := m.modelPath(spec)
	if st, err := os.Stat(modelPath); err != nil || st.Size() == 0 {
		return Job{}, fmt.Errorf("model %s is not installed", modelID)
	}
	if err := m.verifyModelOnDisk(spec, modelPath); err != nil {
		return Job{}, err
	}
	art, ok := m.Artifacts.Get(artifactID)
	if !ok {
		return Job{}, fmt.Errorf("unknown artifact: %s", artifactID)
	}
	if art.Width <= 0 || art.Height <= 0 || len(art.Data) != art.Width*art.Height*4 {
		return Job{}, errors.New("artifact is not a valid RGBA image")
	}

	sem := m.getInferSem()
	ctx, cancel := context.WithCancel(context.Background())
	jobID := m.nextJobID("inf", spec.ID)
	j := &Job{
		ID:       jobID,
		Kind:     "model.infer",
		State:    "queued",
		Progress: 0,
		ModelID:  spec.ID,
	}

	m.mu.Lock()
	m.jobs[jobID] = j
	m.inferCancel[jobID] = cancel
	cp := cloneJob(j)
	m.mu.Unlock()
	m.emitJob(cp)

	go m.runInfer(ctx, sem, spec, modelPath, art, jobID)
	return cp, nil
}

func (m *Manager) runInfer(ctx context.Context, sem chan struct{}, spec catalogSpec, modelPath string, art Artifact, jobID string) {
	defer func() {
		m.mu.Lock()
		delete(m.inferCancel, jobID)
		m.mu.Unlock()
	}()

	updateProgress := func(p float64) {
		m.mu.Lock()
		var cp Job
		if j, ok := m.jobs[jobID]; ok && j.State == "running" {
			j.Progress = p
			cp = cloneJob(j)
		}
		m.mu.Unlock()
		if cp.ID != "" {
			m.emitJob(cp)
		}
	}

	fail := func(code, msg string) {
		m.mu.Lock()
		var cp Job
		var emit bool
		if j, ok := m.jobs[jobID]; ok {
			prevState := j.State
			if errors.Is(ctx.Err(), context.Canceled) {
				j.State = "cancelled"
			} else {
				j.State = "failed"
				j.Error = &JobError{Code: code, Message: msg}
			}
			m.recordFinishedJobLocked(jobID)
			if prevState != "cancelled" {
				cp = cloneJob(j)
				emit = true
			}
		}
		m.mu.Unlock()
		if emit {
			m.emitJob(cp)
		}
	}

	// Acquire inference concurrency semaphore; allow immediate cancellation while queued.
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		fail("CANCELLED", "cancelled")
		return
	}
	if ctx.Err() != nil {
		fail("CANCELLED", "cancelled")
		return
	}

	// Transition from queued -> running once semaphore slot is held.
	m.mu.Lock()
	var startCP Job
	if j, ok := m.jobs[jobID]; ok {
		if j.State == "cancelled" {
			m.mu.Unlock()
			return
		}
		j.State = "running"
		j.Progress = 0.05
		startCP = cloneJob(j)
	}
	m.mu.Unlock()
	if startCP.ID != "" {
		m.emitJob(startCP)
	}

	if err := m.verifyModelOnDisk(spec, modelPath); err != nil {
		fail("CHECKSUM_MISMATCH", err.Error())
		return
	}
	if m.inferRunner == nil && m.sessionFactory == nil {
		if err := m.ensureRuntime(ctx); err != nil {
			fail("RUNTIME_ERROR", err.Error())
			return
		}
	}
	if ctx.Err() != nil {
		fail("CANCELLED", "cancelled")
		return
	}
	updateProgress(0.25)

	inName, outName, err := m.getModelIONames(spec, modelPath)
	if err != nil {
		fail("IO_ERROR", err.Error())
		return
	}

	inW, inH := spec.Input.Width, spec.Input.Height
	inputData := PreprocessRGBA(art.Data, art.Width, art.Height, inW, inH)
	if ctx.Err() != nil {
		fail("CANCELLED", "cancelled")
		return
	}
	updateProgress(0.45)

	var outData []float32
	if m.inferRunner != nil {
		outData, err = m.inferRunner(ctx, modelPath, inName, outName, inW, inH, inputData)
		if err != nil {
			fail("INFER_ERROR", err.Error())
			return
		}
	} else {
		outData, err = m.runWithCachedSession(spec, modelPath, inName, outName, inW, inH, inputData)
		if err != nil {
			fail("INFER_ERROR", err.Error())
			return
		}
	}
	if ctx.Err() != nil {
		fail("CANCELLED", "cancelled")
		return
	}
	updateProgress(0.85)

	maskBytes := TensorToMask(outData, inW, inH, art.Width, art.Height)
	maskMeta := m.Artifacts.PutBytes(maskBytes, "application/octet-stream", art.Width, art.Height)

	m.mu.Lock()
	var cp Job
	if j, ok := m.jobs[jobID]; ok {
		if j.State == "cancelled" {
			m.mu.Unlock()
			return
		}
		j.State = "completed"
		j.Progress = 1
		j.Result = &InferResult{
			ArtifactID: maskMeta.ArtifactID,
			Width:      art.Width,
			Height:     art.Height,
		}
		m.recordFinishedJobLocked(jobID)
		cp = cloneJob(j)
	}
	m.mu.Unlock()
	if cp.ID != "" {
		m.emitJob(cp)
	}
}
