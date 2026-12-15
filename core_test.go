package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

const wgUp = `Имя                 Код              Версия   Доступно  Источник
-------------------------------------------------------------------
Mozilla Firefox     Mozilla.Firefox  130.0    131.0     winget
7-Zip 23.01 (x64)   7zip.7zip        23.01    24.08     winget
Telegram            9NZTWSQNTD0S     4.0      5.0       msstore
Google Chrome       Google.Chrome    120.0    121.0     winget
3 обновлений доступно.
`
const wgLs = `Имя                 Код                  Версия   Источник
---------------------------------------------------------------
Mozilla Firefox     Mozilla.Firefox      130.0    winget
Notepad++           Notepad++.Notepad++  8.6      winget
Some Local App      ARP\Machine\X64\Foo 1.0
`
const scoopSt = `Name  Installed Version Latest Version Missing Dependencies Info
----  ----------------- -------------- -------------------- ----
git   2.40.0            2.41.0
`
const scoopLs = `Name Version Source Updated Info
---- ------- ------ ------- ----
git  2.40.0  main   2024-01-01
jq   1.7     main   2024-01-01
`

const (
	g1 = "11111111-2222-3333-4444-555555555555"
	g2 = "66666666-7777-8888-9999-000000000000"
	g3 = "abcdefab-cdef-abcd-efab-cdefabcdefab"
)

func jm(v any) string { b, _ := json.Marshal(v); return string(b) }

var invJSON = jm([]map[string]any{
	{"name": "NVIDIA GeForce RTX 3060", "manufacturer": "NVIDIA", "cls": "Display", "version": "31.0.15.3623", "date": "2024-01-10", "inf": "oem12.inf", "hwid": `PCI\VEN_10DE&DEV_2503`, "device_id": `PCI\VEN_10DE&DEV_2503&SUBSYS_1\4&1`, "provider": "NVIDIA"},
	{"name": "Intel(R) Wi-Fi 6 AX201", "manufacturer": "Intel", "cls": "Net", "version": "22.0.0.1", "date": "2023-05-01", "inf": "oem7.inf", "hwid": `PCI\VEN_8086&DEV_A0F0`, "device_id": `PCI\VEN_8086&DEV_A0F0&SUBSYS_2\3&2`, "provider": "Intel"},
	{"name": "Intel(R) Management Engine Interface", "manufacturer": "Intel", "cls": "System", "version": "2300.5.1", "date": "2023-01-01", "inf": "oem9.inf", "hwid": `PCI\VEN_8086&DEV_A0E0`, "device_id": `PCI\VEN_8086&DEV_A0E0&SUBSYS_3\3&3`, "provider": "Intel"},
	{"name": "HID-compliant mouse", "manufacturer": "Microsoft", "cls": "HIDClass", "version": "10.0.1", "date": "2022-01-01", "inf": "input.inf", "hwid": `HID\VID_1`, "device_id": `HID\VID_1\5`, "provider": "Microsoft"},
	{"name": "USB Root Hub", "manufacturer": "Microsoft", "cls": "USB", "version": "10.0.2", "date": "2022-01-01", "inf": "usb.inf", "hwid": `USB\ROOT_HUB30`, "device_id": `USB\ROOT_HUB30\6`, "provider": "Microsoft"},
})
var upsJSON = jm([]map[string]any{
	{"uid": g1, "title": "NVIDIA - Display - 31.0.15.5123", "model": "NVIDIA GeForce RTX 3060", "manufacturer": "NVIDIA", "provider": "NVIDIA", "cls": "Display", "hwid": `PCI\VEN_10DE&DEV_2503`, "date": "2024-06-01", "ver": "", "size": 700000000, "reboot": false},
	{"uid": g2, "title": "Intel - System - 2400.1.2", "model": "Intel(R) Management Engine Interface", "manufacturer": "Intel", "provider": "Intel", "cls": "System", "hwid": `PCI\VEN_8086&DEV_A0E0`, "date": "2024-02-01", "ver": "", "size": 5000000, "reboot": true},
	{"uid": g4, "title": "Intel - System - 1.2.3.4", "model": "Intel USB 3.1 Host", "manufacturer": "Intel", "provider": "Intel", "cls": "System", "hwid": `PCI\VEN_8086&DEV_9999`, "date": "2024-04-01", "ver": "", "size": 2000000, "reboot": false},
	{"uid": g3, "title": "Realtek - Extension - 6.0.9", "model": "Realtek Audio Effects", "manufacturer": "Realtek", "provider": "Realtek", "cls": "Extension", "hwid": `HDAUDIO\FUNC_01`, "date": "2024-03-01", "ver": "", "size": 1000, "reboot": false},
})

var missJSON = jm([]map[string]any{
	{"name": "Unknown device", "manufacturer": "", "cls": "", "device_id": `PCI\VEN_8086&DEV_9999&SUBSYS_72708086&REV_20\3&11583659&0&A0`, "code": 28,
		"hwids": []string{`PCI\VEN_8086&DEV_9999&SUBSYS_72708086&REV_20`, `PCI\VEN_8086&DEV_9999&SUBSYS_72708086`, `PCI\VEN_8086&DEV_9999&CC_0C0330`, `PCI\VEN_8086&DEV_9999`}},
	{"name": "Unknown USB Device (Device Descriptor Request Failed)", "manufacturer": "", "cls": "USB", "device_id": `USB\VID_0BDA&PID_8153\6&1A2B&0&3`, "code": 43,
		"hwids": []string{`USB\VID_0BDA&PID_8153&REV_3000`, `USB\VID_0BDA&PID_8153`}},
	{"name": "Отключённое устройство", "manufacturer": "X", "cls": "Net", "device_id": `PCI\VEN_10EC&DEV_8168\4&1`, "code": 22, "hwids": []string{`PCI\VEN_10EC&DEV_8168`}},
	{"name": "Не подключено", "manufacturer": "X", "cls": "USB", "device_id": `USB\VID_046D&PID_C52B\5&2`, "code": 45, "hwids": []string{`USB\VID_046D&PID_C52B`}},
	{"name": "Камера без драйвера", "manufacturer": "", "cls": "Camera", "device_id": `USB\VID_04F2&PID_B6C6\7&3`, "code": 10, "hwids": `USB\VID_04F2&PID_B6C6`},
})

