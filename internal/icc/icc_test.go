// SPDX-License-Identifier: MIT
package icc

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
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

type mlucRecord struct {
	lang    string
	country string
	text    string
}

func buildICCWithMLUC(records []mlucRecord, colorSpace, deviceClass string) []byte {
	recSize := 12
	headerLen := 16 + len(records)*recSize
	var strPool []byte
	offsets := make([]int, len(records))
	lengths := make([]int, len(records))
	for i, r := range records {
		offsets[i] = headerLen + len(strPool)
		encoded := utf16.Encode([]rune(r.text))
		lengths[i] = len(encoded) * 2
		for _, u := range encoded {
			var b [2]byte
			binary.BigEndian.PutUint16(b[:], u)
			strPool = append(strPool, b[:]...)
		}
	}

	mluc := make([]byte, headerLen+len(strPool))
	copy(mluc[0:4], "mluc")
	binary.BigEndian.PutUint32(mluc[8:12], uint32(len(records)))
	binary.BigEndian.PutUint32(mluc[12:16], uint32(recSize))
	for i, r := range records {
		base := 16 + i*recSize
		copy(mluc[base:base+2], r.lang)
		copy(mluc[base+2:base+4], r.country)
		binary.BigEndian.PutUint32(mluc[base+4:base+8], uint32(lengths[i]))
		binary.BigEndian.PutUint32(mluc[base+8:base+12], uint32(offsets[i]))
	}
	copy(mluc[headerLen:], strPool)

	tagOffset := 128 + 4 + 12
	buf := make([]byte, tagOffset+len(mluc))
	binary.BigEndian.PutUint32(buf[0:4], uint32(len(buf)))
	copy(buf[12:16], deviceClass)
	copy(buf[16:20], colorSpace)
	copy(buf[36:40], "acsp")
	binary.BigEndian.PutUint32(buf[128:132], 1)
	copy(buf[132:136], "desc")
	binary.BigEndian.PutUint32(buf[136:140], uint32(tagOffset))
	binary.BigEndian.PutUint32(buf[140:144], uint32(len(mluc)))
	copy(buf[tagOffset:], mluc)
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

func TestICCv4MLUCDescriptionsAndMultiLocale(t *testing.T) {
	dir := t.TempDir()

	// Single-record ICC v4 mluc with non-ASCII UTF-16BE characters
	single := buildICCWithMLUC([]mlucRecord{
		{lang: "ja", country: "JP", text: "Display P3 — 日本語"},
	}, "RGB ", "mntr")
	if err := os.WriteFile(filepath.Join(dir, "single-v4.icc"), single, 0o644); err != nil {
		t.Fatal(err)
	}

	// Multi-record ICC v4 mluc: non-English first, enUS second -> must prefer enUS
	multi := buildICCWithMLUC([]mlucRecord{
		{lang: "fr", country: "FR", text: "Profil CMJN Presse"},
		{lang: "en", country: "US", text: "US Web Coated CMYK v4"},
	}, "CMYK", "prtr")
	if err := os.WriteFile(filepath.Join(dir, "multi-v4.icm"), multi, 0o644); err != nil {
		t.Fatal(err)
	}

	// Multi-record ICC v4 mluc where record 0 is empty and record 1 has valid description
	fallbackRec := buildICCWithMLUC([]mlucRecord{
		{lang: "de", country: "DE", text: ""},
		{lang: "zh", country: "CN", text: "sRGB 色彩空间"},
	}, "GRAY", "spac")
	if err := os.WriteFile(filepath.Join(dir, "fallback-v4.icc"), fallbackRec, 0o644); err != nil {
		t.Fatal(err)
	}

	// Duplicate name + colorSpace must be deduplicated
	if err := os.WriteFile(filepath.Join(dir, "multi-v4-dup.icc"), multi, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{dirs: []string{dir}, byRef: make(map[string]ProfileEntry)}
	if count := reg.Refresh(); count != 3 {
		t.Fatalf("expected 3 deduplicated ICC v4 profiles, got %d: %+v", count, reg.List())
	}

	byName := make(map[string]ProfileEntry)
	for _, p := range reg.List() {
		byName[p.Name] = p
	}

	if p, ok := byName["Display P3 — 日本語"]; !ok || p.ColorSpace != "RGB" || p.DeviceClass != "display" {
		t.Errorf("single mluc profile mismatch: ok=%v entry=%+v", ok, p)
	}
	if p, ok := byName["US Web Coated CMYK v4"]; !ok || p.ColorSpace != "CMYK" || p.DeviceClass != "output" {
		t.Errorf("multi mluc enUS preference failed: ok=%v entry=%+v (all=%+v)", ok, p, reg.List())
	}
	if p, ok := byName["sRGB 色彩空间"]; !ok || p.ColorSpace != "GRAY" || p.DeviceClass != "colorspace" {
		t.Errorf("mluc fallback to non-empty second record failed: ok=%v entry=%+v", ok, p)
	}

	// JSON output must never expose filesystem path
	rawJSON, err := json.Marshal(reg.List())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), dir) {
		t.Fatalf("JSON output leaked local directory path: %s", string(rawJSON))
	}
}

