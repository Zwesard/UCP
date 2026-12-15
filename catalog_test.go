package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func catGUID(n int) string { return fmt.Sprintf("%08x-0000-1111-2222-333333333333", n) }

// catRow строит строку результатов поиска по реальной структуре страницы каталога.
func catRow(n int, title, products, class, date, ver string, size int) string {
	g := catGUID(n)
	return fmt.Sprintf(`<tr id="%[1]s_R%[2]d"><td id="%[1]s_C0_R%[2]d"><input type="checkbox"></td>`+
		`<td class="resultsbottomBorder resultsIconWidth" id="%[1]s_C1_R%[2]d"><a id='%[1]s_link' href="javascript:void(0);" onclick='goToDetails("%[1]s");'>  %[3]s  </a></td>`+
		`<td class="resultsbottomBorder" id="%[1]s_C2_R%[2]d">%[4]s</td><td id="%[1]s_C3_R%[2]d">%[5]s</td>`+
		`<td id="%[1]s_C4_R%[2]d">%[6]s</td><td id="%[1]s_C5_R%[2]d">%[7]s</td>`+
		`<td id="%[1]s_C6_R%[2]d"><span id='%[1]s_size'>5.2 MB</span><span id='%[1]s_originalSize' style='display: none'>%[8]d</span></td></tr>`,
		g, n, title, products, class, date, ver, size)
}

const (
	w11 = "Windows 11 Client, version 24H2 and later, Servicing Drivers"
	w10 = "Windows 10 Client, version 1809, Servicing Drivers"
)

func TestParseCatalogRows(t *testing.T) {
	page := `<html><table>` +
		catRow(1, "Intel - Net - 23.20.0.4", w11+",Windows 10 Client, version 1903 and later, Servicing Drivers", "Drivers (Networking)", "3/5/2024", "23.20.0.4", 5456789) +
		catRow(2, "Intel Corporation - Net - 21.0.0.1", w10, "Drivers (Networking)", "11/22/2019", "n/a", 100) +
		`</table></html>`
	rows := parseCatalogRows(page)
	if len(rows) != 2 {
		t.Fatalf("строк: %d", len(rows))
	}
	r := rows[0]
	if r.GUID != catGUID(1) || r.Title != "Intel - Net - 23.20.0.4" || r.Class != "Drivers (Networking)" || r.Date != "2024-03-05" || r.Version != "23.20.0.4" || r.Size != 5456789 {
		t.Errorf("строка 1: %+v", r)
	}
	if !strings.Contains(r.Products, "24H2 and later") || !strings.Contains(r.Products, "1903") {
		t.Errorf("продукты: %q", r.Products)
	}
	if rows[1].Date != "2019-11-22" || entryVersion(rows[1]) != "21.0.0.1" {
		t.Errorf("версия из названия при n/a: %+v / %q", rows[1], entryVersion(rows[1]))
	}
	if len(parseCatalogRows("<html>We did not find results</html>")) != 0 || len(parseCatalogRows("")) != 0 {
		t.Error("пустая страница — 0 строк")
	}
	// одинарные кавычки в атрибутах тоже допустимы
	alt := strings.ReplaceAll(catRow(3, "Realtek - Net - 1.0.0.1", w11, "Drivers (Networking)", "1/2/2024", "1.0.0.1", 7), `"`, `'`)
	if r := parseCatalogRows(alt); len(r) != 1 || r[0].Size != 7 {
		t.Errorf("одинарные кавычки: %+v", r)
	}
}

func TestCmpVer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.10", "1.9", 1}, {"2400.1.2", "2300.5.1", 1}, {"31.0.15.3623", "31.0.101.5186", -1},
		{"1.0", "1.0.0.0", 0}, {"", "1", -1}, {"6.0.9500", "6.0.9", 1}, {"v2.0", "1.99.99", 1},
	}
	for _, c := range cases {
		if got := cmpVer(c.a, c.b); got != c.want {
			t.Errorf("cmpVer(%q,%q)=%d, ожидалось %d", c.a, c.b, got, c.want)
		}
	}
}