const g4 = "dddddddd-2222-3333-4444-555555555555"

func decodePS(cmd []string) string {
	for i, a := range cmd {
		if a == "-EncodedCommand" && i+1 < len(cmd) {
			b, _ := base64.StdEncoding.DecodeString(cmd[i+1])
			u := make([]uint16, 0, len(b)/2)
			for j := 0; j+1 < len(b); j += 2 {
				u = append(u, uint16(b[j])|uint16(b[j+1])<<8)
			}
			return string(utf16.Decode(u))
		}
	}
	return ""
}

var wuError atomic.Bool

// installFakes подменяет внешние команды заранее подготовленным выводом.
func installFakes(t *testing.T) {
	oldExec, oldW, oldC, oldS, oldR := execText, findWinget, findChoco, findScoop, readInstalledFn
	t.Cleanup(func() { execText, findWinget, findChoco, findScoop, readInstalledFn = oldExec, oldW, oldC, oldS, oldR })
	findWinget = func() string { return "winget" }
	findChoco = func() string { return "choco" }
	findScoop = func() string { return "scoop" }
	readInstalledFn = func() map[string]RegApp {
		return map[string]RegApp{
			"Mozilla Firefox (x64 ru)": {"130.0", "Mozilla", `C:\Program Files\Mozilla Firefox`},
			"7-Zip 23.01 (x64)":        {"23.01", "Igor", ""},
			"Notepad++ (64-bit)":       {"8.6", "", ""},
			"Google Chrome":            {"120.0", "Google", ""},
			"Random Tool":              {"1", "", ""},
		}
	}
	execText = func(ctx context.Context, cmd []string, to time.Duration) (string, error) {
		ps, j := decodePS(cmd), strings.Join(cmd, " ")
		switch {
		case strings.Contains(ps, "Win32_PnPEntity"):
			return missJSON, nil
		case strings.Contains(ps, "Win32_PnPSignedDriver") && strings.Contains(ps, "ConvertTo-Json"):
			return invJSON, nil
		case strings.Contains(ps, "Type='Driver'"):
			if wuError.Load() {
				return "ERROR:0x8024402C", nil
			}
			return upsJSON, nil
		case len(cmd) > 1 && cmd[0] == "winget" && cmd[1] == "upgrade":
			return wgUp, nil
		case len(cmd) > 1 && cmd[0] == "winget" && cmd[1] == "list":
			return wgLs, nil
		case cmd[0] == "choco" && len(cmd) > 1 && cmd[1] == "outdated":
			return "Chocolatey v2.2\ngooglechrome|120.0|121.0|false\n", nil
		case cmd[0] == "choco" && len(cmd) > 1 && cmd[1] == "list":
			return "googlechrome|120.0\nvlc|3.0.18\n", nil
		case strings.Contains(j, "scoop status"):
			return scoopSt, nil
		case strings.Contains(j, "scoop list"):
			return scoopLs, nil
		}
		return "", nil
	}
}

var allSrc = map[string]bool{"winget": true, "msstore": true, "choco": true, "scoop": true}

func TestVersionFormat(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(Version) {
		t.Fatalf("Version %q не похожа на 1.2.3", Version)
	}
}

func TestTableRowsFallbackToGapSplit(t *testing.T) {
	valid := func(c []string) bool {
		return len(c) >= 4 && c[1] != "" && !strings.Contains(c[1], " ") && c[2] != "" && hasDigit(c[3])
	}
	shift := "Имя                 Код              Версия   Доступно  Источник\n-------------------------------------------------------------------\n日本語アプリ  Foo.Bar  1.0  2.0  winget\n"
	rows := tableRows(shift, valid)
	if len(rows) != 1 || rows[0][1] != "Foo.Bar" || rows[0][3] != "2.0" {
		t.Fatalf("широкие символы: %v", rows)
	}
	if len(tableRows("", valid)) != 0 || len(tableRows("Не найдено", valid)) != 0 {
		t.Fatal("пустой/мусорный вывод должен давать 0 строк")
	}
}

func TestScanPrograms(t *testing.T) {
	installFakes(t)
	var logs []string
	items := scanPrograms(allSrc, func(s string) { logs = append(logs, s) }, NewDiag())
	st := map[string][2]string{}
	for _, p := range items {
		st[p.Name] = [2]string{p.Status, p.Source}
	}
	want := map[string][2]string{
		"Mozilla Firefox (x64 ru)": {"update", "winget"}, "7-Zip 23.01 (x64)": {"update", "winget"},
		"Notepad++ (64-bit)": {"ok", "winget"}, "Google Chrome": {"update", "winget"}, "Random Tool": {"unknown", ""},
		"git": {"update", "scoop"}, "jq": {"ok", "scoop"}, "Telegram": {"update", "msstore"}, "vlc": {"ok", "choco"},
	}
	for n, w := range want {
		if st[n] != w {
			t.Errorf("%s: получено %v, ожидалось %v", n, st[n], w)
		}
	}
	for _, p := range items { // та же программа найдена и в Chocolatey — это запасной источник
		if p.Name == "Google Chrome" && (len(p.Alts) != 1 || p.Alts[0].Source != "choco" || p.Alts[0].Available != "121.0") {
			t.Errorf("запасные источники Chrome: %+v", p.Alts)
		}
		if p.Name == "7-Zip 23.01 (x64)" && len(p.Alts) != 0 {
			t.Errorf("у 7-Zip запасных источников быть не должно: %+v", p.Alts)
		}
	}
	if !strings.Contains(strings.Join(logs, "\n"), "winget: известных программ") {
		t.Errorf("нет диагностики winget: %v", logs)
	}
	off := scanPrograms(map[string]bool{"winget": true, "msstore": false, "choco": false, "scoop": false}, func(string) {}, NewDiag())
	for _, p := range off {
		if p.Source == "msstore" || p.Source == "choco" || p.Source == "scoop" {
			t.Errorf("источник отключён, но найден: %+v", p)
		}
	}
}

