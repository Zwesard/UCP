package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

func TestParseInstallerOutput(t *testing.T) {
	lines := []string{
		"   Установка завершена",
		"   Сбой установки с кодом выхода: 1618",
		`   Журнал установщика доступен по адресу: C:\old.log`,
		"   Installer failed with exit code: 1603",
		`   Installer log is available at: C:\Users\u\AppData\Local\Packages\X\LocalState\DiagOutputDir\Mobatek.log`,
	}
	p, c := parseInstallerOutput(lines)
	if c != 1603 || !strings.HasSuffix(p, `Mobatek.log`) {
		t.Errorf("берём последнее упоминание: %q %d", p, c)
	}
	if p, c := parseInstallerOutput([]string{"ничего"}); p != "" || c != 0 {
		t.Error("пустой вывод")
	}
	_, c = parseInstallerOutput([]string{"Сбой установки с кодом выхода: 1603"})
	if c != 1603 {
		t.Error("русская строка")
	}
	for _, n := range []int{1603, 1618, 1638, 1625, 3010, 5, 777} {
		if installerCodeHint(n) == "" {
			t.Errorf("подсказка для %d", n)
		}
	}
}

func utf16le(s string, bom bool) []byte {
	var b []byte
	if bom {
		b = []byte{0xFF, 0xFE}
	}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return b
}

func TestDiagnoseInstallerLog(t *testing.T) {
	dir := t.TempDir()
	body := "MSI (s): Product: MobaXterm\r\nInfo ok\r\nОшибка 1603: фатальная\r\nReturn value 3\r\nError 1603. Fatal error during installation.\r\n"
	p := filepath.Join(dir, "u16.log")
	os.WriteFile(p, utf16le(body, true), 0o644)
	got := diagnoseInstallerLog(p)
	if len(got) != 3 || !strings.Contains(got[1], "Return value 3") {
		t.Errorf("UTF-16: %v", got)
	}
	p8 := filepath.Join(dir, "u8.log")
	os.WriteFile(p8, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o644)
	if got := diagnoseInstallerLog(p8); len(got) != 3 {
		t.Errorf("UTF-8 BOM: %v", got)
	}
	// условие запуска MSI: причина в строке «Product: … -- …»
	pl := filepath.Join(dir, "launch.log")
	os.WriteFile(pl, []byte("MSI (s): Product: MobaXterm -- Для установки требуется закрыть MobaXterm.\nAction ended 20:29:51: LaunchConditions. Return value 3.\n"), 0o644)
	if got := diagnoseInstallerLog(pl); len(got) != 3 || !strings.Contains(got[0], "требуется закрыть") || !strings.Contains(got[2], "LaunchConditions") {
		t.Errorf("LaunchConditions: %v", got)
	}
	// не больше 8 последних строк, дубли убираются
	var many strings.Builder
	for i := 0; i < 9; i++ {
		many.WriteString("Error 100" + string(rune('0'+i)) + " problem\n")
	}
	pm := filepath.Join(dir, "many.log")
	os.WriteFile(pm, []byte(many.String()), 0o644)
	if got := diagnoseInstallerLog(pm); len(got) != 8 || !strings.Contains(got[7], "1008") {
		t.Errorf("лимит: %v", got)
	}
	if diagnoseInstallerLog(filepath.Join(dir, "нет.log")) != nil || diagnoseInstallerLog("") != nil {
		t.Error("нет файла — nil")
	}
}

