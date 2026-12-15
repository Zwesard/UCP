package main

import (
	"context"
	"fmt"
	"net/http"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Установка драйвера из Каталога Майкрософт:
// ссылка → скачивание CAB (SHA-256) → expand.exe → pnputil /add-driver … /install → проверка версии → очистка.

const defaultCatalogBase = "https://www.catalog.update.microsoft.com"

var (
	reDLURL = regexp.MustCompile(`(?i)\.files\[(\d+)\]\.url\s*=\s*['"]([^'"]+)['"]`)
	reDLSHA = regexp.MustCompile(`(?i)\.files\[(\d+)\]\.sha256\s*=\s*['"]([^'"]+)['"]`)
)

// Команды вынесены в переменные: тесты и демо-режим подменяют их.
var (
	expandCmd = func(cab, out string) []string {
		return []string{"expand.exe", "-F:*", cab, out}
	}
	pnputilAddCmd = func(dir string) []string {
		return []string{"pnputil", "/add-driver", filepath.Join(dir, "*.inf"), "/subdirs", "/install"}
	}
	verifyDriverCmd = func(deviceID string) []string {
		return psCmd(`$id='` + deviceID + `'; $d = Get-CimInstance Win32_PnPSignedDriver | Where-Object { $_.DeviceID -eq $id } | Select-Object -First 1; ` +
			`if ($d) { 'VERSION:' + $d.DriverVersion } else { 'VERSION:' }`)
	}
)

func catHostOK(raw string) bool {
	u, err := neturl.Parse(raw)
	if err != nil {
		return false
	}
	if catalogBase != defaultCatalogBase { // тесты и демо: локальный «каталог»
		return u.Scheme == "http" || u.Scheme == "https"
	}
	h := strings.ToLower(u.Hostname())
	return u.Scheme == "https" && (strings.HasSuffix(h, ".microsoft.com") || strings.HasSuffix(h, ".windowsupdate.com") || strings.HasSuffix(h, ".delivery.mp.microsoft.com"))
}

// downloadInfo спрашивает у каталога ссылку на CAB-файл обновления и его SHA-256 (base64).
func (c *catalogClient) downloadInfo(ctx context.Context, guid string) (link, sha string, err error) {
	body := `[{"size":0,"languages":"","uidInfo":"` + guid + `","updateID":"` + guid + `"}]`
	form := neturl.Values{"updateIDs": {body}}
	req, err := http.NewRequestWithContext(ctx, "POST", catalogBase+"/DownloadDialog.aspx", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) UpdateChecker/"+Version)
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 32*1024)
	for sb.Len() < 4<<20 {
		n, e := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if e != nil {
			break
		}
	}
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("каталог ответил: %s", resp.Status)
	}
	return parseDownloadDialog(sb.String())
}

// parseDownloadDialog достаёт из ответа DownloadDialog ссылку на .cab и SHA-256.
func parseDownloadDialog(page string) (link, sha string, err error) {
	urls := map[string]string{}
	var order []string
	for _, m := range reDLURL.FindAllStringSubmatch(page, -1) {
		urls[m[1]] = m[2]
		order = append(order, m[1])
	}
	if len(order) == 0 {
		return "", "", fmt.Errorf("в ответе каталога нет ссылки на файл")
	}
	pick := order[0]
	for _, k := range order {
		if strings.HasSuffix(strings.ToLower(path.Base(urls[k])), ".cab") {
			pick = k
			break
		}
	}
	for _, m := range reDLSHA.FindAllStringSubmatch(page, -1) {
		if m[1] == pick {
			sha = m[2]
		}
	}
	return urls[pick], sha, nil
}

// pnputilResult: коды 0 — успех, 3010 — успех, нужна перезагрузка.
func pnputilResult(code int) (ok, reboot bool) {
	return code == 0 || code == 3010, code == 3010
}

type catInstall struct{ OK, Reboot, Cancelled bool }