func TestScanDrivers(t *testing.T) {
	installFakes(t)
	wuError.Store(false)
	var logs []string
	items, ok := scanDrivers(func(s string) { logs = append(logs, s) }, true, time.Second, NewDiag(), nil)
	by := map[string]Driver{}
	for _, d := range items {
		by[d.Name] = d
	}
	if !ok {
		t.Fatal("Центр обновления должен быть доступен")
	}
	nv := by["NVIDIA GeForce RTX 3060"]
	if nv.Status != "update" || nv.Available != "31.0.15.5123" || nv.Version != "31.0.15.3623" || nv.UID != g1 || nv.Risk != "mid" {
		t.Errorf("NVIDIA: %+v", nv)
	}
	me := by["Intel(R) Management Engine Interface"]
	if me.Status != "update" || me.Risk != "high" || !me.Reboot {
		t.Errorf("ME: %+v", me)
	}
	rl := by["Realtek Audio Effects"]
	if rl.Status != "update" || rl.Version != "" || rl.Risk != "low" {
		t.Errorf("Realtek без устройства: %+v", rl)
	}
	if by["Intel(R) Wi-Fi 6 AX201"].Status != "ok" {
		t.Error("Wi-Fi должен быть «обновлений нет»")
	}
	if _, bad := by["HID-compliant mouse"]; bad {
		t.Error("встроенные драйверы должны скрываться")
	}
	if len(items) < 3 || items[0].Status != "update" {
		t.Errorf("обновления должны идти первыми: %v", items)
	}
	all, _ := scanDrivers(func(string) {}, false, time.Second, NewDiag(), nil)
	found := false
	for _, d := range all {
		found = found || d.Name == "HID-compliant mouse"
	}
	if !found {
		t.Error("при выключенном скрытии встроенные драйверы должны быть в списке")
	}
	wuError.Store(true)
	defer wuError.Store(false)
	logs = nil
	bad, ok2 := scanDrivers(func(s string) { logs = append(logs, s) }, true, time.Second, NewDiag(), nil)
	if ok2 || !strings.Contains(strings.Join(logs, "\n"), "8024402C") {
		t.Errorf("ошибка Центра обновления должна попадать в журнал: ok=%v logs=%v", ok2, logs)
	}
	for _, d := range bad {
		if d.Status != "ok" && d.Status != "missing" {
			t.Errorf("без данных от Центра обновления статус должен быть ok или missing: %+v", d)
		}
	}
	if len(bad) < 3 {
		t.Error("список установленных драйверов должен сохраняться при сбое Центра обновления")
	}
}

func TestDriverHelpers(t *testing.T) {
	if driverRisk("Firmware") != "high" || driverRisk("Display") != "mid" || driverRisk("HIDClass") != "low" {
		t.Error("оценка риска")
	}
	if extractVersion("Intel - System - 10.1.2.3") != "10.1.2.3" || extractVersion("no digits") != "" {
		t.Error("версия из заголовка")
	}
	if l, _ := vendorLink(Driver{Manufacturer: "NVIDIA"}); l != "NVIDIA" {
		t.Error("сайт производителя NVIDIA")
	}
	if _, u := vendorLink(Driver{Name: "Foo"}); !strings.Contains(u, "bing.com") {
		t.Error("запасная ссылка поиска")
	}
	if !strings.Contains(driverAdvice(Driver{Cls: "Display"}), "NVIDIA") {
		t.Error("совет для видеодрайвера")
	}
}

func TestScriptsRejectInjection(t *testing.T) {
	if s, err := installScript(g1); err != nil || !strings.Contains(s, g1) {
		t.Fatalf("валидный GUID: %v", err)
	}
	for _, bad := range []string{"", "x'; Remove-Item C:\\ -Recurse; '", g1 + "'"} {
		if _, err := installScript(bad); err == nil {
			t.Errorf("installScript принял мусор %q", bad)
		}
	}
	s, err := rollbackScript(`PCI\VEN_10DE&DEV_2503\4&1`, "oem12.inf", "")
	if err != nil || !strings.Contains(s, "Копии нет") || !strings.Contains(s, "ROLLBACK:DONE") {
		t.Fatalf("rollbackScript: %v", err)
	}
	if _, err := rollbackScript("x'; calc; '", "", ""); err == nil {
		t.Error("rollbackScript принял мусор")
	}
	if !strings.Contains(installTmpl, "BeginDownload") || !strings.Contains(installTmpl, "Wait-Wua $job 'Загрузка'") || !strings.Contains(installTmpl, "BeginInstall") {
		t.Error("установка драйвера должна выводить прогресс загрузки")
	}
}

// ------------------------------------------------------ «сторож» зависаний ---
func sleepCmd(sec int) []string {
	if runtime.GOOS == "windows" {
		return []string{"powershell", "-NoProfile", "-Command", "Start-Sleep -Seconds " + itoaT(sec)}
	}
	return []string{"sh", "-c", "sleep " + itoaT(sec)}
}

func itoaT(n int) string { return strconv.Itoa(n) }

func TestIdleKillsHungProcess(t *testing.T) {
	var out []string
	start := time.Now()
	res := streamCmd(context.Background(), sleepCmd(60), func(s string) { out = append(out, s) },
		RunOpts{IdleLimit: 6 * time.Second, Sample: defaultSampler, SampleEvery: time.Second})
	el := time.Since(start)
	if !res.Idle || res.OK() {
		t.Fatalf("зависший процесс должен быть остановлен: %+v, вывод=%v", res, out)
	}
	if el < 5*time.Second || el > 25*time.Second {
		t.Fatalf("остановка не вовремя: %v", el)
	}
	if !strings.Contains(strings.Join(out, "\n"), "завис") {
		t.Errorf("нет сообщения о зависании: %v", out)
	}
}

