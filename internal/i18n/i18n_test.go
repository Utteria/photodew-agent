// SPDX-License-Identifier: MIT
package i18n

import "testing"

func TestNormalizeAndFallback(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"zh-Hans-CN", LocaleZHCN},
		{"zh_CN.UTF-8", LocaleZHCN},
		{"zh-Hant-TW", LocaleZHTW},
		{"zh_HK", LocaleZHTW},
		{"ja-JP", LocaleJA},
		{"ko_KR.UTF-8", LocaleKO},
		{"de-DE", LocaleDE},
		{"fr-FR", LocaleFR},
		{"es-MX", LocaleES},
		{"pt-PT", LocalePTBR},
		{"ru-RU", LocaleRU},
		{"it-IT", LocaleIT},
		{"vi-VN", LocaleVI},
		{"th-TH", LocaleTH},
		{"ar-SA", LocaleAR},
		{"no-NO", "nb"},
		{"tr-TR", "tr"},
		{"en-US", LocaleEN},
		{"zz-ZZ", LocaleEN}, // unsupported -> English fallback
		{"", LocaleEN},      // empty -> English fallback
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if s := TrayFor("zz-ZZ"); s.OpenWindow != "Open PhotoDew Agent" {
		t.Errorf("expected English fallback tray strings, got %+v", s)
	}
	if s := TrayFor("tr-TR"); s.OpenWindow == "Open PhotoDew Agent" {
		t.Errorf("expected Turkish tray strings, got English fallback: %+v", s)
	}

	// Strict 100% 36-locale coverage check for native tray strings.
	if len(trayCatalog) != len(supportedCodes) {
		t.Fatalf("trayCatalog has %d locales, expected all %d supported locales", len(trayCatalog), len(supportedCodes))
	}
	for _, code := range supportedCodes {
		entry, ok := trayCatalog[code]
		if !ok {
			t.Errorf("missing trayCatalog entry for locale %q", code)
			continue
		}
		if entry.RunningPrefix == "" || entry.OpenWindow == "" || entry.RescanFonts == "" ||
			entry.OpenEditor == "" || entry.Quit == "" || entry.PickDirTitle == "" {
			t.Errorf("incomplete tray strings for locale %q: %+v", code, entry)
		}
		if code != LocaleEN && entry.OpenWindow == trayCatalog[LocaleEN].OpenWindow {
			t.Errorf("locale %q OpenWindow appears untranslated", code)
		}
	}
}
