package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Обходные пути, когда установщик программы отказывается работать (например MSI 1603 у MobaXterm):
//  1. разбор вывода winget и журнала установщика → понятная причина в журнале;
//  2. при коде 1618 («идёт другая установка») — подождать и повторить;
//  3. скачать установщик самим (winget download → прямая ссылка из winget show, с докачкой и SHA-256)
//     и поставить: MSI через msiexec; exe не запускаем (неизвестные ключи тихой установки);
//  4. при неудаче оставить папку с установщиком и показать путь («Открыть папку с установщиком»).

var (
	reInstLog  = regexp.MustCompile(`(?i)(?:Журнал установщика доступен по адресу|Installer log is available at)\s*:\s*(.+?)\s*$`)
	reInstCode = regexp.MustCompile(`(?i)(?:Сбой установки с кодом выхода|Installer failed with exit code)\s*:\s*(\d+)`)
	reShowURL  = regexp.MustCompile(`(?im)^\s*(?:Installer Url|URL-адрес установщика|Ссылка на установщик|URL установщика)\s*:\s*(https?://\S+)`)
	reShowAny  = regexp.MustCompile(`(?i)https?://[^\s"'<>]+\.(?:msi|exe|zip|msix|msixbundle|appx)(?:\?[^\s"'<>]*)?`)
	reShowSHA  = regexp.MustCompile(`(?im)^\s*(?:Installer SHA256|SHA256 установщика|SHA-256 установщика|Хэш SHA256 установщика)\s*:\s*([0-9a-fA-F]{64})`)
	reLogErr   = regexp.MustCompile(`(?i)(return value 3|error \d{4}|ошибка|fatal error|returned actual error|installation failed|установка не удалась|product: .+ -- |launchconditions)`)
	reSafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// busyWait — пауза перед повтором при коде 1618 (в тестах уменьшается).
var busyWait = 30 * time.Second

// showFn возвращает вывод `winget show` (подменяется в тестах).
var showFn = func(it Program) string {
	if demoMode {
		return ""
	}
	return runText(NewDiag(), []string{"winget", "show", "--id", it.ID, "--exact",
		"--accept-source-agreements", "--disable-interactivity"}, 90*time.Second, "show")
}

// parseInstallerOutput достаёт из вывода winget путь к журналу установщика и код выхода установщика.
// Берётся последнее упоминание: в списке могут быть строки от нескольких попыток.
func parseInstallerOutput(lines []string) (logPath string, code int) {
	for i := len(lines) - 1; i >= 0; i-- {
		if logPath == "" {
			if m := reInstLog.FindStringSubmatch(lines[i]); m != nil {
				logPath = strings.Trim(strings.TrimSpace(m[1]), `"`)
			}
		}
		if code == 0 {
			if m := reInstCode.FindStringSubmatch(lines[i]); m != nil {
				code, _ = strconv.Atoi(m[1])
			}
		}
		if logPath != "" && code != 0 {
			break
		}
	}
	return
}

// installerCodeHint — расшифровка кодов выхода установщика (чаще всего MSI).
func installerCodeHint(n int) string {
	switch n {
	case 1603:
		return "фатальная ошибка при установке; чаще всего программа запущена или её файлы заняты, не хватает прав либо остался «хвост» прошлой установки"
	case 1618:
		return "уже идёт другая установка Windows — дождитесь её окончания"
	case 1638:
		return "уже установлена другая версия этого продукта"
	case 1625:
		return "установка запрещена политикой системы"
	case 1602:
		return "установка отменена"
	case 1605, 1612:
		return "источник установки недоступен или повреждён"
	case 1641, 3010:
		return "установка прошла, но нужна перезагрузка"
	case 5:
		return "отказано в доступе: запустите программу от администратора"
	}
	return "подробности — в журнале установщика"
}

// decodeLog разбирает текст журнала: UTF-16LE/BE с BOM, UTF-8 (с BOM или без), иначе как есть.
func decodeLog(b []byte) string {
	switch {
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u))
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i+1])|uint16(b[i])<<8)
		}
		return string(utf16.Decode(u))
	case len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF:
		b = b[3:]
	}
	return strings.ToValidUTF8(string(b), "\ufffd")
}