func TestProductBuilds(t *testing.T) {
	if productMinBuild(w11) != 26100 {
		t.Errorf("24H2: %d", productMinBuild(w11))
	}
	if productMinBuild(w11+",Windows 10 Client, version 1903 and later, Servicing Drivers") != 18362 {
		t.Error("минимум среди групп")
	}
	if productMinBuild("Windows 10, Vibranium and later, Servicing Drivers") != 18362 {
		t.Error("Vibranium")
	}
	if productMinBuild("Windows 10 and later GDR-DU") != 10240 || productMinBuild("что-то") != 0 {
		t.Error("общие и неизвестные")
	}
	type c struct {
		p     string
		build int
		want  bool
	}
	for _, x := range []c{
		{w11, 26100, true}, {w11, 22631, false}, // 24H2 and later не подходит к 23H2
		{"Windows 11 Client, version 22H2 and later", 26100, true},
		{w10, 26100, false}, {w10, 17763, true}, // 1809 без «and later»: только Windows 10
		{w10, 22631, false},
		{"Windows 10 Client, version 1809 and later", 26100, true},
		{"Windows 10 and later GDR-DU", 19045, true},
		{"Windows Server 2022", 26100, true}, // нераспознанное — считаем подходящим
		{w11, 0, true},                       // сборка неизвестна
	} {
		if got := compatibleWith(x.p, x.build); got != x.want {
			t.Errorf("compatibleWith(%q,%d)=%v, ожидалось %v", x.p, x.build, got, x.want)
		}
	}
}

func TestVendorMatches(t *testing.T) {
	cases := []struct {
		tv    string
		known []string
		want  bool
	}{
		{"Intel", []string{"Intel(R) Corporation"}, true},
		{"Realtek Semiconductor Corp.", []string{"", "Realtek"}, true},
		{"Advanced Micro Devices, Inc.", []string{"AMD"}, true},
		{"Qualcomm Atheros", []string{"Intel"}, false},
		{"Dell", nil, true}, {"Dell", []string{"", " "}, true}, // об устройстве ничего не известно
		{"", []string{"Intel"}, true},
		{"NVIDIA", []string{"NVIDIA Corporation"}, true},
	}
	for _, c := range cases {
		if got := vendorMatches(c.tv, c.known...); got != c.want {
			t.Errorf("vendorMatches(%q,%v)=%v", c.tv, c.known, got)
		}
	}
	if titleVendor("Intel - System - 2400.1.2") != "Intel" || titleVendor("нет") != "" {
		t.Error("titleVendor")
	}
}

func TestCatalogPick(t *testing.T) {
	mk := func(n int, title, prod, date, ver string) catEntry {
		return catEntry{GUID: catGUID(n), Title: title, Products: prod, Date: date, Version: ver}
	}
	es := []catEntry{
		mk(1, "Intel - Net - 22.0.0.1", w11, "2023-05-01", "22.0.0.1"),
		mk(2, "Intel - Net - 23.20.0.4", w11, "2024-03-05", "23.20.0.4"),
		mk(3, "Intel - Net - 23.20.0.4", "Windows 10 Client, version 1903 and later", "2024-03-05", "23.20.0.4"), // дубль по другой версии Windows
		mk(4, "Intel - Net - 24.0.0.1", w10, "2024-05-01", "24.0.0.1"),                                           // новее, но не для этой Windows
		mk(5, "Qualcomm - Net - 99.0.0.1", w11, "2024-06-01", "99.0.0.1"),                                        // чужой производитель
	}
	best, ok := catalogPick(es, 26100, "22.0.0.1", "2023-05-01", "Intel")
	if !ok || best.GUID != catGUID(2) {
		t.Fatalf("выбор: %+v %v", best, ok)
	}
	// установлена уже эта версия → обновления нет
	if _, ok := catalogPick(es, 26100, "23.20.0.4", "2024-01-01", "Intel"); ok {
		t.Error("той же версии быть не должно")
	}
	// установлена новее — тоже нет
	if _, ok := catalogPick(es, 26100, "30.0", "", "Intel"); ok {
		t.Error("установленная новее каталога")
	}
	// версия новее, но выпущена раньше установленной — не обновление
	if _, ok := catalogPick(es, 26100, "23.0.0.1", "2024-04-01", "Intel"); ok {
		t.Error("защита по дате")
	}
	// нет драйвера вообще: берём лучший подходящий (производитель неизвестен → считается совпавшим → побеждает самая новая версия)
	if b, ok := catalogPick(es, 26100, "", ""); !ok || b.GUID != catGUID(5) {
		t.Errorf("без сведений о производителе: %+v %v", b, ok)
	}
	// чужой производитель — единственный вариант: берём (поиск шёл по точному ID оборудования)
	if b, ok := catalogPick(es[4:], 26100, "", "", "Intel"); !ok || b.GUID != catGUID(5) {
		t.Errorf("единственный вариант: %+v %v", b, ok)
	}
	// ничего не подходит
	if _, ok := catalogPick(es[3:4], 26100, "", ""); ok {
		t.Error("несовместимая строка не должна выбираться")
	}
	if _, ok := catalogPick(nil, 26100, "", ""); ok {
		t.Error("пусто")
	}
	// версия не определяется → нельзя утверждать, что это обновление
	if _, ok := catalogPick([]catEntry{mk(9, "Intel - Net", w11, "2024-01-01", "n/a")}, 26100, "1.0", ""); ok {
		t.Error("без версии")
	}
}

