package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type DriverOpts struct {
	RestorePoint bool `json:"restore_point"`
	Backup       bool `json:"backup"`
	SkipHighRisk bool `json:"skip_high_risk"`
	HideInbox    bool `json:"hide_inbox"`
	ScanOnStart  bool `json:"scan_on_start"`
	Catalog      bool `json:"catalog"` // искать драйверы также в Каталоге Майкрософт
}

// UISettings — запоминаемые размеры: высоты перетаскиваемых панелей и размер/положение окна.
type UISettings struct {
	LogH     int  `json:"log_h"`
	DetailsH int  `json:"details_h"`
	WinW     int  `json:"win_w"`
	WinH     int  `json:"win_h"`
	WinX     int  `json:"win_x"`
	WinY     int  `json:"win_y"`
	WinPos   bool `json:"win_pos"` // положение окна известно (0,0 — тоже валидное положение)
	WinMax   bool `json:"win_max"`
}

// FailRec — неудачная попытка обновления: пока доступная версия та же, программа не входит в «Обновить все».
type FailRec struct {
	Available string `json:"available"`
	Reason    string `json:"reason"` // not_applicable | hang | msi_failed | error
	Code      string `json:"code"`
	Path      string `json:"path,omitempty"` // папка со скачанным установщиком
	Time      string `json:"time"`
}

type Pin struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type HistEntry struct {
	Time         string            `json:"time"`
	Name         string            `json:"name"`
	ID           string            `json:"id"`
	Source       string            `json:"source"`
	Action       string            `json:"action"` // update | rollback
	From         string            `json:"from"`
	To           string            `json:"to"`
	OK           bool              `json:"ok"`
	Kind         string            `json:"kind"` // program | driver
	JID          string            `json:"jid"`
	Log          []string          `json:"log"`
	Extra        map[string]string `json:"extra,omitempty"`
	Verification string            `json:"verification,omitempty"`
	Observed     string            `json:"observed,omitempty"`
	Reboot       bool              `json:"reboot,omitempty"`
}

// Settings хранится в settings.json рядом с программой (портативный режим).
// Имена полей совместимы с файлом предыдущей (Python) версии.
type Settings struct {
	Snapshots         []StateSnapshot    `json:"snapshots,omitempty"`
	CloseMode         string             `json:"close_mode"` // ask | auto | never
	Sources           map[string]bool    `json:"sources"`
	Drivers           DriverOpts         `json:"drivers"`
	IdleSeconds       int                `json:"idle_seconds"`        // зависание установки программы
	DriverIdleSeconds int                `json:"driver_idle_seconds"` // зависание установки драйвера
	Pins              map[string]Pin     `json:"pins"`
	History           []HistEntry        `json:"history"`
	Cache             []Program          `json:"cache"`
	CacheTime         string             `json:"cache_time"`
	DrvPins           map[string]Pin     `json:"drv_pins"`
	DrvCache          []Driver           `json:"drv_cache"`
	DrvCacheTime      string             `json:"drv_cache_time"`
	UI                UISettings         `json:"ui"`
	Failed            map[string]FailRec `json:"failed"`
}

func defaultSettings() Settings {
	return Settings{
		CloseMode:   "ask",
		Sources:     map[string]bool{"winget": true, "msstore": true, "choco": true, "scoop": true},
		Drivers:     DriverOpts{RestorePoint: true, Backup: true, SkipHighRisk: true, HideInbox: true, ScanOnStart: true, Catalog: true},
		IdleSeconds: 90, DriverIdleSeconds: 300,
		Pins: map[string]Pin{}, DrvPins: map[string]Pin{}, Failed: map[string]FailRec{},
	}
}

// dataDir — папка данных: рядом с exe (портативно); если она не пишется — %APPDATA%.
func dataDir() string {
	if d := os.Getenv("UC_DATA_DIR"); d != "" {
		_ = os.MkdirAll(d, 0o755)
		return d
	}
	exe, err := os.Executable()
	dir := "."
	if err == nil {
		dir = filepath.Dir(exe)
	}
	if f, err := os.CreateTemp(dir, ".uc-write-test"); err == nil {
		f.Close()
		os.Remove(f.Name())
		return dir
	}
	base, _ := os.UserConfigDir()
	d := filepath.Join(base, "UpdateChecker")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func loadSettings(path string) Settings {
	s := defaultSettings()
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Sources == nil {
		s.Sources = defaultSettings().Sources
	}
	if s.Pins == nil {
		s.Pins = map[string]Pin{}
	}
	if s.DrvPins == nil {
		s.DrvPins = map[string]Pin{}
	}
	if s.Failed == nil {
		s.Failed = map[string]FailRec{}
	}
	if s.IdleSeconds < 20 {
		s.IdleSeconds = 90
	}
	if s.DriverIdleSeconds < 60 {
		s.DriverIdleSeconds = 300
	}
	switch s.CloseMode {
	case "ask", "auto", "never":
	default:
		s.CloseMode = "ask"
	}
	// кэш драйверов старого формата без поля risk не годится
	var dc []Driver
	for _, d := range s.DrvCache {
		if d.Risk != "" && d.Name != "" {
			dc = append(dc, d)
		}
	}
	s.DrvCache = dc
	return s
}

func saveSettings(path string, s Settings) {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}