// diagnoseInstallerLog выписывает до 8 последних строк с ошибками из журнала установщика.
func diagnoseInstallerLog(p string) []string {
	if p == "" {
		return nil
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() || st.Size() > 64<<20 {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var hits []string
	seen := map[string]bool{}
	for _, l := range strings.FieldsFunc(decodeLog(b), func(r rune) bool { return r == '\n' || r == '\r' }) {
		l = strings.TrimSpace(l)
		if l == "" || !reLogErr.MatchString(l) || seen[l] {
			continue
		}
		seen[l] = true
		hits = append(hits, trunc(l, 200))
	}
	if len(hits) > 8 {
		hits = hits[len(hits)-8:]
	}
	for _, h := range hits {
		if strings.Contains(strings.ToLower(h), "launchconditions") {
			// MSI отказался стартовать из-за своего начального условия: причину он пишет строкой «Product: … -- …»
			hits = append(hits, "не выполнено условие запуска установщика (LaunchConditions): причина — в строке «Product: … -- …» выше или в полном журнале")
			break
		}
	}
	return hits
}

// parseShow достаёт из вывода `winget show` ссылку на установщик и его SHA-256 (если есть).
func parseShow(text string) (link, sha string) {
	if m := reShowURL.FindStringSubmatch(text); m != nil {
		link = m[1]
	} else if m := reShowAny.FindString(text); m != "" {
		link = m
	}
	if m := reShowSHA.FindStringSubmatch(text); m != nil {
		sha = m[1]
	}
	return
}

func dlSafeName(s string) string {
	s = strings.Trim(reSafeName.ReplaceAllString(s, "_"), "_.")
	if s == "" {
		return "pkg"
	}
	return trunc(s, 80)
}

func nameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "installer.bin"
	}
	n := dlSafeName(path.Base(u.Path))
	if filepath.Ext(n) == "" {
		n += ".bin"
	}
	return n
}

// findInstaller ищет в папке скачанный установщик: msi → zip → exe → остальное.
func findInstaller(dir string) string {
	rank := map[string]int{".msi": 0, ".zip": 1, ".exe": 2, ".msix": 3, ".msixbundle": 3, ".appx": 3}
	type cand struct {
		p    string
		r    int
		size int64
	}
	var cs []cand
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if r, ok := rank[strings.ToLower(filepath.Ext(p))]; ok {
			cs = append(cs, cand{p, r, info.Size()})
		}
		return nil
	})
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].r != cs[j].r {
			return cs[i].r < cs[j].r
		}
		return cs[i].size > cs[j].size
	})
	if len(cs) == 0 {
		return ""
	}
	return cs[0].p
}