func TestCatShortID(t *testing.T) {
	cases := map[string]string{
		`PCI\VEN_8086&DEV_A0F0&SUBSYS_00748086&REV_20`:      `PCI\VEN_8086&DEV_A0F0`,
		`PCI\VEN_8086&DEV_9999&CC_0C0330`:                   `PCI\VEN_8086&DEV_9999`,
		`USB\VID_0BDA&PID_8153&REV_3000`:                    `USB\VID_0BDA&PID_8153`,
		`USB\VID_046D&PID_C52B&MI_00`:                       `USB\VID_046D&PID_C52B`,
		`HDAUDIO\FUNC_01&VEN_10EC&DEV_0256&SUBSYS_1028097D`: `HDAUDIO\FUNC_01&VEN_10EC&DEV_0256`,
		`ACPI\INT3400`:     `ACPI\INT3400`,
		`USB\ROOT_HUB30`:   "",
		`ACPI\PNP0A08`:     "",
		`HID\VID_1`:        "",
		`ROOT\SYSTEM\0000`: "",
		"мусор":            "",
	}
	for in, want := range cases {
		if got := catShortID(in); got != want {
			t.Errorf("catShortID(%q)=%q, ожидалось %q", in, got, want)
		}
	}
	ids := deviceShortIDs(Driver{HWIDs: []string{`PCI\VEN_8086&DEV_1&SUBSYS_2`, `PCI\VEN_8086&DEV_1&REV_3`, `PCI\VEN_8086&DEV_2`, `PCI\VEN_8086&DEV_3`}})
	if len(ids) != 2 || ids[0] != `PCI\VEN_8086&DEV_1` || ids[1] != `PCI\VEN_8086&DEV_2` {
		t.Errorf("deviceShortIDs: %v", ids)
	}
}

func TestParseDownloadDialog(t *testing.T) {
	page := `<script>downloadInformation[0] = new Object();
downloadInformation[0].files[0] = new Object();
downloadInformation[0].files[0].url = 'https://catalog.sf.dl.delivery.mp.microsoft.com/filestreamingservice/files/readme.txt';
downloadInformation[0].files[1] = new Object();
downloadInformation[0].files[1].url = 'https://catalog.sf.dl.delivery.mp.microsoft.com/filestreamingservice/files/abc-def.cab';
downloadInformation[0].files[1].sha256 = 'q1w2e3==';
downloadInformation[0].files[0].sha256 = 'ZZZ=';</script>`
	l, s, err := parseDownloadDialog(page)
	if err != nil || !strings.HasSuffix(l, "abc-def.cab") || s != "q1w2e3==" {
		t.Errorf("диалог: %q %q %v", l, s, err)
	}
	if _, _, err := parseDownloadDialog("<html>ошибка</html>"); err == nil {
		t.Error("без ссылки должна быть ошибка")
	}
	// без .cab берётся первый файл
	if l, _, _ := parseDownloadDialog(`x.files[0].url = 'https://a.microsoft.com/p.exe';`); !strings.HasSuffix(l, "p.exe") {
		t.Errorf("первый файл: %q", l)
	}
}

func TestCatHostOK(t *testing.T) {
	if catalogBase != defaultCatalogBase {
		t.Skip("catalogBase подменён другим тестом")
	}
	ok := []string{"https://catalog.sf.dl.delivery.mp.microsoft.com/f/a.cab", "https://download.windowsupdate.com/c/a.cab"}
	bad := []string{"http://download.windowsupdate.com/a.cab", "https://evil.example.com/a.cab", "https://microsoft.com.evil.net/a.cab", "ftp://x.microsoft.com/a"}
	for _, u := range ok {
		if !catHostOK(u) {
			t.Errorf("должно быть разрешено: %s", u)
		}
	}
	for _, u := range bad {
		if catHostOK(u) {
			t.Errorf("должно быть запрещено: %s", u)
		}
	}
}