func TestBusyProcessIsNotKilled(t *testing.T) {
	// Нет вывода, но процесс работает (процессор/диск) — это не зависание.
	var cmd []string
	sample := defaultSampler
	if runtime.GOOS == "windows" {
		cmd = []string{"powershell", "-NoProfile", "-Command", "$e=(Get-Date).AddSeconds(14); while((Get-Date) -lt $e){ [math]::Sqrt(12345) | Out-Null }"}
	} else {
		cmd = []string{"sh", "-c", "sleep 9"}
		var n uint64
		sample = func(int) (uint64, uint64) { n += 500; return n, 0 } // «растущая» нагрузка
	}
	res := streamCmd(context.Background(), cmd, func(string) {}, RunOpts{IdleLimit: 6 * time.Second, Sample: sample, SampleEvery: time.Second})
	if res.Idle || !res.OK() {
		t.Fatalf("работающий процесс остановлен как зависший: %+v", res)
	}
}

func TestCancelStopsProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(1500*time.Millisecond, cancel)
	start := time.Now()
	res := streamCmd(ctx, sleepCmd(60), func(string) {}, RunOpts{})
	if !res.Cancelled || time.Since(start) > 15*time.Second {
		t.Fatalf("отмена: %+v за %v", res, time.Since(start))
	}
}

// ------------------------------------------------------------ настройки ---
func TestSettingsCompatWithPythonVersion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	old := `{"geometry":"1180x760","close_mode":"auto","sources":{"winget":true,"choco":false},"drivers":{"restore_point":false,"backup":true},
	 "pins":{"mozillafirefox":{"name":"Mozilla Firefox","version":"130.0"}},
	 "history":[{"time":"t","name":"X","id":"x","source":"winget","action":"update","from":"1","to":"2","ok":true,"kind":"program","jid":"j","log":["a","b"]}],
	 "cache":[{"name":"X","version":"1","available":"2","publisher":"","id":"x","source":"winget","status":"update","location":""}],
	 "drv_cache":[{"name":"OldNoRisk","version":"1"}]}`
	os.WriteFile(p, []byte(old), 0o644)
	s := loadSettings(p)
	if s.CloseMode != "auto" || s.Sources["choco"] || !s.Sources["scoop"] || s.Drivers.RestorePoint || len(s.History) != 1 || len(s.History[0].Log) != 2 ||
		s.Pins["mozillafirefox"].Version != "130.0" || len(s.Cache) != 1 || len(s.DrvCache) != 0 || s.IdleSeconds != 90 {
		t.Fatalf("настройки старой версии не загрузились: %+v", s)
	}
	os.WriteFile(p, []byte("не json"), 0o644)
	if loadSettings(p).CloseMode != "ask" {
		t.Error("повреждённый файл должен давать значения по умолчанию")
	}
}

// ------------------------------------------------------------- HTTP-сервер ---
func newTestServer(t *testing.T) (*Server, *App) {
	t.Setenv("UC_DATA_DIR", t.TempDir())
	app := NewApp(dataDir())
	return NewServer(app, "tok123", 1234), app
}

func call(s *Server, method, path, host, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = host
	if token != "" {
		r.Header.Set("X-Token", token)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestServerSecurity(t *testing.T) {
	s, _ := newTestServer(t)
	if w := call(s, "GET", "/api/state", "127.0.0.1:1234", "", ""); w.Code != 403 {
		t.Errorf("без токена: %d", w.Code)
	}
	if w := call(s, "GET", "/api/state", "127.0.0.1:1234", "wrong", ""); w.Code != 403 {
		t.Errorf("неверный токен: %d", w.Code)
	}
	if w := call(s, "GET", "/api/state", "evil.example.com:1234", "tok123", ""); w.Code != 403 {
		t.Errorf("чужой Host (DNS rebinding): %d", w.Code)
	}
	if w := call(s, "GET", "/api/state", "127.0.0.1:1234", "tok123", ""); w.Code != 200 {
		t.Errorf("корректный запрос: %d", w.Code)
	}
	w := call(s, "GET", "/", "127.0.0.1:1234", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `content="tok123"`) || strings.Contains(w.Body.String(), "__TOKEN__") {
		t.Error("токен сеанса должен подставляться в страницу")
	}
}

func TestServerJSONNeverNullLists(t *testing.T) {
	s, _ := newTestServer(t)
	var st map[string]any
	json.Unmarshal(call(s, "GET", "/api/state", "127.0.0.1:1", "tok123", "").Body.Bytes(), &st)
	for _, k := range []string{"programs", "drivers", "history"} {
		if _, isList := st[k].([]any); !isList {
			t.Errorf("%s должен быть массивом, а не null: %v", k, st[k])
		}
	}
	var pre map[string]any
	json.Unmarshal(call(s, "POST", "/api/programs/precheck", "127.0.0.1:1", "tok123", `{"keys":["nope"]}`).Body.Bytes(), &pre)
	if _, isList := pre["found"].([]any); !isList {
		t.Errorf("precheck.found должен быть массивом: %v", pre["found"])
	}
	// ошибка прошлой версии: найденных процессов нет → null ломал интерфейс
}

func TestServerSettingsValidationAndExport(t *testing.T) {
	s, app := newTestServer(t)
	call(s, "POST", "/api/settings", "127.0.0.1:1", "tok123", `{"close_mode":"hack","idle_seconds":1,"driver_idle_seconds":120,"sources":{"scoop":false,"evil":true}}`)
	if app.set.CloseMode != "ask" || app.set.IdleSeconds != 90 || app.set.DriverIdleSeconds != 120 || app.set.Sources["scoop"] {
		t.Errorf("валидация настроек: %+v", app.set)
	}
	if _, bad := app.set.Sources["evil"]; bad {
		t.Error("неизвестный источник не должен добавляться")
	}
	w := call(s, "GET", "/api/export.csv?tab=drivers", "127.0.0.1:1", "tok123", "")
	cd := w.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "UpdateChecker-v"+Version+"-drivers.csv") {
		t.Errorf("в имени файла должна быть версия: %q", cd)
	}
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "\ufeff") {
		t.Error("CSV должен быть в UTF-8 с BOM")
	}
}

