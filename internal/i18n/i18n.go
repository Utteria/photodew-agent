// SPDX-License-Identifier: MIT
package i18n

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Supported locales matching PhotoDew main app (apps/v2/src/i18n/registry.ts).
// English ("en") is always the fallback.
const (
	LocaleEN   = "en"
	LocaleZHCN = "zh-CN"
	LocaleZHTW = "zh-TW"
	LocaleJA   = "ja"
	LocaleKO   = "ko"
	LocaleES   = "es"
	LocaleFR   = "fr"
	LocaleDE   = "de"
	LocalePTBR = "pt-BR"
	LocaleRU   = "ru"
	LocaleIT   = "it"
	LocaleVI   = "vi"
	LocaleTH   = "th"
	LocaleAR   = "ar"
)

var supportedCodes = map[string]string{
	"en":    "en",
	"zh-cn": "zh-CN",
	"zh-tw": "zh-TW",
	"ja":    "ja",
	"ko":    "ko",
	"es":    "es",
	"fr":    "fr",
	"de":    "de",
	"pt-br": "pt-BR",
	"ru":    "ru",
	"it":    "it",
	"vi":    "vi",
	"th":    "th",
	"ar":    "ar",
	"id":    "id",
	"tr":    "tr",
	"pl":    "pl",
	"nl":    "nl",
	"uk":    "uk",
	"cs":    "cs",
	"sv":    "sv",
	"ro":    "ro",
	"hu":    "hu",
	"el":    "el",
	"he":    "he",
	"fa":    "fa",
	"hi":    "hi",
	"bn":    "bn",
	"ms":    "ms",
	"da":    "da",
	"fi":    "fi",
	"nb":    "nb",
	"sk":    "sk",
	"bg":    "bg",
	"hr":    "hr",
	"ca":    "ca",
}

// TrayStrings holds localized menu bar and native dialog labels.
type TrayStrings struct {
	RunningPrefix string
	OpenWindow    string
	RescanFonts   string
	OpenEditor    string
	Quit          string
	PickDirTitle  string
}

