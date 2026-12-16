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
	MaxArtifactBytes = 128 << 20 // 128 MB max raw RGBA upload
	maxArtifacts     = 32
)

type ArtifactMeta struct {
	ArtifactID string `json:"artifactId"`
	SHA256     string `json:"sha256"`
	Bytes      int    `json:"bytes"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Mime       string `json:"mime,omitempty"`
}

type Artifact struct {
	ArtifactMeta
	Data      []byte
	CreatedAt time.Time
}

type ArtifactStore struct {
	mu    sync.RWMutex
	order []string
	items map[string]Artifact
}

func NewArtifactStore() *ArtifactStore {
	return &ArtifactStore{
		items: make(map[string]Artifact),
	}
}

func newArtifactID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "art_" + hex.EncodeToString(b)
}

func (s *ArtifactStore) PutRGBA(rgba []byte, width, height int) (ArtifactMeta, error) {
	if width <= 0 || height <= 0 || width > 16384 || height > 16384 {
		return ArtifactMeta{}, fmt.Errorf("invalid image dimensions: %dx%d", width, height)
	}
	expected := width * height * 4
	if len(rgba) != expected {
		return ArtifactMeta{}, fmt.Errorf("RGBA byte length mismatch: got %d, expected %d", len(rgba), expected)
	}
	if len(rgba) > MaxArtifactBytes {
		return ArtifactMeta{}, errors.New("artifact exceeds size limit")
	}
	return s.PutBytes(rgba, "image/x-rgba", width, height), nil
}

func (s *ArtifactStore) PutBytes(data []byte, mime string, width, height int) ArtifactMeta {
	sum := sha256.Sum256(data)
	cp := make([]byte, len(data))
	copy(cp, data)
	meta := ArtifactMeta{
		ArtifactID: newArtifactID(),
		SHA256:     hex.EncodeToString(sum[:]),
		Bytes:      len(cp),
		Width:      width,
		Height:     height,
		Mime:       mime,
	}
	s.mu.Lock()
	s.items[meta.ArtifactID] = Artifact{
		ArtifactMeta: meta,
		Data:         cp,
		CreatedAt:    time.Now(),
	}
	s.order = append(s.order, meta.ArtifactID)
	for len(s.order) > maxArtifacts {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.items, oldest)
	}
	s.mu.Unlock()
	return meta
}

func (s *ArtifactStore) Get(id string) (Artifact, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.items[id]
	return a, ok
}