func TestDriverRollbackRejectsBadHistory(t *testing.T) {
	s, app := newTestServer(t)
	app.set.History = []HistEntry{{Kind: "program", Action: "update", OK: true}}
	if w := call(s, "POST", "/api/drivers/rollback", "127.0.0.1:1", "tok123", `{"index":0}`); w.Code != 400 {
		t.Errorf("откат не-драйвера: %d", w.Code)
	}
	if w := call(s, "POST", "/api/drivers/rollback", "127.0.0.1:1", "tok123", `{"index":9}`); w.Code != 404 {
		t.Errorf("несуществующая запись: %d", w.Code)
	}
}

// ------------------------------------------------- задачи установки (демо) ---
func waitIdle(t *testing.T, a *App, max time.Duration) {
	t.Helper()
	end := time.Now().Add(max)
	for time.Now().Before(end) {
		if !a.busy() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("операция не завершилась вовремя")
}

func TestJobsDemo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("демо-команды используют sh")
	}
	t.Setenv("UC_DATA_DIR", t.TempDir())
	a := NewApp(dataDir())
	a.enableDemo()
	defer func() { demoMode, scanDemo = false, false }()
	a.set.IdleSeconds = 3

	ff, _ := a.findProgram(norm("Mozilla Firefox"))
	if err := a.startProgramJobs([]ProgJob{{Item: ff, Action: "update"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.startProgramJobs([]ProgJob{{Item: ff, Action: "update"}}); err == nil {
		t.Error("вторая операция одновременно должна отклоняться")
	}
	waitIdle(t, a, 20*time.Second)
	p, _ := a.findProgram(norm("Mozilla Firefox"))
	if p.Status != "ok" || p.Version != "131.0" || p.Available != "" {
		t.Errorf("обновлённая программа должна уйти из списка обновлений: %+v", p)
	}
	h := a.set.History[len(a.set.History)-1]
	if !h.OK || h.Kind != "program" || len(h.Log) < 3 || h.JID == "" {
		t.Errorf("запись истории: %+v", h)
	}
	// зависание: автоматическая остановка через IdleSeconds, операция завершается, «Стоп» не остаётся
	hang, _ := a.findProgram(norm("Hanging App"))
	a.startProgramJobs([]ProgJob{{Item: hang, Action: "update"}})
	waitIdle(t, a, 30*time.Second)
	h = a.set.History[len(a.set.History)-1]
	if h.OK || !strings.Contains(strings.Join(h.Log, "\n"), "завис") {
		t.Errorf("зависшая установка должна быть записана как ошибка: %+v", h)
	}
	if a.task != nil {
		t.Error("задача должна быть снята после завершения")
	}
	// драйверы: успех + ошибка, точка восстановления и копия
	a.set.DriverIdleSeconds = 60
	aud, _ := a.findDriver(Driver{DeviceID: `PCI\VEN_` + norm("Realtek High Definition Audio")}.Key())
	cam, _ := a.findDriver(Driver{DeviceID: `PCI\VEN_` + norm("Integrated Camera")}.Key())
	a.startDriverJobs([]DrvJob{{Item: aud, Action: "update"}, {Item: cam, Action: "update"}})
	waitIdle(t, a, 30*time.Second)
	n := len(a.set.History)
	if n < 2 || !a.set.History[n-2].OK || a.set.History[n-1].OK || a.set.History[n-2].Kind != "driver" {
		t.Fatalf("драйверы: %+v", a.set.History[max(0, n-2):])
	}
	if a.set.History[n-2].Extra["backup"] == "" {
		t.Error("должна быть создана резервная копия драйвера")
	}
}

func TestShouldQuit(t *testing.T) {
	now := time.Now()
	st := now.Add(-time.Hour)
	cases := []struct {
		name    string
		clients int
		ping    time.Time
		busy    bool
		want    bool
	}{
		{"окно открыто (поток событий), пульса давно нет — не выходим", 1, now.Add(-10 * time.Minute), false, false},
		{"окно закрыто, пульс свежий — ждём", 0, now.Add(-5 * time.Second), false, false},
		{"окно закрыто, пульса нет 30 с — выходим", 0, now.Add(-30 * time.Second), false, true},
		{"окно закрыто, но идёт установка — не выходим", 0, now.Add(-time.Hour), true, false},
		{"окно так и не открылось (> 120 с) — выходим", 0, time.Time{}, false, true},
	}
	for _, c := range cases {
		if got := shouldQuit(now, c.clients, c.ping, st, c.busy); got != c.want {
			t.Errorf("%s: получено %v", c.name, got)
		}
	}
	if shouldQuit(now, 0, time.Time{}, now.Add(-30*time.Second), false) {
		t.Error("в первые 2 минуты без окна выходить рано")
	}
}

// ------------------------------------------------- запоминание размеров ---
func TestUISizesPersistAndValidate(t *testing.T) {
	s, app := newTestServer(t)
	post := func(body string) int { return call(s, "POST", "/api/ui", "127.0.0.1:1", "tok123", body).Code }
	if c := post(`{"log_h":300,"details_h":240,"win_w":1500,"win_h":950,"win_x":-1200,"win_y":40,"win_max":false}`); c != 200 {
		t.Fatalf("сохранение: %d", c)
	}
	u := app.set.UI
	if u.LogH != 300 || u.DetailsH != 240 || u.WinW != 1500 || u.WinH != 950 || u.WinX != -1200 || u.WinY != 40 || !u.WinPos || u.WinMax {
		t.Fatalf("сохранено неверно: %+v", u)
	}
	// дробные размеры (бывают при перетаскивании) округляются, а не отклоняют весь запрос
	if c := post(`{"log_h":229.703125,"details_h":239.4}`); c != 200 || app.set.UI.LogH != 230 || app.set.UI.DetailsH != 239 {
		t.Fatalf("дробные значения: код %d, %+v", c, app.set.UI)
	}
	post(`{"log_h":300,"details_h":240}`)
	u = app.set.UI
	// нелепые значения игнорируются, прежние остаются
	post(`{"log_h":5,"details_h":99999,"win_w":10,"win_h":99999,"win_x":999999,"win_y":0}`)
	if app.set.UI != u {
		t.Errorf("значения вне диапазона не должны сохраняться: %+v", app.set.UI)
	}
	// «развёрнуто» не затирает обычный размер (он нужен при выходе из развёрнутого состояния)
	post(`{"win_max":true}`)
	if !app.set.UI.WinMax || app.set.UI.WinW != 1500 {
		t.Errorf("развёрнутое окно: %+v", app.set.UI)
	}
	// после «перезапуска» (новый App на тех же данных) размеры восстановлены и попадают в страницу
	app2 := NewApp(app.dir)
	if app2.set.UI.LogH != 300 || app2.set.UI.WinW != 1500 {
		t.Fatalf("после перезапуска: %+v", app2.set.UI)
	}
	s2 := NewServer(app2, "tok999", 1)
	page := call(s2, "GET", "/", "127.0.0.1:1", "", "").Body.String()
	if !strings.Contains(page, `"log_h":300`) || !strings.Contains(page, `"details_h":240`) || strings.Contains(page, "__UI__") {
		t.Errorf("сохранённые размеры не попали в страницу")
	}
	var st map[string]any
	json.Unmarshal(call(s2, "GET", "/api/state", "127.0.0.1:1", "tok999", "").Body.Bytes(), &st)
	if ui, ok := st["ui"].(map[string]any); !ok || ui["log_h"].(float64) != 300 {
		t.Errorf("state.ui: %v", st["ui"])
	}
	// старый settings.json без блока ui загружается без ошибок
	p := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(p, []byte(`{"close_mode":"ask"}`), 0o644)
	if o := loadSettings(p).UI; o != (UISettings{}) {
		t.Errorf("по умолчанию размеры не заданы: %+v", o)
	}
}

func TestWindowArgs(t *testing.T) {
	if a := windowArgs(UISettings{}); strings.Join(a, " ") != "--window-size=1320,900" {
		t.Errorf("по умолчанию: %v", a)
	}
	a := strings.Join(windowArgs(UISettings{WinW: 1500, WinH: 950, WinX: -1200, WinY: 0, WinPos: true}), " ")
	if a != "--window-size=1500,950 --window-position=-1200,0" {
		t.Errorf("сохранённые размер и положение (0 — валидная координата): %s", a)
	}
	if a := strings.Join(windowArgs(UISettings{WinW: 1500, WinH: 950, WinMax: true}), " "); !strings.Contains(a, "--start-maximized") {
		t.Errorf("развёрнутое окно: %s", a)
	}
	if a := strings.Join(windowArgs(UISettings{WinW: 100, WinH: 50, WinX: 999999, WinPos: true}), " "); a != "--window-size=1320,900" {
		t.Errorf("нелепые значения должны заменяться значениями по умолчанию: %s", a)
	}
}

// ------------------------------------------- коды winget и цепочка обновления ---
func TestJudgeExplainsExitCodes(t *testing.T) {
	var logs []string
	jl := func(s string) { logs = append(logs, s) }
	o := judge(RunResult{Code: 0x8A15002B}, jl, nil)
	if o.OK || o.Reason != "not_applicable" || o.Code != "0x8a15002b" || !strings.Contains(strings.Join(logs, ""), "не подходит к вашей установке") {
		t.Errorf("0x8A15002B: %+v %v", o, logs)
	}
	if o := judge(RunResult{Code: 0x8A150010}, jl, nil); o.Reason != "not_applicable" {
		t.Errorf("0x8A150010: %+v", o)
	}
	if o := judge(RunResult{Code: 1603}, jl, nil); o.Reason != "error" {
		t.Errorf("обычная ошибка: %+v", o)
	}
	logs = nil
	o = judge(RunResult{Idle: true}, jl, []string{"Найдено", "Скачивание https://nodejs.org/dist/v26.14.0/node-v26.14.0-x64.msi"})
	if o.Reason != "hang" || !strings.Contains(strings.Join(logs, ""), "nodejs.org") {
		t.Errorf("зависание должно называть сайт загрузки: %+v %v", o, logs)
	}
	if !judge(RunResult{Code: 0}, jl, nil).OK || !judge(RunResult{Cancelled: true}, jl, nil).Cancelled {
		t.Error("успех и отмена")
	}
	if lastHost([]string{"без ссылок"}) != "" {
		t.Error("lastHost без ссылок")
	}
}

func TestInstallOverCommand(t *testing.T) {
	c := strings.Join(installCmd(Program{Source: "winget", ID: "Apple.Bonjour"}, false), " ")
	if !strings.HasPrefix(c, "winget install --id Apple.Bonjour --exact") || strings.Contains(c, "--force") {
		t.Errorf("install: %s", c)
	}
	if f := strings.Join(installCmd(Program{Source: "winget", ID: "X"}, true), " "); !strings.HasSuffix(f, "--force") {
		t.Errorf("install --force: %s", f)
	}
	if installCmd(Program{Source: "choco", ID: "x"}, false) != nil {
		t.Error("установка поверх — только для winget/msstore")
	}
}

func TestFallbackChainDemo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("демо-команды используют sh")
	}
	t.Setenv("UC_DATA_DIR", t.TempDir())
	a := NewApp(dataDir())
	a.enableDemo()
	defer func() { demoMode, scanDemo = false, false; delete(notApplicableCodes, 43) }()
	a.set.IdleSeconds = 5
	run := func(name string) HistEntry {
		p, ok := a.findProgram(norm(name))
		if !ok {
			t.Fatalf("нет программы %s", name)
		}
		if err := a.startProgramJobs([]ProgJob{{Item: p, Action: "update"}}); err != nil {
			t.Fatal(err)
		}
		waitIdle(t, a, 30*time.Second)
		return a.set.History[len(a.set.History)-1]
	}
	logOf := func(h HistEntry) string { return strings.Join(h.Log, "\n") }

	h := run("NotApplicable App") // upgrade не применим → установка поверх помогает
	if !h.OK || !strings.Contains(logOf(h), "установить новую версию поверх") || !strings.Contains(logOf(h), "установка поверх") {
		t.Errorf("установка поверх: ok=%v\n%s", h.OK, logOf(h))
	}
	if _, bad := a.set.Failed[norm("NotApplicable App")]; bad {
		t.Error("после успеха пометки быть не должно")
	}
	h = run("Stubborn App") // не помогла и установка поверх → выручает Chocolatey
	if !h.OK || !strings.Contains(logOf(h), "winget install --force") || !strings.Contains(logOf(h), "Проверяю другой источник: Chocolatey") {
		t.Errorf("другой источник: ok=%v\n%s", h.OK, logOf(h))
	}
	h = run("Dead End") // ничего не помогло → пометка и подсказка про ручную установку
	if h.OK || !strings.Contains(logOf(h), "ПКМ по программе") {
		t.Errorf("безнадёжный случай: ok=%v\n%s", h.OK, logOf(h))
	}
	key := norm("Dead End")
	if f := a.set.Failed[key]; f.Reason != "not_applicable" || f.Available != "1.2" {
		t.Fatalf("пометка: %+v", f)
	}
	view := func() ProgramView {
		for _, v := range a.snapshot()["programs"].([]ProgramView) {
			if v.Key == key {
				return v
			}
		}
		return ProgramView{}
	}
	if v := view(); v.Failed != "not_applicable" || !v.Updatable {
		t.Errorf("в снимке: %+v", v) // выбрать вручную можно, но «Обновить все» пропустит
	}
	a.mu.Lock() // вышла новая версия — прошлая неудача больше не считается
	for i := range a.programs {
		if a.programs[i].Key() == key {
			a.programs[i].Available = "1.3"
		}
	}
	a.mu.Unlock()
	if view().Failed != "" {
		t.Error("для новой версии пометка должна исчезнуть")
	}
	a.clearFailed([]string{key})
	if _, bad := a.set.Failed[key]; bad {
		t.Error("clearFailed")
	}
}