// ------------------------------------------------------------ сервер-имитация ---
type fakeCatalog struct {
	*httptest.Server
	mu      sync.Mutex
	queries []string
	cab     []byte
	sha     string // подменяется для проверки SHA
	failAll bool
}

func newFakeCatalog(t *testing.T) *fakeCatalog {
	f := &fakeCatalog{cab: []byte("CAB-DATA-1234567890")}
	sum := sha256.Sum256(f.cab)
	f.sha = base64.StdEncoding.EncodeToString(sum[:])
	mux := http.NewServeMux()
	mux.HandleFunc("/Search.aspx", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		f.mu.Lock()
		f.queries = append(f.queries, q)
		fail := f.failAll
		f.mu.Unlock()
		if fail {
			http.Error(w, "boom", 500)
			return
		}
		var rows string
		switch {
		case strings.Contains(q, `PCI\VEN_8086&DEV_A0F0`): // Wi-Fi AX201 (установлена 22.0.0.1)
			rows = catRow(1, "Intel - Net - 23.20.0.4", w11, "Drivers (Networking)", "3/5/2024", "23.20.0.4", 5456789) +
				catRow(2, "Intel - Net - 23.20.0.4", "Windows 10 Client, version 1903 and later, Servicing Drivers", "Drivers (Networking)", "3/5/2024", "23.20.0.4", 5456789) +
				catRow(3, "Intel - Net - 24.0.0.1", w10, "Drivers (Networking)", "5/1/2024", "24.0.0.1", 1) +
				catRow(4, "Qualcomm Atheros - Net - 99.0.0.1", w11, "Drivers (Networking)", "6/1/2024", "99.0.0.1", 1) +
				catRow(5, "Intel - Net - 21.0.0.1", w11, "Drivers (Networking)", "1/1/2022", "n/a", 1)
		case strings.Contains(q, `USB\VID_0BDA&PID_8153`): // устройство без драйвера
			rows = catRow(6, "Realtek - Net - 10.50.1.1", w11, "Drivers (Networking)", "7/9/2024", "10.50.1.1", 900000)
		case strings.Contains(q, `PCI\VEN_10DE&DEV_2503`): // NVIDIA: у Центра обновления уже есть обновление — каталог не нужен
			rows = catRow(7, "NVIDIA - Display - 99.0.0.1", w11, "Drivers (Display)", "7/9/2024", "99.0.0.1", 1)
		}
		fmt.Fprint(w, "<html><table>"+rows+"</table></html>")
	})
	mux.HandleFunc("/DownloadDialog.aspx", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if !strings.Contains(r.Form.Get("updateIDs"), catGUID(1)) {
			http.Error(w, "нет", 404)
			return
		}
		f.mu.Lock()
		sha := f.sha
		f.mu.Unlock()
		fmt.Fprintf(w, "downloadInformation[0].files[0].url = '%s/files/pkg.cab'; downloadInformation[0].files[0].sha256 = '%s';", f.URL, sha)
	})
	mux.HandleFunc("/files/pkg.cab", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "pkg.cab", time.Time{}, bytes.NewReader(f.cab))
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	old, oldB := catalogBase, catBackoff
	catalogBase, catBackoff = f.URL, 5*time.Millisecond
	t.Cleanup(func() { catalogBase, catBackoff = old, oldB })
	return f
}

func (f *fakeCatalog) asked(sub string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range f.queries {
		if strings.Contains(q, sub) {
			return true
		}
	}
	return false
}

