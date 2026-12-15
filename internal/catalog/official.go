// SPDX-License-Identifier: MIT
package catalog

// OfficialFont describes a curated, globally recognized font that is free for
// commercial use when downloaded directly by the end user from its official site,
// where third-party binary redistribution is restricted by the foundry's license.
// PhotoDew Agent NEVER hosts, mirrors, or proxies these font binaries.
type OfficialFont struct {
	ID            string   `json:"id"`
	Family        string   `json:"family"`
	Foundry       string   `json:"foundry"`
	Category      string   `json:"category"`
	Scripts       []string `json:"scripts"`
	Weights       []int    `json:"weights"`
	Variable      bool     `json:"variable"`
	License       string   `json:"license"`
	OfficialURL   string   `json:"officialUrl"`
	MatchFamilies []string `json:"matchFamilies"`
	SpecimenNote  string   `json:"specimenNote"`
}

// CuratedOfficialFonts returns global commercial-free fonts that must be obtained
// from their official foundry websites.
func CuratedOfficialFonts() []OfficialFont {
	return []OfficialFont{
		{
			ID:            "official-alibaba-puhuiti",
			Family:        "Alibaba PuHuiTi 3.0",
			Foundry:       "Alibaba",
			Category:      "sans-serif",
			Scripts:       []string{"chinese-sc", "chinese-tc", "latin"},
			Weights:       []int{300, 400, 500, 600, 700, 800, 900},
			Variable:      false,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://fonts.alibabagroup.com/",
			MatchFamilies: []string{"Alibaba PuHuiTi", "Alibaba PuHuiTi 3.0", "Alibaba PuHuiTi 2.0", "阿里巴巴普惠体"},
			SpecimenNote:  "Modern geometric grotesque · 11 weights · 178 languages",
		},
		{
			ID:            "official-harmonyos-sans",
			Family:        "HarmonyOS Sans",
			Foundry:       "Huawei",
			Category:      "sans-serif",
			Scripts:       []string{"chinese-sc", "chinese-tc", "latin", "cyrillic", "arabic", "greek"},
			Weights:       []int{100, 300, 400, 500, 700, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://developer.huawei.com/consumer/cn/design/resource/",
			MatchFamilies: []string{"HarmonyOS Sans", "HarmonyOS Sans SC", "HarmonyOS Sans TC"},
			SpecimenNote:  "Clean humanist UI sans · Variable & multi-script",
		},
		{
			ID:            "official-misans",
			Family:        "MiSans",
			Foundry:       "Xiaomi",
			Category:      "sans-serif",
			Scripts:       []string{"chinese-sc", "chinese-tc", "latin", "thai", "vietnamese", "arabic"},
			Weights:       []int{100, 200, 300, 400, 500, 600, 700, 800, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://hyperos.mi.com/font/en/",
			MatchFamilies: []string{"MiSans", "MiSans VF", "MiSans Latin", "MiSans TC"},
			SpecimenNote:  "Crisp Neo-Grotesque · 10 weights + Variable · Global scripts",
		},
		{
			ID:            "official-oppo-sans",
			Family:        "OPPO Sans",
			Foundry:       "OPPO",
			Category:      "sans-serif",
			Scripts:       []string{"chinese-sc", "latin"},
			Weights:       []int{300, 400, 500, 700, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.coloros.com/index/newsDetail?id=72",
			MatchFamilies: []string{"OPPO Sans", "OPPO Sans 4.0", "OPPOSans"},
			SpecimenNote:  "Balanced contemporary sans-serif for editorial & UI",
		},
		{
			ID:            "official-satoshi",
			Family:        "Satoshi",
			Foundry:       "Indian Type Foundry / Fontshare",
			Category:      "sans-serif",
			Scripts:       []string{"latin"},
			Weights:       []int{300, 400, 500, 700, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.fontshare.com/fonts/satoshi",
			MatchFamilies: []string{"Satoshi", "Satoshi Variable"},
			SpecimenNote:  "Modernist geometric grotesque · Popular for global branding",
		},
		{
			ID:            "official-clash-display",
			Family:        "Clash Display",
			Foundry:       "Indian Type Foundry / Fontshare",
			Category:      "display",
			Scripts:       []string{"latin"},
			Weights:       []int{200, 300, 400, 500, 600, 700},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.fontshare.com/fonts/clash-display",
			MatchFamilies: []string{"Clash Display", "Clash Display Variable"},
			SpecimenNote:  "High-impact neo-grotesque display for posters & headlines",
		},
		{
			ID:            "official-general-sans",
			Family:        "General Sans",
			Foundry:       "Indian Type Foundry / Fontshare",
			Category:      "sans-serif",
			Scripts:       []string{"latin"},
			Weights:       []int{200, 300, 400, 500, 600, 700},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.fontshare.com/fonts/general-sans",
			MatchFamilies: []string{"General Sans", "General Sans Variable"},
			SpecimenNote:  "Rationalist sans-serif with clean proportions",
		},
		{
			ID:            "official-cabinet-grotesk",
			Family:        "Cabinet Grotesk",
			Foundry:       "Indian Type Foundry / Fontshare",
			Category:      "display",
			Scripts:       []string{"latin"},
			Weights:       []int{100, 200, 300, 400, 500, 700, 800, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.fontshare.com/fonts/cabinet-grotesk",
			MatchFamilies: []string{"Cabinet Grotesk", "Cabinet Grotesk Variable"},
			SpecimenNote:  "Expressive editorial display grotesque · 8 weights",
		},
		{
			ID:            "official-switzer",
			Family:        "Switzer",
			Foundry:       "Indian Type Foundry / Fontshare",
			Category:      "sans-serif",
			Scripts:       []string{"latin"},
			Weights:       []int{100, 200, 300, 400, 500, 600, 700, 800, 900},
			Variable:      true,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://www.fontshare.com/fonts/switzer",
			MatchFamilies: []string{"Switzer", "Switzer Variable"},
			SpecimenNote:  "Swiss-inspired neo-grotesque · 18 styles",
		},
		{
			ID:            "official-line-seed",
			Family:        "LINE Seed",
			Foundry:       "LINE Corporation",
			Category:      "sans-serif",
			Scripts:       []string{"japanese", "korean", "thai", "latin"},
			Weights:       []int{100, 400, 700, 800, 900},
			Variable:      false,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://seed.line.me/index_en.html",
			MatchFamilies: []string{"LINE Seed", "LINE Seed JP", "LINE Seed KR", "LINE Seed Sans", "LINE Seed Sans TH"},
			SpecimenNote:  "Friendly geometric corporate sans · JP / KR / TH / EN",
		},
		{
			ID:            "official-gmarket-sans",
			Family:        "Gmarket Sans",
			Foundry:       "Gmarket",
			Category:      "sans-serif",
			Scripts:       []string{"korean", "latin"},
			Weights:       []int{300, 500, 700},
			Variable:      false,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://corp.gmarket.com/fonts/",
			MatchFamilies: []string{"Gmarket Sans", "Gmarket Sans TTF"},
			SpecimenNote:  "Clean geometric Korean & Latin display/body sans",
		},
		{
			ID:            "official-biz-udgothic",
			Family:        "BIZ UD Gothic",
			Foundry:       "Morisawa",
			Category:      "sans-serif",
			Scripts:       []string{"japanese", "latin"},
			Weights:       []int{400, 700},
			Variable:      false,
			License:       "Free Commercial · Official",
			OfficialURL:   "https://github.com/googlefonts/morisawa-biz-ud-gothic",
			MatchFamilies: []string{"BIZ UDGothic", "BIZ UDPGothic", "BIZ UD Gothic"},
			SpecimenNote:  "Universal Design high-legibility Japanese Gothic",
		},
	}
}