// -------------------------------------------- устройства без драйвера ---
func TestDescribeHWIDs(t *testing.T) {
	cases := []struct {
		ids                   []string
		bus, ven, dev, vendor string
	}{
		{[]string{`PCI\VEN_8086&DEV_A0E0&SUBSYS_72708086&REV_20`, `PCI\VEN_8086&DEV_A0E0`}, "PCI", "8086", "A0E0", "Intel"},
		{[]string{`USB\VID_0bda&PID_8153&REV_3000`}, "USB", "0BDA", "8153", "Realtek"},
		{[]string{`HDAUDIO\FUNC_01&VEN_10EC&DEV_0256&SUBSYS_1`}, "HDAUDIO", "10EC", "0256", "Realtek"},
		{[]string{`PCI\VEN_ABCD&DEV_0001`}, "PCI", "ABCD", "0001", ""},
		{[]string{`ACPI\INT33A1`}, "ACPI", "", "INT33A1", ""},
		{nil, "", "", "", ""},
	}
	for _, c := range cases {
		h := describeHWIDs(c.ids)
		if h.Bus != c.bus || h.Ven != c.ven || h.Dev != c.dev || h.Vendor != c.vendor {
			t.Errorf("%v → %+v", c.ids, h)
		}
	}
	if h := describeHWIDs([]string{`PCI\VEN_8086&DEV_A0E0&SUBSYS_72708086&REV_20`}); h.Subsys != "72708086" {
		t.Errorf("subsys: %+v", h)
	}
	if shortHWID([]string{`PCI\VEN_8086&DEV_A0E0&SUBSYS_72708086&REV_20`}) != `PCI\VEN_8086&DEV_A0E0` {
		t.Error("shortHWID")
	}
}

