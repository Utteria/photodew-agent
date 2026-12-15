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
	if s := TrayFor("tr-TR"); s.OpenWindow != "Open PhotoDew Agent" {
		t.Errorf("expected English fallback for tier-2 tray strings, got %+v", s)
	}
}
