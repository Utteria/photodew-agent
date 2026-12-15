// SPDX-License-Identifier: MIT
package icc

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildMinimalICC(desc, colorSpace, deviceClass string) []byte {
	descPayload := make([]byte, 12+len(desc)+1)
	copy(descPayload[0:4], "desc")
	binary.BigEndian.PutUint32(descPayload[8:12], uint32(len(desc)+1))
	copy(descPayload[12:], desc)

	tagOffset := 128 + 4 + 12
	buf := make([]byte, tagOffset+len(descPayload))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
	copy(buf[12:16], deviceClass)
	copy(buf[16:20], colorSpace)
	copy(buf[36:40], "acsp")
	binary.BigEndian.PutUint32(buf[128:132], 1)
	copy(buf[132:136], "desc")
	binary.BigEndian.PutUint32(buf[136:140], uint32(tagOffset))
	binary.BigEndian.PutUint32(buf[140:144], uint32(len(descPayload)))
	copy(buf[tagOffset:], descPayload)
	return buf
}

func TestInspectAndScanICCProfiles(t *testing.T) {
	dir := t.TempDir()
	validICC := buildMinimalICC("Display P3 Test", "RGB ", "mntr")
	if err := os.WriteFile(filepath.Join(dir, "p3.icc"), validICC, 0o644); err != nil {
		t.Fatal(err)
	}
	// Invalid file without "acsp" magic must be ignored
	if err := os.WriteFile(filepath.Join(dir, "corrupt.icc"), make([]byte, 200), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{dirs: []string{dir}, byRef: make(map[string]ProfileEntry)}
	count := reg.Refresh()
	if count != 1 {
		t.Fatalf("expected 1 valid ICC profile, got %d", count)
	}
	list := reg.List()
	if list[0].Name != "Display P3 Test" || list[0].ColorSpace != "RGB" || list[0].DeviceClass != "display" {
		t.Fatalf("unexpected parsed ICC metadata: %+v", list[0])
	}
	data, _, ok := reg.ReadProfile(list[0].ProfileRef)
	if !ok || len(data) != len(validICC) {
		t.Fatalf("expected to read raw ICC bytes, ok=%v len=%d", ok, len(data))
	}
}