func TestMissingDevicesParsedAndFiltered(t *testing.T) {
	installFakes(t)
	res := missingDevices(NewDiag())
	by := map[string]Driver{}
	for _, d := range res {
		by[d.Name] = d
	}
	if len(res) != 3 {
		t.Fatalf("ожидалось 3 устройства (отключённое и неподключённое — не в счёт): %d %v", len(res), res)
	}
	a := by["Unknown device (Intel 9999)"] // безымянное устройство получает понятное имя по ID
	if !a.Missing || a.Status != "missing" || a.Problem != 28 || !strings.Contains(a.ProblemText, "не установлены") || a.Bus != "PCI" || a.VendorName != "Intel" || a.Subsys != "72708086" || len(a.HWIDs) != 4 {
		t.Errorf("PCI-устройство: %+v", a)
	}
	b := by["Unknown USB Device (Device Descriptor Request Failed)"]
	if b.Problem != 43 || b.Bus != "USB" || b.VendorName != "Realtek" || b.Dev != "8153" {
		t.Errorf("USB-устройство: %+v", b)
	}
	c := by["Камера без драйвера"] // один ID пришёл строкой, а не массивом
	if len(c.HWIDs) != 1 || c.Risk != "low" || c.Problem != 10 {
		t.Errorf("камера: %+v", c)
	}
	if problemText(999) != "Ошибка устройства (код 999)" {
		t.Error("неизвестный код")
	}
}

func TestScanDriversMatchesMissingWithWindowsUpdate(t *testing.T) {
	installFakes(t)
	wuError.Store(false)
	var logs []string
	items, ok := scanDrivers(func(s string) { logs = append(logs, s) }, true, time.Second, NewDiag(), nil)
	if !ok {
		t.Fatal("Центр обновления должен быть доступен")
	}
	var found, nofound, cam Driver
	for _, d := range items {
		switch {
		case strings.HasPrefix(d.Name, "Unknown device"):
			found = d
		case strings.HasPrefix(d.Name, "Unknown USB"):
			nofound = d
		case d.Name == "Камера без драйвера":
			cam = d
		}
	}
	if !found.Missing || found.Status != "update" || found.UID != g4 || found.Available != "1.2.3.4" || found.Problem != 28 || found.Bus != "PCI" {
		t.Errorf("драйвер из Центра обновления для устройства без драйвера: %+v", found)
	}
	if !nofound.Missing || nofound.Status != "missing" || nofound.UID != "" || nofound.VendorName != "Realtek" {
		t.Errorf("устройство, для которого драйвера нигде нет: %+v", nofound)
	}
	if cam.Status != "missing" {
		t.Errorf("камера: %+v", cam)
	}
	count := 0
	for _, d := range items {
		if strings.HasPrefix(d.Name, "Unknown device") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("устройство не должно дублироваться: %d", count)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "устройств без драйвера: 3") {
		t.Errorf("в журнале должно быть число устройств без драйвера: %v", logs)
	}
	// без Центра обновления устройства без драйвера всё равно находятся
	wuError.Store(true)
	defer wuError.Store(false)
	items, ok = scanDrivers(func(string) {}, true, time.Second, NewDiag(), nil)
	n := 0
	for _, d := range items {
		if d.Status == "missing" {
			n++
		}
	}
	if ok || n != 3 {
		t.Errorf("при недоступном Центре обновления: ok=%v без драйвера=%d", ok, n)
	}
}