var trayCatalog = map[string]TrayStrings{
	LocaleEN: {
		RunningPrefix: "Running",
		OpenWindow:    "Open PhotoDew Agent",
		RescanFonts:   "Rescan Local Fonts",
		OpenEditor:    "Open PhotoDew Editor",
		Quit:          "Quit PhotoDew Agent",
		PickDirTitle:  "Choose a local folder containing fonts",
	},
	LocaleZHCN: {
		RunningPrefix: "运行中",
		OpenWindow:    "打开主窗口",
		RescanFonts:   "重新扫描本机字体",
		OpenEditor:    "打开 PhotoDew 编辑器",
		Quit:          "退出 PhotoDew Agent",
		PickDirTitle:  "选择要扫描的字体文件夹",
	},
	LocaleZHTW: {
		RunningPrefix: "執行中",
		OpenWindow:    "開啟主視窗",
		RescanFonts:   "重新掃描本機字體",
		OpenEditor:    "開啟 PhotoDew 編輯器",
		Quit:          "結束 PhotoDew Agent",
		PickDirTitle:  "選擇要掃描的字體資料夾",
	},
	LocaleJA: {
		RunningPrefix: "稼働中",
		OpenWindow:    "メインウィンドウを開く",
		RescanFonts:   "ローカルフォントを再スキャン",
		OpenEditor:    "PhotoDew エディタを開く",
		Quit:          "PhotoDew Agent を終了",
		PickDirTitle:  "フォントフォルダを選択",
	},
	LocaleKO: {
		RunningPrefix: "실행 중",
		OpenWindow:    "메인 창 열기",
		RescanFonts:   "로컬 글꼴 다시 스캔",
		OpenEditor:    "PhotoDew 편집기 열기",
		Quit:          "PhotoDew Agent 종료",
		PickDirTitle:  "글꼴 폴더 선택",
	},
	LocaleES: {
		RunningPrefix: "En ejecución",
		OpenWindow:    "Abrir PhotoDew Agent",
		RescanFonts:   "Volver a escanear fuentes",
		OpenEditor:    "Abrir editor PhotoDew",
		Quit:          "Salir de PhotoDew Agent",
		PickDirTitle:  "Seleccionar carpeta de fuentes",
	},
	LocaleFR: {
		RunningPrefix: "Actif",
		OpenWindow:    "Ouvrir PhotoDew Agent",
		RescanFonts:   "Rechercher les polices",
		OpenEditor:    "Ouvrir l'éditeur PhotoDew",
		Quit:          "Quitter PhotoDew Agent",
		PickDirTitle:  "Choisir un dossier de polices",
	},
	LocaleDE: {
		RunningPrefix: "Aktiv",
		OpenWindow:    "PhotoDew Agent öffnen",
		RescanFonts:   "Lokale Schriften neu scannen",
		OpenEditor:    "PhotoDew Editor öffnen",
		Quit:          "PhotoDew Agent beenden",
		PickDirTitle:  "Schriftenordner auswählen",
	},
	LocalePTBR: {
		RunningPrefix: "Em execução",
		OpenWindow:    "Abrir PhotoDew Agent",
		RescanFonts:   "Reescanear fontes locais",
		OpenEditor:    "Abrir editor PhotoDew",
		Quit:          "Sair do PhotoDew Agent",
		PickDirTitle:  "Selecionar pasta de fontes",
	},
	LocaleRU: {
		RunningPrefix: "Работает",
		OpenWindow:    "Открыть PhotoDew Agent",
		RescanFonts:   "Пересканировать шрифты",
		OpenEditor:    "Открыть редактор PhotoDew",
		Quit:          "Выйти из PhotoDew Agent",
		PickDirTitle:  "Выберите папку со шрифтами",
	},
	LocaleIT: {
		RunningPrefix: "In esecuzione",
		OpenWindow:    "Apri PhotoDew Agent",
		RescanFonts:   "Riscansiona font locali",
		OpenEditor:    "Apri editor PhotoDew",
		Quit:          "Esci da PhotoDew Agent",
		PickDirTitle:  "Seleziona cartella dei font",
	},
	LocaleVI: {
		RunningPrefix: "Đang chạy",
		OpenWindow:    "Mở PhotoDew Agent",
		RescanFonts:   "Quét lại phông chữ cục bộ",
		OpenEditor:    "Mở trình chỉnh sửa PhotoDew",
		Quit:          "Thoát PhotoDew Agent",
		PickDirTitle:  "Chọn thư mục phông chữ",
	},
	LocaleTH: {
		RunningPrefix: "กำลังทำงาน",
		OpenWindow:    "เปิด PhotoDew Agent",
		RescanFonts:   "สแกนฟอนต์ในเครื่องใหม่",
		OpenEditor:    "เปิดตัวแก้ไข PhotoDew",
		Quit:          "ออกจาก PhotoDew Agent",
		PickDirTitle:  "เลือกโฟลเดอร์ฟอนต์",
	},
	LocaleAR: {
		RunningPrefix: "قيد التشغيل",
		OpenWindow:    "فتح PhotoDew Agent",
		RescanFonts:   "إعادة فحص الخطوط المحلية",
		OpenEditor:    "فتح محرر PhotoDew",
		Quit:          "إنهاء PhotoDew Agent",
		PickDirTitle:  "اختر مجلد الخطوط",
	},
	"id": {
		RunningPrefix: "Berjalan",
		OpenWindow:    "Buka PhotoDew Agent",
		RescanFonts:   "Pindai ulang font lokal",
		OpenEditor:    "Buka Editor PhotoDew",
		Quit:          "Keluar dari PhotoDew Agent",
		PickDirTitle:  "Pilih folder font lokal",
	},
	"tr": {
		RunningPrefix: "Çalışıyor",
		OpenWindow:    "PhotoDew Agent'ı Aç",
		RescanFonts:   "Yerel yazı tiplerini yeniden tara",
		OpenEditor:    "PhotoDew Düzenleyiciyi Aç",
		Quit:          "PhotoDew Agent'tan Çık",
		PickDirTitle:  "Yazı tipi klasörü seç",
	},
	"pl": {
		RunningPrefix: "Działa",
		OpenWindow:    "Otwórz PhotoDew Agent",
		RescanFonts:   "Przeskanuj lokalne czcionki",
		OpenEditor:    "Otwórz edytor PhotoDew",
		Quit:          "Zakończ PhotoDew Agent",
		PickDirTitle:  "Wybierz folder czcionek",
	},
	"nl": {
		RunningPrefix: "Actief",
		OpenWindow:    "PhotoDew Agent openen",
		RescanFonts:   "Lokale lettertypen opnieuw scannen",
		OpenEditor:    "PhotoDew-editor openen",
		Quit:          "PhotoDew Agent afsluiten",
		PickDirTitle:  "Kies een lettertypemap",
	},
	"uk": {
		RunningPrefix: "Працює",
		OpenWindow:    "Відкрити PhotoDew Agent",
		RescanFonts:   "Пересканувати локальні шрифти",
		OpenEditor:    "Відкрити редактор PhotoDew",
		Quit:          "Вийти з PhotoDew Agent",
		PickDirTitle:  "Виберіть папку зі шрифтами",
	},
	"cs": {
		RunningPrefix: "Běží",
		OpenWindow:    "Otevřít PhotoDew Agent",
		RescanFonts:   "Znovu prohledat místní písma",
		OpenEditor:    "Otevřít editor PhotoDew",
		Quit:          "Ukončit PhotoDew Agent",
		PickDirTitle:  "Vyberte složku s písmy",
	},
	"sv": {
		RunningPrefix: "Körs",
		OpenWindow:    "Öppna PhotoDew Agent",
		RescanFonts:   "Skanna om lokala typsnitt",
		OpenEditor:    "Öppna PhotoDew-redigeraren",
		Quit:          "Avsluta PhotoDew Agent",
		PickDirTitle:  "Välj en typsnittsmapp",
	},
	"ro": {
		RunningPrefix: "Rulează",
		OpenWindow:    "Deschide PhotoDew Agent",
		RescanFonts:   "Rescanează fonturile locale",
		OpenEditor:    "Deschide editorul PhotoDew",
		Quit:          "Închide PhotoDew Agent",
		PickDirTitle:  "Alege un folder cu fonturi",
	},
	"hu": {
		RunningPrefix: "Fut",
		OpenWindow:    "PhotoDew Agent megnyitása",
		RescanFonts:   "Helyi betűtípusok újravizsgálata",
		OpenEditor:    "PhotoDew szerkesztő megnyitása",
		Quit:          "Kilépés a PhotoDew Agentből",
		PickDirTitle:  "Válasszon betűtípus-mappát",
	},
	"el": {
		RunningPrefix: "Σε λειτουργία",
		OpenWindow:    "Άνοιγμα PhotoDew Agent",
		RescanFonts:   "Επανασάρωση τοπικών γραμματοσειρών",
		OpenEditor:    "Άνοιγμα επεξεργαστή PhotoDew",
		Quit:          "Έξοδος από το PhotoDew Agent",
		PickDirTitle:  "Επιλέξτε φάκελο γραμματοσειρών",
	},
	"he": {
		RunningPrefix: "פועל",
		OpenWindow:    "פתח את PhotoDew Agent",
		RescanFonts:   "סרוק מחדש גופנים מקומיים",
		OpenEditor:    "פתח את עורך PhotoDew",
		Quit:          "צא מ-PhotoDew Agent",
		PickDirTitle:  "בחר תיקיית גופנים",
	},
	"fa": {
		RunningPrefix: "در حال اجرا",
		OpenWindow:    "باز کردن PhotoDew Agent",
		RescanFonts:   "اسکن مجدد فونت‌های محلی",
		OpenEditor:    "باز کردن ویرایشگر PhotoDew",
		Quit:          "خروج از PhotoDew Agent",
		PickDirTitle:  "انتخاب پوشه فونت",
	},
	"hi": {
		RunningPrefix: "चल रहा है",
		OpenWindow:    "PhotoDew Agent खोलें",
		RescanFonts:   "स्थानीय फ़ॉन्ट फिर से स्कैन करें",
		OpenEditor:    "PhotoDew संपादक खोलें",
		Quit:          "PhotoDew Agent बंद करें",
		PickDirTitle:  "फ़ॉन्ट फ़ोल्डर चुनें",
	},
	"bn": {
		RunningPrefix: "চলছে",
		OpenWindow:    "PhotoDew Agent খুলুন",
		RescanFonts:   "স্থানীয় ফন্ট পুনরায় স্ক্যান করুন",
		OpenEditor:    "PhotoDew এডিটর খুলুন",
		Quit:          "PhotoDew Agent বন্ধ করুন",
		PickDirTitle:  "ফন্ট ফোল্ডার নির্বাচন করুন",
	},
	"ms": {
		RunningPrefix: "Berjalan",
		OpenWindow:    "Buka PhotoDew Agent",
		RescanFonts:   "Imbas semula fon setempat",
		OpenEditor:    "Buka Editor PhotoDew",
		Quit:          "Keluar PhotoDew Agent",
		PickDirTitle:  "Pilih folder fon setempat",
	},
	"da": {
		RunningPrefix: "Kører",
		OpenWindow:    "Åbn PhotoDew Agent",
		RescanFonts:   "Scan lokale skrifttyper igen",
		OpenEditor:    "Åbn PhotoDew Editor",
		Quit:          "Afslut PhotoDew Agent",
		PickDirTitle:  "Vælg en skrifttypemappe",
	},
	"fi": {
		RunningPrefix: "Käynnissä",
		OpenWindow:    "Avaa PhotoDew Agent",
		RescanFonts:   "Skannaa paikalliset fontit uudelleen",
		OpenEditor:    "Avaa PhotoDew-editori",
		Quit:          "Lopeta PhotoDew Agent",
		PickDirTitle:  "Valitse fonttikansio",
	},
	"nb": {
		RunningPrefix: "Kjører",
		OpenWindow:    "Åpne PhotoDew Agent",
		RescanFonts:   "Skann lokale skrifter på nytt",
		OpenEditor:    "Åpne PhotoDew-redigering",
		Quit:          "Avslutt PhotoDew Agent",
		PickDirTitle:  "Velg en skriftmappe",
	},
	"sk": {
		RunningPrefix: "Beží",
		OpenWindow:    "Otvoriť PhotoDew Agent",
		RescanFonts:   "Znova preskenovať lokálne písma",
		OpenEditor:    "Otvoriť editor PhotoDew",
		Quit:          "Ukončiť PhotoDew Agent",
		PickDirTitle:  "Vyberte priečinok s písmami",
	},
	"bg": {
		RunningPrefix: "Работи",
		OpenWindow:    "Отвори PhotoDew Agent",
		RescanFonts:   "Повторно сканиране на шрифтове",
		OpenEditor:    "Отвори редактора PhotoDew",
		Quit:          "Изход от PhotoDew Agent",
		PickDirTitle:  "Изберете папка с шрифтове",
	},
	"hr": {
		RunningPrefix: "Aktivno",
		OpenWindow:    "Otvori PhotoDew Agent",
		RescanFonts:   "Ponovno skeniraj lokalne fontove",
		OpenEditor:    "Otvori PhotoDew uređivač",
		Quit:          "Zatvori PhotoDew Agent",
		PickDirTitle:  "Odaberi mapu s fontovima",
	},
	"ca": {
		RunningPrefix: "En execució",
		OpenWindow:    "Obre PhotoDew Agent",
		RescanFonts:   "Torna a escanejar les fonts locals",
		OpenEditor:    "Obre l'editor PhotoDew",
		Quit:          "Surt de PhotoDew Agent",
		PickDirTitle:  "Selecciona una carpeta de fonts",
	},
}