func TestICCMalformedAndTruncatedProfilesSafe(t *testing.T) {
	dir := t.TempDir()

	// 1. Truncated file (< 128 bytes) must be rejected
	if err := os.WriteFile(filepath.Join(dir, "too-short.icc"), []byte("acsp"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Valid 128-byte header with empty color space & unknown device class -> falls back to filename & defaults
	hdrOnly := make([]byte, 128)
	copy(hdrOnly[36:40], "acsp")
	if err := os.WriteFile(filepath.Join(dir, "HeaderOnly.icc"), hdrOnly, 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Truncated tag table (tagCount=50 but only 140 bytes) -> no panic, filename fallback
	truncTags := make([]byte, 140)
	copy(truncTags[12:16], "scnr")
	copy(truncTags[16:20], "Lab ")
	copy(truncTags[36:40], "acsp")
	binary.BigEndian.PutUint32(truncTags[128:132], 50)
	if err := os.WriteFile(filepath.Join(dir, "TruncatedTags.icc"), truncTags, 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Out-of-bounds / uint32-overflow tagOffset & tagSize in desc tag -> no panic, filename fallback
	oobTag := make([]byte, 160)
	copy(oobTag[12:16], "abst")
	copy(oobTag[16:20], "RGB ")
	copy(oobTag[36:40], "acsp")
	binary.BigEndian.PutUint32(oobTag[128:132], 1)
	copy(oobTag[132:136], "desc")
	binary.BigEndian.PutUint32(oobTag[136:140], 0xfffffff0)
	binary.BigEndian.PutUint32(oobTag[140:144], 0x00000100)
	if err := os.WriteFile(filepath.Join(dir, "OverflowTag.icc"), oobTag, 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Truncated mluc payload with out-of-bounds strOff/strLen -> no panic, filename fallback
	badMluc := make([]byte, 180)
	copy(badMluc[12:16], "link")
	copy(badMluc[16:20], "CMYK")
	copy(badMluc[36:40], "acsp")
	binary.BigEndian.PutUint32(badMluc[128:132], 1)
	copy(badMluc[132:136], "desc")
	binary.BigEndian.PutUint32(badMluc[136:140], 144)
	binary.BigEndian.PutUint32(badMluc[140:144], 36)
	copy(badMluc[144:148], "mluc")
	binary.BigEndian.PutUint32(badMluc[152:156], 2)          // recCount = 2
	binary.BigEndian.PutUint32(badMluc[156:160], 12)         // recSize = 12
	binary.BigEndian.PutUint32(badMluc[164:168], 0xffffff00) // huge strLen
	binary.BigEndian.PutUint32(badMluc[168:172], 28)
	if err := os.WriteFile(filepath.Join(dir, "CorruptMluc.icc"), badMluc, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &Registry{dirs: []string{dir}, byRef: make(map[string]ProfileEntry)}
	if count := reg.Refresh(); count != 4 {
		t.Fatalf("expected 4 gracefully parsed fallback profiles (ignoring too-short.icc), got %d: %+v", count, reg.List())
	}

	byName := make(map[string]ProfileEntry)
	for _, p := range reg.List() {
		byName[p.Name] = p
	}
	if p, ok := byName["HeaderOnly"]; !ok || p.ColorSpace != "RGB" || p.DeviceClass != "profile" {
		t.Errorf("HeaderOnly fallback mismatch: ok=%v %+v", ok, p)
	}
	if p, ok := byName["TruncatedTags"]; !ok || p.ColorSpace != "Lab" || p.DeviceClass != "input" {
		t.Errorf("TruncatedTags fallback mismatch: ok=%v %+v", ok, p)
	}
	if p, ok := byName["OverflowTag"]; !ok || p.DeviceClass != "abstract" {
		t.Errorf("OverflowTag fallback mismatch: ok=%v %+v", ok, p)
	}
	if p, ok := byName["CorruptMluc"]; !ok || p.DeviceClass != "devicelink" {
		t.Errorf("CorruptMluc fallback mismatch: ok=%v %+v", ok, p)
	}
	if _, _, ok := reg.ReadProfile("icc_nonexistent00"); ok {
		t.Fatal("expected unknown profileRef to return false")
	}
}