func TestHwLinks(t *testing.T) {
	d := Driver{Name: "Unknown", HWIDs: []string{`PCI\VEN_8086&DEV_A0E0&SUBSYS_72708086&REV_20`}, Bus: "PCI", Ven: "8086", Dev: "A0E0", VendorName: "Intel"}
	search, ids, vl, vu := hwLinks(d)
	if !strings.Contains(search, "bing.com") || !strings.Contains(search, "VEN_8086%26DEV_A0E0") || strings.Contains(search, "SUBSYS") {
		t.Errorf("поиск по ID без «хвоста»: %s", search)
	}
	if ids != "https://pci-ids.ucw.cz/read/PC/8086/a0e0" || vl == "" || vu == "" {
		t.Errorf("ids=%s vendor=%s %s", ids, vl, vu)
	}
	u := Driver{Bus: "USB", Ven: "0BDA", Dev: "8153", HWIDs: []string{`USB\VID_0BDA&PID_8153`}}
	if _, ids, _, vu := hwLinks(u); ids != "https://devicehunt.com/view/type/usb/vendor/0BDA/device/8153" || vu != "" {
		t.Errorf("USB: %s %s", ids, vu)
	}
	if s, ids, _, _ := hwLinks(Driver{Name: "Нет ID"}); !strings.Contains(s, "bing.com") || ids != "" {
		t.Errorf("без ID: %s %s", s, ids)
	}
}

func TestDriverOpenEndpoint(t *testing.T) {
	s, app := newTestServer(t)
	demoMode = true // ссылки только возвращаются, браузер не запускается
	defer func() { demoMode = false }()
	m := Driver{Name: "Unknown (Intel A0E0)", DeviceID: `PCI\X\1`, Missing: true, Status: "missing", HWIDs: []string{`PCI\VEN_8086&DEV_A0E0`}, Bus: "PCI", Ven: "8086", Dev: "A0E0", VendorName: "Intel"}
	app.drivers = []Driver{m, {Name: "Обычный драйвер", DeviceID: `PCI\Y\2`, Manufacturer: "NVIDIA", Status: "ok"}}
	post := func(key, kind string) (int, string) {
		w := call(s, "POST", "/api/drivers/open", "127.0.0.1:1", "tok123", `{"key":"`+key+`","kind":"`+kind+`"}`)
		return w.Code, w.Body.String()
	}
	for kind, want := range map[string]string{"search": "bing.com", "ids": "pci-ids.ucw.cz", "vendor": "intel.com", "wu": "ms-settings:windowsupdate-optionalupdates"} {
		if c, body := post(m.Key(), kind); c != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d %s", kind, c, body)
		}
	}
	if c, _ := post(m.Key(), "format-c"); c != 400 {
		t.Errorf("неизвестное действие: %d", c)
	}
	if c, _ := post("nope", "search"); c != 404 {
		t.Errorf("неизвестный драйвер: %d", c)
	}
	if c, body := post(Driver{DeviceID: `PCI\Y\2`}.Key(), "vendor"); c != 200 || !strings.Contains(body, "nvidia.com") {
		t.Errorf("обычный драйвер: %d %s", c, body)
	}
	if c, _ := post(Driver{DeviceID: `PCI\Y\2`}.Key(), "ids"); c != 404 {
		t.Errorf("для устройства без распознанного ID ссылки «ids» нет: %d", c)
	}
}

func TestInstalledDriverNoLongerMissing(t *testing.T) {
	t.Setenv("UC_DATA_DIR", t.TempDir())
	a := NewApp(dataDir())
	a.drivers = []Driver{{Name: "Intel USB", DeviceID: `PCI\Z`, Missing: true, Problem: 28, ProblemText: "x", Status: "update", UID: g4, Available: "1.2.3.4"}}
	a.addHistory(HistEntry{Name: "Intel USB", Kind: "driver", Action: "update", OK: true, To: "1.2.3.4", Extra: map[string]string{"device_id": `PCI\Z`}})
	d := a.drivers[0]
	if d.Missing || d.Problem != 0 || d.Status != "ok" || d.Version != "1.2.3.4" || d.UID != "" {
		t.Errorf("после установки драйвера устройство не должно считаться «без драйвера»: %+v", d)
	}
}

func TestRescanHardwareDemo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("демо-команды используют sh")
	}
	t.Setenv("UC_DATA_DIR", t.TempDir())
	a := NewApp(dataDir())
	a.enableDemo()
	defer func() { demoMode, scanDemo = false, false; delete(notApplicableCodes, 43) }()
	if err := a.startRescanHardware(); err != nil {
		t.Fatal(err)
	}
	if err := a.startRescanHardware(); err == nil {
		t.Error("вторая операция одновременно должна отклоняться")
	}
	time.Sleep(500 * time.Millisecond)
	waitIdle(t, a, 15*time.Second)
	time.Sleep(2 * time.Second) // после перечитывания автоматически идёт проверка драйверов
	waitIdle(t, a, 15*time.Second)
	if !strings.Contains(a.status.Text, "ГОТОВО") {
		t.Errorf("после перечитывания должна пройти проверка драйверов: %q", a.status.Text)
	}
}