func TestParseShowAndNames(t *testing.T) {
	text := "Найдено MobaXterm [Mobatek.MobaXterm]\nВерсия: 26.6\nУстановщик:\n  Тип: msi\n  Installer Url: https://download.mobatek.net/2662026/MobaXterm_Installer_v26.6.zip?x=1\n  Installer SHA256: " + strings.Repeat("ab", 32) + "\n"
	l, s := parseShow(text)
	if !strings.HasPrefix(l, "https://download.mobatek.net/") || s != strings.Repeat("ab", 32) {
		t.Errorf("show: %q %q", l, s)
	}
	if l, _ := parseShow("blah https://x.org/a/b/setup.msi blah"); l != "https://x.org/a/b/setup.msi" {
		t.Errorf("общий случай: %q", l)
	}
	if l, s := parseShow("нет ссылок"); l != "" || s != "" {
		t.Error("пусто")
	}
	if n := nameFromURL(l2("https://h/a/MobaXterm_v26.6.zip?token=1")); n != "MobaXterm_v26.6.zip" {
		t.Errorf("имя: %s", n)
	}
	if n := nameFromURL("https://h/download"); n != "download.bin" {
		t.Errorf("без расширения: %s", n)
	}
	if n := dlSafeName(`Mobatek.MobaXterm_26/6:0`); strings.ContainsAny(n, `/:\`) {
		t.Errorf("безопасное имя: %s", n)
	}
}

func l2(s string) string { return s }

func TestHTTPDownloadResumeAndSHA(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 40000) // 640 КБ
	sum := sha256.Sum256(data)
	var hits, ranged atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/f.msi", func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if r.Header.Get("Range") != "" {
			ranged.Add(1)
		}
		if n == 1 { // первая попытка: отдаём половину и рвём соединение
			w.Header().Set("Content-Length", "640000")
			w.WriteHeader(200)
			w.Write(data[:300000])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if hj, ok := w.(http.Hijacker); ok {
				c, _, _ := hj.Hijack()
				c.Close()
			}
			return
		}
		http.ServeContent(w, r, "f.msi", time.Time{}, bytes.NewReader(data))
	})
	mux.HandleFunc("/norange", func(w http.ResponseWriter, r *http.Request) { w.Write(data) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := dlBackoff
	dlBackoff = 10 * time.Millisecond
	defer func() { dlBackoff = old }()

	var logs []string
	lg := func(s string) { logs = append(logs, s) }
	dest := filepath.Join(t.TempDir(), "sub", "f.msi")
	if err := httpDownload(context.Background(), srv.URL+"/f.msi", dest, hex.EncodeToString(sum[:]), 5*time.Second, lg); err != nil {
		t.Fatalf("загрузка: %v\n%v", err, logs)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, data) {
		t.Fatal("содержимое после докачки не совпало")
	}
	if ranged.Load() == 0 || !strings.Contains(strings.Join(logs, "\n"), "докачка") {
		t.Errorf("докачка по Range не использовалась (%d)\n%v", ranged.Load(), logs)
	}
	if _, err := os.Stat(dest + ".part"); err == nil {
		t.Error(".part должен исчезнуть")
	}
	// SHA в base64 (как в Каталоге Майкрософт)
	d2 := filepath.Join(t.TempDir(), "g.msi")
	if err := httpDownload(context.Background(), srv.URL+"/f.msi", d2, base64.StdEncoding.EncodeToString(sum[:]), 5*time.Second, lg); err != nil {
		t.Errorf("base64 SHA: %v", err)
	}
	// неверная сумма → ошибка, файла нет
	d3 := filepath.Join(t.TempDir(), "h.msi")
	err := httpDownload(context.Background(), srv.URL+"/norange", d3, strings.Repeat("0", 64), 5*time.Second, lg)
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("неверный SHA: %v", err)
	}
	if _, e := os.Stat(d3); e == nil {
		t.Error("повреждённый файл не должен остаться")
	}
	// сервер без Range → качаем с начала, без SHA
	if err := httpDownload(context.Background(), srv.URL+"/norange", filepath.Join(t.TempDir(), "n.msi"), "", 5*time.Second, lg); err != nil {
		t.Errorf("без Range: %v", err)
	}
	// 404 → ошибка
	if err := httpDownload(context.Background(), srv.URL+"/нет", filepath.Join(t.TempDir(), "x"), "", time.Second, lg); err == nil {
		t.Error("404 должен быть ошибкой")
	}
}

func TestHTTPDownloadStallAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.Write([]byte("start"))
		w.(http.Flusher).Flush()
		select { // «молчащий» сервер
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	old, oldR := dlBackoff, downloadRetries
	dlBackoff, downloadRetries = time.Millisecond, 1
	defer func() { dlBackoff, downloadRetries = old, oldR }()
	st := time.Now()
	err := httpDownload(context.Background(), srv.URL, filepath.Join(t.TempDir(), "s"), "", time.Second, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "нет данных") || time.Since(st) > 4*time.Second {
		t.Errorf("сторож загрузки: %v (%v)", err, time.Since(st))
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	if err := httpDownload(ctx, srv.URL, filepath.Join(t.TempDir(), "c"), "", 0, func(string) {}); err == nil {
		t.Error("отмена должна прерывать загрузку")
	}
}

func TestUnzipAndFindInstaller(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "pack.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"readme.txt": "x", "bin/Mobax.msi": "msi-data", "../evil.msi": "bad"} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	os.WriteFile(zp, buf.Bytes(), 0o644)
	out := filepath.Join(dir, "out")
	if err := unzipTo(zp, out); err != nil {
		t.Fatal(err)
	}
	if got := findInstaller(out); !strings.HasSuffix(got, "Mobax.msi") {
		t.Errorf("msi в архиве: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "evil.msi")); err == nil {
		t.Error("zip-slip: файл вышел за пределы папки")
	}
	d2 := t.TempDir()
	os.WriteFile(filepath.Join(d2, "a.yaml"), []byte("m"), 0o644)
	os.WriteFile(filepath.Join(d2, "small.exe"), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(d2, "big.exe"), []byte("1234"), 0o644)
	if got := findInstaller(d2); filepath.Base(got) != "big.exe" {
		t.Errorf("приоритет: %q", got)
	}
	os.WriteFile(filepath.Join(d2, "x.msi"), []byte("1"), 0o644)
	if got := findInstaller(d2); filepath.Base(got) != "x.msi" {
		t.Errorf("msi важнее exe: %q", got)
	}
	if findInstaller(t.TempDir()) != "" {
		t.Error("пустая папка")
	}
}

func TestMsiexecCmd(t *testing.T) {
	c := strings.Join(msiexecCmd(`C:\d\a.msi`, `C:\d\m.log`), " ")
	if c != `msiexec /i C:\d\a.msi /qn /norestart /l*v C:\d\m.log` {
		t.Errorf("msiexec: %s", c)
	}
}

// ------------------------------------------------------------ оркестрация (демо) ---
func demoApp(t *testing.T) *App {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("демо-команды используют sh")
	}
	t.Setenv("UC_DATA_DIR", t.TempDir())
	a := NewApp(dataDir())
	a.enableDemo()
	t.Cleanup(func() { demoMode, scanDemo = false, false; delete(notApplicableCodes, 43) })
	a.set.IdleSeconds = 5
	return a
}

func runOne(t *testing.T, a *App, name string) HistEntry {
	t.Helper()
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

func TestBypassMsiRescueDemo(t *testing.T) {
	a := demoApp(t)
	h := runOne(t, a, "MsiRescue App")
	lg := strings.Join(h.Log, "\n")
	for _, want := range []string{"Установщик программы вернул код 1603", "журнал установщика: Return value 3", "Обходной путь", "winget download", "msiexec /i", "обходной путь: установщик скачан"} {
		if !strings.Contains(lg, want) {
			t.Errorf("в журнале нет %q\n%s", want, lg)
		}
	}
	if !h.OK {
		t.Fatalf("обходной путь должен спасти программу\n%s", lg)
	}
	if _, bad := a.set.Failed[norm("MsiRescue App")]; bad {
		t.Error("после успеха пометки быть не должно")
	}
	if _, err := os.Stat(filepath.Join(a.dir, "downloads", "Demo.MsiRescue_1.1")); err == nil {
		t.Error("после успеха папка загрузки должна быть удалена")
	}
}

func TestBypassMsiFailKeepsFolderDemo(t *testing.T) {
	a := demoApp(t)
	h := runOne(t, a, "MsiFail App")
	lg := strings.Join(h.Log, "\n")
	if h.OK {
		t.Fatalf("должно завершиться неудачей\n%s", lg)
	}
	for _, want := range []string{"msiexec вернул код", "Установщик сохранён в папке", "Открыть папку с установщиком"} {
		if !strings.Contains(lg, want) {
			t.Errorf("в журнале нет %q\n%s", want, lg)
		}
	}
	key := norm("MsiFail App")
	f := a.set.Failed[key]
	if f.Reason != "msi_failed" || f.Path == "" {
		t.Fatalf("пометка: %+v", f)
	}
	if _, err := os.Stat(filepath.Join(f.Path, "Demo.MsiFail.msi")); err != nil {
		t.Errorf("установщик должен остаться: %v", err)
	}
	var v ProgramView
	for _, x := range a.snapshot()["programs"].([]ProgramView) {
		if x.Key == key {
			v = x
		}
	}
	if v.Failed != "msi_failed" || v.FailPath != f.Path {
		t.Errorf("снимок: %+v", v)
	}
}

func TestOpenDownloadAPI(t *testing.T) {
	s, app := newTestServer(t)
	dir := t.TempDir()
	app.set.Failed["x"] = FailRec{Available: "1", Reason: "msi_failed", Path: dir}
	demoMode = true
	defer func() { demoMode = false }()
	w := call(s, "POST", "/api/programs/open_download", "127.0.0.1:1", "tok123", `{"key":"x"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "path") {
		t.Errorf("open_download: %d %s", w.Code, w.Body.String())
	}
	if w := call(s, "POST", "/api/programs/open_download", "127.0.0.1:1", "tok123", `{"key":"нет"}`); w.Code != 404 {
		t.Errorf("нет записи: %d", w.Code)
	}
	app.set.Failed["y"] = FailRec{Path: filepath.Join(dir, "удалена")}
	if w := call(s, "POST", "/api/programs/open_download", "127.0.0.1:1", "tok123", `{"key":"y"}`); w.Code != 404 {
		t.Errorf("папка удалена: %d", w.Code)
	}
}

func TestBusy1618RetriesDemo(t *testing.T) {
	a := demoApp(t)
	old := busyWait
	busyWait = 50 * time.Millisecond
	defer func() { busyWait = old }()
	// подмена: «Busy App» отвечает 1618 дважды, потом успех (счётчик в файле)
	cnt := filepath.Join(t.TempDir(), "n")
	a.programs = append(a.programs, Program{Name: "Busy App", ID: "Demo.Busy", Version: "1", Available: "2", Source: "winget", Status: "update"})
	demoBusyCounter = cnt
	defer func() { demoBusyCounter = "" }()
	h := runOne(t, a, "Busy App")
	lg := strings.Join(h.Log, "\n")
	if !h.OK || strings.Count(lg, "Идёт другая установка") != 2 {
		t.Errorf("1618: ok=%v\n%s", h.OK, lg)
	}
}
