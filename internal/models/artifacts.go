// SPDX-License-Identifier: MIT
package models

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	MaxArtifactBytes      = 128 << 20        // 128 MiB max single raw RGBA upload
	MaxTotalArtifactBytes = 512 << 20        // 512 MiB default total resident artifact RAM budget
	DefaultArtifactTTL    = 15 * time.Minute // 15m default artifact entry TTL
	maxArtifacts          = 32
)

type ArtifactMeta struct {
	ArtifactID string `json:"artifactId"`
	SHA256     string `json:"sha256"`
	Bytes      int    `json:"bytes"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Mime       string `json:"mime,omitempty"`
}

// Artifact holds an immutable binary artifact stored in memory.
// Callers reading Artifact.Data MUST treat the returned byte slice as read-only.
type Artifact struct {
	ArtifactMeta
	Data      []byte
	CreatedAt time.Time
}

type ArtifactStore struct {
	mu         sync.Mutex
	order      []string // LRU order: least-recently-used at index 0, most-recently-used at end
	items      map[string]Artifact
	totalBytes int64
	maxBytes   int64
	maxItems   int
	ttl        time.Duration
	now        func() time.Time
}

func NewArtifactStore() *ArtifactStore {
	return NewArtifactStoreWithLimits(MaxTotalArtifactBytes, DefaultArtifactTTL, time.Now)
}

// NewArtifactStoreWithLimits creates an ArtifactStore with custom total byte budget,
// TTL, and clock function (primarily for deterministic unit testing). Non-positive
// limits or nil clock fall back to production defaults.
func NewArtifactStoreWithLimits(maxTotalBytes int64, ttl time.Duration, now func() time.Time) *ArtifactStore {
	if maxTotalBytes <= 0 {
		maxTotalBytes = MaxTotalArtifactBytes
	}
	if ttl <= 0 {
		ttl = DefaultArtifactTTL
	}
	if now == nil {
		now = time.Now
	}
	return &ArtifactStore{
		items:    make(map[string]Artifact),
		maxBytes: maxTotalBytes,
		maxItems: maxArtifacts,
		ttl:      ttl,
		now:      now,
	}
}

func newArtifactID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "art_" + hex.EncodeToString(b)
}

func (s *ArtifactStore) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *ArtifactStore) ensureDefaultsLocked() {
	if s.items == nil {
		s.items = make(map[string]Artifact)
	}
	if s.maxBytes <= 0 {
		s.maxBytes = MaxTotalArtifactBytes
	}
	if s.maxItems <= 0 {
		s.maxItems = maxArtifacts
	}
	if s.ttl <= 0 {
		s.ttl = DefaultArtifactTTL
	}
}

func (s *ArtifactStore) evictExpiredLocked(now time.Time) {
	if s.ttl <= 0 || len(s.order) == 0 {
		return
	}
	kept := s.order[:0]
	for _, id := range s.order {
		a, ok := s.items[id]
		if !ok {
			continue
		}
		if !a.CreatedAt.IsZero() && now.Sub(a.CreatedAt) >= s.ttl {
			s.totalBytes -= int64(len(a.Data))
			if s.totalBytes < 0 {
				s.totalBytes = 0
			}
			delete(s.items, id)
			continue
		}
		kept = append(kept, id)
	}
	for i := len(kept); i < len(s.order); i++ {
		s.order[i] = ""
	}
	s.order = kept
}

func (s *ArtifactStore) touchLocked(id string) {
	for i, existing := range s.order {
		if existing == id {
			if i == len(s.order)-1 {
				return
			}
			copy(s.order[i:], s.order[i+1:])
			s.order[len(s.order)-1] = id
			return
		}
	}
	s.order = append(s.order, id)
}

func (s *ArtifactStore) TotalBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDefaultsLocked()
	s.evictExpiredLocked(s.clockNow())
	return s.totalBytes
}

// PutRGBA validates RGBA dimensions and stores rgba in the ArtifactStore.
// Ownership of rgba transfers to the store (no full-slice copy is performed);
// callers MUST NOT mutate rgba after calling PutRGBA.
func (s *ArtifactStore) PutRGBA(rgba []byte, width, height int) (ArtifactMeta, error) {
	if width <= 0 || height <= 0 || width > 16384 || height > 16384 {
		return ArtifactMeta{}, fmt.Errorf("invalid image dimensions: %dx%d", width, height)
	}
	expected := int64(width) * int64(height) * 4
	if int64(len(rgba)) != expected {
		return ArtifactMeta{}, fmt.Errorf("RGBA byte length mismatch: got %d, expected %d", len(rgba), expected)
	}
	maxSingle := int64(MaxArtifactBytes)
	s.mu.Lock()
	s.ensureDefaultsLocked()
	if s.maxBytes > 0 && s.maxBytes < maxSingle {
		maxSingle = s.maxBytes
	}
	s.mu.Unlock()
	if int64(len(rgba)) > maxSingle {
		return ArtifactMeta{}, errors.New("artifact exceeds size limit")
	}
	return s.PutBytes(rgba, "image/x-rgba", width, height), nil
}

// PutBytes stores data in the ArtifactStore and enforces TTL and LRU total-byte
// budgets. To avoid doubling peak RAM for large images/masks, PutBytes takes
// ownership of data directly without copying its backing array (clipping
// capacity via data[:len(data):len(data)]). Callers MUST NOT mutate data after
// calling PutBytes; callers that reuse mutable buffers should call PutBytesCopy.
func (s *ArtifactStore) PutBytes(data []byte, mime string, width, height int) ArtifactMeta {
	owned := data[:len(data):len(data)]
	sum := sha256.Sum256(owned)
	meta := ArtifactMeta{
		ArtifactID: newArtifactID(),
		SHA256:     hex.EncodeToString(sum[:]),
		Bytes:      len(owned),
		Width:      width,
		Height:     height,
		Mime:       mime,
	}

	s.mu.Lock()
	s.ensureDefaultsLocked()
	now := s.clockNow()
	s.evictExpiredLocked(now)

	s.items[meta.ArtifactID] = Artifact{
		ArtifactMeta: meta,
		Data:         owned,
		CreatedAt:    now,
	}
	s.order = append(s.order, meta.ArtifactID)
	s.totalBytes += int64(len(owned))

	for len(s.order) > 0 && (len(s.order) > s.maxItems || (s.maxBytes > 0 && s.totalBytes > s.maxBytes)) {
		oldest := s.order[0]
		s.order[0] = ""
		s.order = s.order[1:]
		if old, ok := s.items[oldest]; ok {
			s.totalBytes -= int64(len(old.Data))
			if s.totalBytes < 0 {
				s.totalBytes = 0
			}
			delete(s.items, oldest)
		}
	}
	if len(s.order) == 0 {
		s.order = nil
	} else if cap(s.order) > s.maxItems*2 {
		compacted := make([]string, len(s.order), s.maxItems)
		copy(compacted, s.order)
		s.order = compacted
	}
	s.mu.Unlock()
	return meta
}

// PutBytesCopy defensively copies data before storing it in the ArtifactStore.
// Use this when the caller may continue mutating data after insertion.
func (s *ArtifactStore) PutBytesCopy(data []byte, mime string, width, height int) ArtifactMeta {
	cp := make([]byte, len(data))
	copy(cp, data)
	return s.PutBytes(cp, mime, width, height)
}

// Get retrieves an unexpired artifact by ID and refreshes its LRU recency.
// The returned Artifact.Data slice MUST be treated as read-only by callers.
func (s *ArtifactStore) Get(id string) (Artifact, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDefaultsLocked()
	s.evictExpiredLocked(s.clockNow())
	a, ok := s.items[id]
	if !ok {
		return Artifact{}, false
	}
	s.touchLocked(id)
	return a, true
}