// Normalize maps any OS/BCP47 locale string to one of PhotoDew's 36 supported locales,
// falling back to English ("en").
func Normalize(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	if idx := strings.IndexByte(s, '.'); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return LocaleEN
	}
	switch {
	case s == "zh" || s == "zh-cn" || s == "zh-sg" || strings.HasPrefix(s, "zh-hans"):
		return LocaleZHCN
	case s == "zh-tw" || s == "zh-hk" || s == "zh-mo" || strings.HasPrefix(s, "zh-hant"):
		return LocaleZHTW
	case s == "pt" || strings.HasPrefix(s, "pt-"):
		return LocalePTBR
	case s == "no" || strings.HasPrefix(s, "no-") || strings.HasPrefix(s, "nb"):
		return "nb"
	}
	if exact, ok := supportedCodes[s]; ok {
		return exact
	}
	base := s
	if dash := strings.IndexByte(s, '-'); dash > 0 {
		base = s[:dash]
	}
	if matched, ok := supportedCodes[base]; ok {
		return matched
	}
	return LocaleEN
}

// DetectSystemLocale detects the operating system's preferred language and falls back to English.
func DetectSystemLocale() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" && val != "C" && val != "POSIX" {
			return Normalize(val)
		}
	}
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				trimmed := strings.Trim(strings.TrimSpace(line), `",() `)
				if trimmed != "" {
					return Normalize(trimmed)
				}
			}
		}
	}
	return LocaleEN
}

// TrayFor returns the localized menu bar and dialog strings (always falling back to English).
func TrayFor(locale string) TrayStrings {
	norm := Normalize(locale)
	if s, ok := trayCatalog[norm]; ok {
		return s
	}
	return trayCatalog[LocaleEN]
}