// unzipTo распаковывает архив с защитой от выхода за пределы папки.
func unzipTo(src, dst string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !filepath.IsLocal(filepath.FromSlash(f.Name)) {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(f.Name))
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(target)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func msiexecCmd(msi, logPath string) []string {
	if demoMode {
		return demoMsiexec(msi, logPath)
	}
	return []string{"msiexec", "/i", msi, "/qn", "/norestart", "/l*v", logPath}
}

func (a *App) downloadCmd(it Program, dir string) []string {
	if demoMode {
		return demoDownloadCmd(it, dir)
	}
	return []string{"winget", "download", "--id", it.ID, "--exact", "--download-directory", dir,
		"--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity"}
}

// installDownloaded ставит скачанный файл. Возвращает OK; при неудаче причина уже записана в журнал.
func installDownloaded(ctx context.Context, file, dir string, run func([]string) RunResult, jl func(string)) outcome {
	ext := strings.ToLower(filepath.Ext(file))
	msi := file
	if ext == ".zip" {
		out := filepath.Join(dir, "_unzipped")
		jl("   ↪ Распаковываю архив " + filepath.Base(file) + "…")
		if err := unzipTo(file, out); err != nil {
			jl("   ⚠ не удалось распаковать архив: " + err.Error())
			return outcome{Reason: "msi_failed"}
		}
		msi = ""
		_ = filepath.Walk(out, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && strings.EqualFold(filepath.Ext(p), ".msi") && msi == "" {
				msi = p
			}
			return nil
		})
		if msi == "" {
			jl("   ℹ Внутри архива нет MSI-установщика — автоматически поставить не получится.")
			return outcome{Reason: "msi_failed"}
		}
	} else if ext != ".msi" {
		jl("   ℹ Скачан установщик «" + filepath.Base(file) + "» (не MSI): автоматически не запускаю — ключи тихой установки неизвестны. Запустите его вручную.")
		return outcome{Reason: "msi_failed"}
	}
	logPath := filepath.Join(dir, "msiexec.log")
	jl("   ↪ Устанавливаю MSI напрямую: msiexec /i " + filepath.Base(msi) + " /qn")
	res := run(msiexecCmd(msi, logPath))
	switch {
	case res.Cancelled:
		jl("⏹ Остановлено пользователем")
		return outcome{Cancelled: true}
	case res.Idle:
		jl("   ⚠ msiexec завис и был остановлен")
		return outcome{Reason: "hang"}
	case res.Err != nil:
		jl("   ⚠ не удалось запустить msiexec: " + res.Err.Error())
		return outcome{Reason: "error"}
	case res.Code == 0:
		return outcome{OK: true}
	case res.Code == 3010 || res.Code == 1641:
		jl("   ℹ Установка прошла, нужна перезагрузка Windows.")
		return outcome{OK: true}
	}
	jl(fmt.Sprintf("   ⚠ msiexec вернул код %d: %s", res.Code, installerCodeHint(res.Code)))
	for _, l := range diagnoseInstallerLog(logPath) {
		jl("   ℹ журнал установщика: " + l)
	}
	return outcome{Reason: "msi_failed", InstCode: res.Code}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// bypassInstall — ручной обход: скачать установщик самим и поставить. Работает для winget-программ.
func (a *App) bypassInstall(ctx context.Context, it Program, first outcome, run func([]string) RunResult, idle time.Duration, jl func(string)) outcome {
	if it.Source != "winget" || it.ID == "" {
		return first
	}
	dir := filepath.Join(a.dir, "downloads", dlSafeName(it.ID+"_"+it.Available))
	jl("   ↪ Обходной путь: скачиваю установщик и запускаю его сам…")
	file := ""
	if first.Reason != "hang" { // при зависании загрузки winget повторять её тем же способом бессмысленно
		jl("   ↪ winget download…")
		res := run(a.downloadCmd(it, dir))
		if res.Cancelled {
			jl("⏹ Остановлено пользователем")
			return outcome{Cancelled: true}
		}
		if res.OK() {
			file = findInstaller(dir)
		}
		if file == "" {
			jl("   ⚠ winget download не дал установщика — беру ссылку из каталога winget.")
		}
	}
	if file == "" {
		link, sha := parseShow(showFn(it))
		if link == "" {
			jl("   ℹ Прямая ссылка на установщик в каталоге winget не найдена.")
			return keepFailure(first, dir, jl)
		}
		jl("   ↪ Скачиваю напрямую: " + link)
		dest := filepath.Join(dir, nameFromURL(link))
		if err := httpDownload(ctx, link, dest, sha, idle, jl); err != nil {
			if ctx.Err() != nil {
				jl("⏹ Остановлено пользователем")
				return outcome{Cancelled: true}
			}
			jl("   ⚠ не удалось скачать: " + err.Error())
			return keepFailure(first, dir, jl)
		}
		file = dest
	}
	o := installDownloaded(ctx, file, dir, run, jl)
	if o.Cancelled {
		return o
	}
	if o.OK {
		jl("   ✔ готово (обходной путь: установщик скачан и запущен напрямую)")
		_ = os.RemoveAll(dir)
		return o
	}
	if o.Reason == "" {
		o.Reason = first.Reason
	}
	if o.Code == "" {
		o.Code = first.Code
	}
	return keepFailure(o, dir, jl)
}

// keepFailure оставляет папку с установщиком (если в ней что-то есть) и запоминает путь.
func keepFailure(o outcome, dir string, jl func(string)) outcome {
	if ents, err := os.ReadDir(dir); err == nil && len(ents) > 0 {
		o.Path = dir
		jl("   📂 Установщик сохранён в папке: " + dir + " — можно запустить вручную (ПКМ → «Открыть папку с установщиком»).")
	} else {
		_ = os.Remove(dir)
	}
	return o
}