// installFromCatalog скачивает и ставит драйвер из каталога. Все шаги пишет в журнал jl.
func (a *App) installFromCatalog(ctx context.Context, d Driver, idle time.Duration, jl func(string)) catInstall {
	cl := newCatalogClient()
	jl("   ↪ Источник: Каталог Майкрософт (" + orQ(d.Title) + ")")
	link, sha, err := cl.downloadInfo(ctx, d.UID)
	if err != nil {
		jl("   ⚠ не удалось получить ссылку на драйвер: " + err.Error())
		return catInstall{Cancelled: ctx.Err() != nil}
	}
	if !catHostOK(link) {
		jl("   ⚠ ссылка ведёт на неожиданный сайт, загрузка отменена: " + trunc(link, 120))
		return catInstall{}
	}
	dir := filepath.Join(a.dir, "downloads", "catalog_"+dlSafeName(trunc(d.UID, 8)+"_"+d.Available))
	defer os.RemoveAll(dir)
	cab := filepath.Join(dir, dlSafeName(path.Base(strings.SplitN(link, "?", 2)[0])))
	if filepath.Ext(cab) == "" {
		cab += ".cab"
	}
	jl("   ⤓ Скачиваю драйвер…")
	if err := httpDownload(ctx, link, cab, sha, idle, jl); err != nil {
		if ctx.Err() != nil {
			return catInstall{Cancelled: true}
		}
		jl("   ⚠ не удалось скачать драйвер: " + err.Error())
		return catInstall{}
	}
	out := filepath.Join(dir, "x")
	_ = os.MkdirAll(out, 0o755)
	run := func(cmd []string, hard time.Duration) RunResult {
		return streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, HardLimit: hard})
	}
	jl("   ↪ Распаковываю пакет (expand)…")
	if r := run(expandCmd(cab, out), 5*time.Minute); !r.OK() {
		if r.Cancelled {
			return catInstall{Cancelled: true}
		}
		jl(fmt.Sprintf("   ⚠ не удалось распаковать пакет (код %d)", r.Code))
		return catInstall{}
	}
	jl("   ↪ Устанавливаю драйвер (pnputil /add-driver /install)…")
	r := run(pnputilAddCmd(out), 10*time.Minute)
	if r.Cancelled {
		return catInstall{Cancelled: true}
	}
	pok, reboot := pnputilResult(r.Code)
	if r.Err != nil || r.Idle || !pok {
		jl(fmt.Sprintf("   ⚠ pnputil не смог установить драйвер (код %d) — подробности выше", r.Code))
		return catInstall{}
	}
	if d.DeviceID != "" && reDevID.MatchString(d.DeviceID) && !strings.ContainsAny(d.DeviceID, "'") {
		var lines []string
		vr := streamCmd(ctx, verifyDriverCmd(d.DeviceID), func(s string) { lines = append(lines, s) }, RunOpts{IdleLimit: idle, HardLimit: 2 * time.Minute})
		if vr.Cancelled {
			return catInstall{Cancelled: true}
		}
		got := ""
		for _, l := range lines {
			if i := strings.Index(l, "VERSION:"); i >= 0 {
				got = strings.TrimSpace(l[i+len("VERSION:"):])
			}
		}
		switch {
		case got != "" && d.Available != "" && len(parseVer(d.Available)) > 0 && cmpVer(got, d.Available) < 0:
			jl(fmt.Sprintf("   ⚠ Драйвер добавлен в хранилище, но устройство осталось на версии %s: Windows считает установленный драйвер более подходящим.", got))
			return catInstall{Reboot: reboot}
		case got != "":
			jl("   ✔ Проверка: у устройства теперь драйвер версии " + got)
		default:
			jl("   ℹ Версию после установки проверить не удалось — pnputil завершился успешно.")
		}
	}
	return catInstall{OK: true, Reboot: reboot}
}