func TestScanDriversWithCatalog(t *testing.T) {
	installFakes(t)
	wuError.Store(false)
	f := newFakeCatalog(t)
	var logs []string
	items, ok := scanDrivers(func(s string) { logs = append(logs, s) }, true, time.Second, NewDiag(), newCatalogClient())
	if !ok {
		t.Fatal("Центр обновления должен быть доступен")
	}
	by := map[string]Driver{}
	for _, d := range items {
		by[d.Name] = d
	}
	wifi := by["Intel(R) Wi-Fi 6 AX201"]
	if wifi.Status != "update" || wifi.Source != "catalog" || wifi.Available != "23.20.0.4" || wifi.UID != catGUID(1) || wifi.AvailDate != "2024-03-05" || wifi.Version != "22.0.0.1" {
		t.Errorf("Wi-Fi из каталога: %+v", wifi)
	}
	usb := by["Unknown USB Device (Device Descriptor Request Failed)"]
	if !usb.Missing || usb.Status != "update" || usb.Source != "catalog" || usb.Available != "10.50.1.1" || usb.UID != catGUID(6) || usb.Problem != 43 {
		t.Errorf("устройство без драйвера → драйвер из каталога: %+v", usb)
	}
	if cam := by["Камера без драйвера"]; cam.Status != "missing" || cam.Source != "" {
		t.Errorf("камера не найдена нигде: %+v", cam)
	}
	nv := by["NVIDIA GeForce RTX 3060"]
	if nv.Source != "" || nv.UID != g1 || nv.Available != "31.0.15.5123" {
		t.Errorf("запись Центра обновления не должна заменяться каталогом: %+v", nv)
	}
	if f.asked(`VEN_10DE`) || f.asked(`DEV_A0E0`) || f.asked(`DEV_9999`) {
		t.Errorf("каталог не должен спрашиваться про устройства, для которых Центр обновления уже предложил драйвер: %v", f.queries)
	}
	if f.asked("ROOT_HUB") || f.asked("HID") {
		t.Errorf("служебные устройства не ищутся: %v", f.queries)
	}
	n := 0
	for _, d := range items {
		if d.Name == "Intel(R) Wi-Fi 6 AX201" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("устройство не должно дублироваться: %d", n)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "Каталог Майкрософт: проверено устройств") {
		t.Errorf("нет строки о каталоге в журнале: %v", logs)
	}
	// каталог выключен → ни одного запроса, записи без Source
	f.mu.Lock()
	f.queries = nil
	f.mu.Unlock()
	items, _ = scanDrivers(func(string) {}, true, time.Second, NewDiag(), nil)
	for _, d := range items {
		if d.Source == "catalog" {
			t.Errorf("каталог выключен, но найдено: %+v", d)
		}
	}
	if len(f.queries) != 0 {
		t.Errorf("запросы при выключенном каталоге: %v", f.queries)
	}
}

func TestScanDriversCatalogDown(t *testing.T) {
	installFakes(t)
	wuError.Store(false)
	f := newFakeCatalog(t)
	f.failAll = true
	var logs []string
	items, ok := scanDrivers(func(s string) { logs = append(logs, s) }, true, time.Second, NewDiag(), newCatalogClient())
	if !ok || len(items) == 0 {
		t.Fatal("при недоступном каталоге сканирование должно продолжаться")
	}
	lg := strings.Join(logs, "\n")
	if !strings.Contains(lg, "Каталог Майкрософт:") || !strings.Contains(lg, "ошибок запросов") {
		t.Errorf("ошибка каталога должна быть видна: %v", logs)
	}
	for _, d := range items {
		if d.Source == "catalog" {
			t.Error("при сбое каталога обновлений из него быть не должно")
		}
	}
}

