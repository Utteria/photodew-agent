// SPDX-License-Identifier: MIT
package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultBaseURL serves verified ONNX models from PhotoDew's Cloudflare R2 CDN ($0 egress, China-friendly).
const (
	DefaultBaseURL            = "https://downloads.photodew.com/models/"
	maxFinishedJobs           = 200
	DefaultMaxConcurrentInfer = 1
)

type InputSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ModelInfo matches photoia's AgentModel contract (apps/v2/src/host/agent-client.ts).
type ModelInfo struct {
	ID              string    `json:"id"`
	Tier            string    `json:"tier"` // "fast" | "quality"
	File            string    `json:"file"`
	URL             string    `json:"url"`
	Bytes           int64     `json:"bytes"`
	SHA256          string    `json:"sha256"`
	License         string    `json:"license"`
	Input           InputSize `json:"input"`
	Installed       bool      `json:"installed"`
	InstalledBytes  int64     `json:"installedBytes"`
	LicenseAccepted bool      `json:"licenseAccepted"`
	Downloading     bool      `json:"downloading,omitempty"`
	Progress        float64   `json:"progress,omitempty"` // 0..1
	JobID           string    `json:"jobId,omitempty"`
	Error           string    `json:"error,omitempty"`
}

type JobError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Job matches photoia's AgentJob contract (apps/v2/src/host/agent-client.ts).
type Job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`  // "model.download" | "model.infer"
	State    string    `json:"state"` // queued | running | completed | failed | cancelled
	Progress float64   `json:"progress"`
	Error    *JobError `json:"error,omitempty"`
	Result   any       `json:"result,omitempty"`
	ModelID  string    `json:"modelId,omitempty"`
}

type catalogSpec struct {
	ID      string
	Tier    string
	File    string
	Bytes   int64
	SHA256  string
	Input   InputSize
	License string
}

// DefaultCatalog mirrors packages/ml-catalog/src/index.ts.
var defaultCatalog = []catalogSpec{
	{
		ID:      "u2netp",
		Tier:    "fast",
		File:    "u2netp.onnx",
		Bytes:   4_574_861,
		SHA256:  "309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8",
		Input:   InputSize{Width: 320, Height: 320},
		License: "Apache-2.0",
	},
	{
		ID:      "silueta",
		Tier:    "quality",
		File:    "silueta.onnx",
		Bytes:   44_173_029,
		SHA256:  "75da6c8d2f8096ec743d071951be73b4a8bc7b3e51d9a6625d63644f90ffeedb",
		Input:   InputSize{Width: 320, Height: 320},
		License: "Apache-2.0",
	},
}

type activeDownload struct {
	jobID  string
	cancel context.CancelFunc
}

type verifiedModelEntry struct {
	mtime      time.Time
	size       int64
	sha256     string
	inputName  string
	outputName string
	hasIONames bool
}

type ortSessionRunner interface {
	Run(input []float32) ([]float32, error)
	Destroy() error
}

type cachedORTSession struct {
	modelID   string
	modelPath string
	sha256    string
	inName    string
	outName   string
	inW       int
	inH       int
	session   ortSessionRunner
}

type Manager struct {
	mu               sync.RWMutex
	dir              string
	baseURL          string
	overrideErr      error
	specs            []catalogSpec
	byID             map[string]catalogSpec
	client           *http.Client
	jobSeq           atomic.Uint64
	jobs             map[string]*Job
	finishedJobOrder []string
	finishedJobSet   map[string]struct{}
	active           map[string]*activeDownload
	inferCancel      map[string]context.CancelFunc
	inferSem         chan struct{}
	lastErr          map[string]string
	verifiedCache    map[string]verifiedModelEntry
	onJobUpdate      func(Job)
	inferRunner      func(ctx context.Context, modelPath, inName, outName string, inW, inH int, input []float32) ([]float32, error)
	sessionFactory   func(modelPath, inName, outName string, inW, inH int) (ortSessionRunner, error)
	sessionMu        sync.Mutex
	activeSession    *cachedORTSession
	Artifacts        *ArtifactStore
}

func validateLoopbackOverrideURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid loopback mirror URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "http") {
		return "", fmt.Errorf("loopback mirror override requires http scheme, got %q", u.Scheme)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("loopback mirror override must not include userinfo, query, or fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" {
		return "", fmt.Errorf("loopback mirror override rejected non-loopback host %q", host)
	}
	portStr := u.Port()
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", fmt.Errorf("loopback mirror override requires explicit valid port, got %q", portStr)
	}
	return strings.TrimRight(u.String(), "/") + "/", nil
}

func isValidHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func defaultModelsDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return filepath.Join(os.TempDir(), "photodew-agent", "models")
	}
	return filepath.Join(base, "photodew-agent", "models")
}

func NewManager(dir string) *Manager {
	if strings.TrimSpace(dir) == "" {
		dir = defaultModelsDir()
	}
	specs := make([]catalogSpec, len(defaultCatalog))
	copy(specs, defaultCatalog)

	baseURL := DefaultBaseURL
	var overrideErr error
	if envURL := strings.TrimSpace(os.Getenv("PHOTODEW_MODELS_MIRROR_URL")); envURL != "" {
		if validated, err := validateLoopbackOverrideURL(envURL); err != nil {
			overrideErr = fmt.Errorf("PHOTODEW_MODELS_MIRROR_URL: %w", err)
		} else {
			baseURL = validated
			// Optional SHA-256/size overrides are ONLY honored when a valid loopback mirror is active.
			if rawOverrides := strings.TrimSpace(os.Getenv("PHOTODEW_MODELS_SHA256_OVERRIDES")); rawOverrides != "" {
				for _, item := range strings.Split(rawOverrides, ",") {
					kv := strings.SplitN(strings.TrimSpace(item), "=", 2)
					if len(kv) != 2 {
						continue
					}
					id := strings.TrimSpace(kv[0])
					parts := strings.SplitN(strings.TrimSpace(kv[1]), ":", 2)
					if len(parts) != 2 {
						continue
					}
					sha := strings.ToLower(strings.TrimSpace(parts[0]))
					sz, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
					if !isValidHexSHA256(sha) || err != nil || sz <= 0 {
						continue
					}
					for i := range specs {
						if specs[i].ID == id {
							specs[i].SHA256 = sha
							specs[i].Bytes = sz
						}
					}
				}
			}
		}
	}

	byID := make(map[string]catalogSpec, len(specs))
	for _, s := range specs {
		byID[s.ID] = s
	}
	return &Manager{
		dir:            dir,
		baseURL:        baseURL,
		overrideErr:    overrideErr,
		specs:          specs,
		byID:           byID,
		client:         &http.Client{Timeout: 10 * time.Minute},
		jobs:           make(map[string]*Job),
		finishedJobSet: make(map[string]struct{}),
		active:         make(map[string]*activeDownload),
		inferCancel:    make(map[string]context.CancelFunc),
		inferSem:       make(chan struct{}, DefaultMaxConcurrentInfer),
		lastErr:        make(map[string]string),
		verifiedCache:  make(map[string]verifiedModelEntry),
		Artifacts:      NewArtifactStore(),
	}
}

// SetMaxConcurrentInfer configures the maximum number of heavy ONNX inferences
// allowed to execute simultaneously. Values < 1 default to 1.
func (m *Manager) SetMaxConcurrentInfer(n int) {
	if n < 1 {
		n = 1
	}
	m.mu.Lock()
	m.inferSem = make(chan struct{}, n)
	m.mu.Unlock()
}

func (m *Manager) getInferSem() chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inferSem == nil {
		m.inferSem = make(chan struct{}, DefaultMaxConcurrentInfer)
	}
	return m.inferSem
}

func cloneJob(j *Job) Job {
	cp := *j
	if j.Error != nil {
		errCp := *j.Error
		cp.Error = &errCp
	}
	return cp
}

func isFinishedJobState(state string) bool {
	return state == "completed" || state == "failed" || state == "cancelled"
}

func (m *Manager) nextJobID(prefix, modelID string) string {
	seq := m.jobSeq.Add(1)
	return fmt.Sprintf("%s_%s_%d_%d", prefix, modelID, time.Now().UnixNano(), seq)
}

func (m *Manager) recordFinishedJobLocked(jobID string) {
	j, ok := m.jobs[jobID]
	if !ok || !isFinishedJobState(j.State) {
		return
	}
	if m.finishedJobSet == nil {
		m.finishedJobSet = make(map[string]struct{})
	}
	if _, already := m.finishedJobSet[jobID]; !already {
		m.finishedJobSet[jobID] = struct{}{}
		m.finishedJobOrder = append(m.finishedJobOrder, jobID)
	}
	for len(m.finishedJobOrder) > maxFinishedJobs {
		oldestID := m.finishedJobOrder[0]
		m.finishedJobOrder[0] = ""
		m.finishedJobOrder = m.finishedJobOrder[1:]
		delete(m.finishedJobSet, oldestID)
		if oldJob, exists := m.jobs[oldestID]; exists && isFinishedJobState(oldJob.State) {
			delete(m.jobs, oldestID)
		}
	}
	if len(m.finishedJobOrder) == maxFinishedJobs && cap(m.finishedJobOrder) > maxFinishedJobs*2 {
		compacted := make([]string, len(m.finishedJobOrder), maxFinishedJobs)
		copy(compacted, m.finishedJobOrder)
		m.finishedJobOrder = compacted
	}
}

// verifyModelOnDisk verifies that modelPath matches spec.SHA256, caching
// verified (mtime, size, sha256) tuples in memory to avoid redundant hashing.
func (m *Manager) verifyModelOnDisk(spec catalogSpec, modelPath string) error {
	expected := strings.ToLower(strings.TrimSpace(spec.SHA256))
	if len(expected) != 64 {
		return fmt.Errorf("model %s missing pinned SHA-256 checksum", spec.ID)
	}
	st, err := os.Stat(modelPath)
	if err != nil {
		return err
	}
	if st.IsDir() || st.Size() == 0 {
		return fmt.Errorf("model %s is not a valid file", spec.ID)
	}

	m.mu.RLock()
	cached, ok := m.verifiedCache[spec.ID]
	m.mu.RUnlock()
	if ok && cached.size == st.Size() && cached.mtime.Equal(st.ModTime()) && cached.sha256 == expected {
		return nil
	}

	f, err := os.Open(modelPath)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(hasher, f)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	if got != expected {
		return fmt.Errorf("model %s on-disk SHA-256 mismatch: expected %s, got %s", spec.ID, expected[:12], got[:12])
	}

	m.mu.Lock()
	if m.verifiedCache == nil {
		m.verifiedCache = make(map[string]verifiedModelEntry)
	}
	m.verifiedCache[spec.ID] = verifiedModelEntry{
		mtime:  st.ModTime(),
		size:   st.Size(),
		sha256: got,
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) SetOnJobUpdate(fn func(Job)) {
	m.mu.Lock()
	m.onJobUpdate = fn
	m.mu.Unlock()
}

func (m *Manager) emitJob(j Job) {
	m.mu.RLock()
	fn := m.onJobUpdate
	m.mu.RUnlock()
	if fn != nil {
		fn(j)
	}
}

func (m *Manager) modelPath(spec catalogSpec) string {
	return filepath.Join(m.dir, spec.File)
}

func (m *Manager) modelURL(spec catalogSpec) string {
	base := m.baseURL
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + spec.File
}

// List returns the full catalog with live installation and download progress status.
func (m *Manager) List() []ModelInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]ModelInfo, 0, len(m.specs))
	for _, s := range m.specs {
		info := ModelInfo{
			ID:      s.ID,
			Tier:    s.Tier,
			File:    s.File,
			URL:     m.modelURL(s),
			Bytes:   s.Bytes,
			SHA256:  s.SHA256,
			License: s.License,
			Input:   s.Input,
			Error:   m.lastErr[s.ID],
		}
		if st, err := os.Stat(m.modelPath(s)); err == nil && !st.IsDir() && st.Size() > 0 {
			info.Installed = true
			info.InstalledBytes = st.Size()
			info.LicenseAccepted = true
		}
		if act, ok := m.active[s.ID]; ok {
			if j, ok2 := m.jobs[act.jobID]; ok2 && (j.State == "queued" || j.State == "running") {
				info.Downloading = true
				info.Progress = j.Progress
				info.JobID = j.ID
			}
		}
		out = append(out, info)
	}
	return out
}

// StorageBytes returns total bytes currently used by installed models on disk.
func (m *Manager) StorageBytes() int64 {
	var total int64
	for _, item := range m.List() {
		total += item.InstalledBytes
	}
	return total
}

// GetJob returns a copy of a tracked job by ID.
func (m *Manager) GetJob(jobID string) (Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return Job{}, false
	}
	cp := *j
	if j.Error != nil {
		errCp := *j.Error
		cp.Error = &errCp
	}
	return cp, true
}

// StartDownload starts (or attaches to an in-flight) verified download for modelID.
func (m *Manager) StartDownload(modelID string, licenseAccepted bool) (Job, error) {
	if m.overrideErr != nil {
		return Job{}, m.overrideErr
	}
	if !licenseAccepted {
		return Job{}, errors.New("model license must be accepted")
	}
	m.mu.Lock()
	spec, ok := m.byID[modelID]
	if !ok {
		m.mu.Unlock()
		return Job{}, fmt.Errorf("unknown model: %s", modelID)
	}
	if act, exists := m.active[modelID]; exists {
		if j, ok2 := m.jobs[act.jobID]; ok2 && (j.State == "queued" || j.State == "running") {
			cp := *j
			m.mu.Unlock()
			return cp, nil
		}
	}
	// If already installed and non-empty, return completed job immediately.
	if st, err := os.Stat(m.modelPath(spec)); err == nil && !st.IsDir() && st.Size() == spec.Bytes {
		jobID := m.nextJobID("dl", spec.ID)
		j := &Job{ID: jobID, Kind: "model.download", State: "completed", Progress: 1, ModelID: spec.ID}
		m.jobs[jobID] = j
		m.recordFinishedJobLocked(jobID)
		delete(m.lastErr, spec.ID)
		cp := cloneJob(j)
		m.mu.Unlock()
		return cp, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	jobID := m.nextJobID("dl", spec.ID)
	j := &Job{
		ID:       jobID,
		Kind:     "model.download",
		State:    "running",
		Progress: 0,
		ModelID:  spec.ID,
	}
	m.jobs[jobID] = j
	m.active[spec.ID] = &activeDownload{jobID: jobID, cancel: cancel}
	delete(m.lastErr, spec.ID)
	cp := cloneJob(j)
	m.mu.Unlock()

	go m.runDownload(ctx, spec, jobID)
	return cp, nil
}

func (m *Manager) runDownload(ctx context.Context, spec catalogSpec, jobID string) {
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
				m.lastErr[spec.ID] = msg
			}
			m.recordFinishedJobLocked(jobID)
			if prevState != "cancelled" {
				cp = cloneJob(j)
				emit = true
			}
		}
		if act, ok := m.active[spec.ID]; ok && act.jobID == jobID {
			delete(m.active, spec.ID)
		}
		m.mu.Unlock()
		if emit {
			m.emitJob(cp)
		}
	}

	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		fail("IO_ERROR", err.Error())
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.modelURL(spec), nil)
	if err != nil {
		fail("REQUEST_ERROR", err.Error())
		return
	}
	req.Header.Set("User-Agent", "PhotoDew-Agent/0.7.5")
	resp, err := m.client.Do(req)
	if err != nil {
		fail("NETWORK_ERROR", err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fail("HTTP_ERROR", fmt.Sprintf("download HTTP %d", resp.StatusCode))
		return
	}

	if strings.TrimSpace(spec.SHA256) == "" {
		fail("CHECKSUM_MISSING", "model missing pinned SHA-256 checksum")
		return
	}

	tmpPath := m.modelPath(spec) + fmt.Sprintf(".%d.part", time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		fail("IO_ERROR", err.Error())
		return
	}

	hasher := sha256.New()
	total := spec.Bytes
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	maxAllowed := spec.Bytes + (1 << 20)
	if maxAllowed <= 0 {
		maxAllowed = 256 << 20
	}
	limitedBody := io.LimitReader(resp.Body, maxAllowed+1)
	buf := make([]byte, 64*1024)
	var written int64
	lastEmitTime := time.Now()
	lastEmitProgress := 0.0

	for {
		n, rErr := limitedBody.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxAllowed {
				f.Close()
				_ = os.Remove(tmpPath)
				fail("SIZE_LIMIT_EXCEEDED", fmt.Sprintf("model download exceeds size limit (%d bytes)", maxAllowed))
				return
			}
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				f.Close()
				_ = os.Remove(tmpPath)
				fail("IO_ERROR", wErr.Error())
				return
			}
			_, _ = hasher.Write(buf[:n])
			if total > 0 {
				prog := float64(written) / float64(total)
				if prog > 0.99 {
					prog = 0.99
				}
				now := time.Now()
				if prog-lastEmitProgress >= 0.05 || now.Sub(lastEmitTime) >= 250*time.Millisecond {
					m.mu.Lock()
					var cp Job
					if j, ok := m.jobs[jobID]; ok {
						j.Progress = prog
						if j.State == "running" {
							cp = cloneJob(j)
						}
					}
					m.mu.Unlock()
					if cp.ID != "" {
						m.emitJob(cp)
					}
					lastEmitProgress = prog
					lastEmitTime = now
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			f.Close()
			_ = os.Remove(tmpPath)
			fail("DOWNLOAD_ERROR", rErr.Error())
			return
		}
	}

	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		fail("IO_ERROR", err.Error())
		return
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotHash, spec.SHA256) {
		_ = os.Remove(tmpPath)
		fail("CHECKSUM_MISMATCH", fmt.Sprintf("SHA-256 mismatch: expected %s, got %s", spec.SHA256[:12], gotHash[:12]))
		return
	}

	dst := m.modelPath(spec)
	m.releaseSessionForModel(spec.ID)
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		fail("IO_ERROR", err.Error())
		return
	}

	m.mu.Lock()
	var cp Job
	if j, ok := m.jobs[jobID]; ok {
		j.State = "completed"
		j.Progress = 1
		m.recordFinishedJobLocked(jobID)
		cp = cloneJob(j)
	}
	if act, ok := m.active[spec.ID]; ok && act.jobID == jobID {
		delete(m.active, spec.ID)
	}
	delete(m.lastErr, spec.ID)
	delete(m.verifiedCache, spec.ID)
	m.mu.Unlock()
	if cp.ID != "" {
		m.emitJob(cp)
	}
}

// CancelJob cancels an in-flight download or inference job and returns the
// latest job snapshot (for Web AgentClient compatibility) alongside whether an
// active job was cancelled.
func (m *Manager) CancelJob(jobID string) (Job, bool) {
	m.mu.Lock()
	cancelled := false
	for _, act := range m.active {
		if act.jobID == jobID {
			act.cancel()
			cancelled = true
			break
		}
	}
	if !cancelled {
		if cancel, ok := m.inferCancel[jobID]; ok {
			cancel()
			cancelled = true
		}
	}
	var cp Job
	var found bool
	if j, ok := m.jobs[jobID]; ok {
		if cancelled && (j.State == "queued" || j.State == "running") {
			j.State = "cancelled"
			m.recordFinishedJobLocked(jobID)
		}
		cp = cloneJob(j)
		found = true
	}
	m.mu.Unlock()
	if cancelled && found {
		m.emitJob(cp)
	}
	return cp, cancelled
}

// Remove deletes an installed model from disk, cancels any in-flight download,
// and releases any cached ORT session for that model.
func (m *Manager) Remove(modelID string) (bool, error) {
	m.mu.Lock()
	spec, ok := m.byID[modelID]
	if !ok {
		m.mu.Unlock()
		return false, fmt.Errorf("unknown model: %s", modelID)
	}
	if act, exists := m.active[modelID]; exists {
		act.cancel()
		delete(m.active, modelID)
	}
	delete(m.lastErr, modelID)
	delete(m.verifiedCache, modelID)
	dst := m.modelPath(spec)
	m.mu.Unlock()

	m.releaseSessionForModel(modelID)

	if err := os.Remove(dst); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// OpenModelFile opens an installed model file for streaming after verifying
// via Lstat and open fd Stat that it is a non-empty regular non-symlink file.
func (m *Manager) OpenModelFile(modelID string) (*os.File, os.FileInfo, ModelInfo, bool) {
	m.mu.RLock()
	spec, ok := m.byID[modelID]
	m.mu.RUnlock()
	if !ok {
		return nil, nil, ModelInfo{}, false
	}
	p := m.modelPath(spec)
	linfo, err := os.Lstat(p)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() || linfo.Size() == 0 {
		return nil, nil, ModelInfo{}, false
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, ModelInfo{}, false
	}
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) || finfo.Size() == 0 {
		_ = f.Close()
		return nil, nil, ModelInfo{}, false
	}
	return f, finfo, ModelInfo{
		ID:              spec.ID,
		Tier:            spec.Tier,
		File:            spec.File,
		Bytes:           spec.Bytes,
		SHA256:          spec.SHA256,
		License:         spec.License,
		Input:           spec.Input,
		Installed:       true,
		InstalledBytes:  finfo.Size(),
		LicenseAccepted: true,
	}, true
}

// ReadModelFile returns the raw bytes of an installed model by ID (never accepts file paths).
func (m *Manager) ReadModelFile(modelID string) ([]byte, ModelInfo, bool) {
	m.mu.RLock()
	spec, ok := m.byID[modelID]
	m.mu.RUnlock()
	if !ok {
		return nil, ModelInfo{}, false
	}
	data, err := os.ReadFile(m.modelPath(spec))
	if err != nil || len(data) == 0 {
		return nil, ModelInfo{}, false
	}
	return data, ModelInfo{
		ID:              spec.ID,
		Tier:            spec.Tier,
		File:            spec.File,
		Bytes:           spec.Bytes,
		SHA256:          spec.SHA256,
		License:         spec.License,
		Input:           spec.Input,
		Installed:       true,
		InstalledBytes:  int64(len(data)),
		LicenseAccepted: true,
	}, true
}