func TestCatalogCacheAndCancel(t *testing.T) {
	f := newFakeCatalog(t)
	c := newCatalogClient()
	for i := 0; i < 3; i++ {
		if _, err := c.search(context.Background(), `PCI\VEN_8086&DEV_A0F0`); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.queries) != 1 {
		t.Errorf("повторные запросы должны браться из кэша: %d", len(f.queries))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.failAll = true
	if _, err := newCatalogClient().search(ctx, `PCI\VEN_1&DEV_2`); err == nil {
		t.Error("отменённый контекст должен давать ошибку")
	}
}

// ----------------------------------------------------------- установка из каталога ---
func stubCatalogCmds(t *testing.T, pnpExit int, verify string) {
	oe, op, ov := expandCmd, pnputilAddCmd, verifyDriverCmd
	t.Cleanup(func() { expandCmd, pnputilAddCmd, verifyDriverCmd = oe, op, ov })
	expandCmd = func(cab, out string) []string {
		return []string{"sh", "-c", `test -s "$1" && mkdir -p "$2" && printf x > "$2/a.inf"`, "sh", cab, out}
	}
	pnputilAddCmd = func(dir string) []string {
		return []string{"sh", "-c", fmt.Sprintf(`test -f "$1/a.inf" && echo 'Driver package added' && exit %d`, pnpExit), "sh", dir}
	}
	verifyDriverCmd = func(id string) []string { return []string{"sh", "-c", "echo 'VERSION:" + verify + "'"} }
}

func TestInstallFromCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("заглушки используют sh")
	}
	f := newFakeCatalog(t)
	a := &App{dir: t.TempDir()}
	d := Driver{Name: "Wi-Fi", UID: catGUID(1), DeviceID: `PCI\VEN_8086&DEV_A0F0\3&2`, Available: "23.20.0.4", Title: "Intel - Net - 23.20.0.4", Source: "catalog"}
	run := func() (catInstall, string) {
		var lg []string
		r := a.installFromCatalog(context.Background(), d, 10*time.Second, func(s string) { lg = append(lg, s) })
		return r, strings.Join(lg, "\n")
	}

	stubCatalogCmds(t, 0, "23.20.0.4")
	r, lg := run()
	if !r.OK || r.Reboot || !strings.Contains(lg, "SHA-256 совпала") || !strings.Contains(lg, "теперь драйвер версии 23.20.0.4") {
		t.Errorf("успех: %+v\n%s", r, lg)
	}
	if _, err := os.Stat(filepath.Join(a.dir, "downloads")); err == nil {
		ents, _ := os.ReadDir(filepath.Join(a.dir, "downloads"))
		if len(ents) != 0 {
			t.Errorf("временные файлы должны удаляться: %v", ents)
		}
	}

	if ok, rb := pnputilResult(3010); !ok || !rb {
		t.Error("3010 = успех с перезагрузкой")
	}
	if ok, rb := pnputilResult(0); !ok || rb {
		t.Error("0 = успех")
	}
	if ok, _ := pnputilResult(259); ok {
		t.Error("прочие коды — ошибка")
	}

	stubCatalogCmds(t, 0, "22.0.0.1") // Windows оставила старый драйвер
	if r, lg := run(); r.OK || !strings.Contains(lg, "осталось на версии 22.0.0.1") {
		t.Errorf("оставлен старый драйвер: %+v\n%s", r, lg)
	}

	stubCatalogCmds(t, 1, "") // pnputil отказал
	if r, lg := run(); r.OK || !strings.Contains(lg, "pnputil не смог") {
		t.Errorf("отказ pnputil: %+v\n%s", r, lg)
	}

	stubCatalogCmds(t, 0, "") // версию проверить не удалось → ориентируемся на pnputil
	if r, lg := run(); !r.OK || !strings.Contains(lg, "проверить не удалось") {
		t.Errorf("без проверки версии: %+v\n%s", r, lg)
	}

	stubCatalogCmds(t, 0, "23.20.0.4")
	f.mu.Lock()
	f.sha = base64.StdEncoding.EncodeToString(make([]byte, 32)) // неверная сумма
	f.mu.Unlock()
	old := dlBackoff
	dlBackoff = time.Millisecond
	defer func() { dlBackoff = old }()
	if r, lg := run(); r.OK || !strings.Contains(lg, "SHA-256") {
		t.Errorf("неверная SHA-256: %+v\n%s", r, lg)
	}

	d.UID = catGUID(99) // каталог не знает такого обновления
	if r, lg := run(); r.OK || !strings.Contains(lg, "не удалось получить ссылку") {
		t.Errorf("нет ссылки: %+v\n%s", r, lg)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.UID = catGUID(1)
	if r := a.installFromCatalog(ctx, d, time.Second, func(string) {}); r.OK || !r.Cancelled {
		t.Errorf("отмена: %+v", r)
	}
}

func TestInstallFromCatalogRejectsForeignHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	f := newFakeCatalog(t)
	// сервер отдаёт ссылку на чужой сайт, а «боевой» каталог требует *.microsoft.com
	old := catalogBase
	catalogBase = defaultCatalogBase
	defer func() { catalogBase = old }()
	if catHostOK(f.URL + "/files/pkg.cab") {
		t.Error("http://127.0.0.1 не должен проходить проверку для боевого каталога")
	}
}

func TestDemoCatalogInstall(t *testing.T) {
	a := demoApp(t) // enableDemo поднимает локальный «каталог»
	d, ok := func() (Driver, bool) {
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, x := range a.drivers {
			if x.Source == "catalog" {
				return x, true
			}
		}
		return Driver{}, false
	}()
	if !ok {
		t.Fatal("в демо должен быть драйвер из каталога")
	}
	a.set.Drivers.RestorePoint, a.set.Drivers.Backup = false, false
	if err := a.startDriverJobs([]DrvJob{{Item: d, Action: "update"}}); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, a, 30*time.Second)
	h := a.set.History[len(a.set.History)-1]
	lg := strings.Join(h.Log, "\n")
	if !h.OK || h.Source != "Каталог Майкрософт" || !strings.Contains(lg, "Скачиваю драйвер") || !strings.Contains(lg, "SHA-256 совпала") || !strings.Contains(lg, "pnputil") {
		t.Errorf("установка из демо-каталога: ok=%v src=%q\n%s", h.OK, h.Source, lg)
	}
}
