package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	wgFlags = []string{"--accept-source-agreements", "--disable-interactivity"}
	wgPkg   = []string{"--accept-package-agreements", "--accept-source-agreements", "--disable-interactivity", "--silent"}
)

// Program — установленная программа и её статус обновления.
type Program struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Available string `json:"available"`
	Publisher string `json:"publisher"`
	ID        string `json:"id"`
	Source    string `json:"source"`
	Status    string `json:"status"` // update | ok | unknown
	Location  string `json:"location"`
	Alts      []Alt  `json:"alts,omitempty"` // другие менеджеры, где тоже найдена эта программа с обновлением
}

// Alt — запасной источник обновления той же программы.
type Alt struct {
	Source    string `json:"source"`
	ID        string `json:"id"`
	Available string `json:"available"`
}

func (p Program) Key() string { return norm(p.Name) }

type pkg struct{ Name, ID, Version, Available, Source string }

// ordTable — таблица с сохранением порядка (для детерминированного сопоставления по вхождению).
type ordTable struct {
	order []string
	m     map[string]pkg
}

func newTable(rows []pkg, sources map[string]bool) *ordTable {
	t := &ordTable{m: map[string]pkg{}}
	for _, r := range rows {
		if v, ok := sources[r.Source]; ok && !v {
			continue
		}
		k := norm(r.Name)
		if _, dup := t.m[k]; !dup {
			t.order = append(t.order, k)
		}
		t.m[k] = r
	}
	return t
}

func (t *ordTable) match(nm string) (pkg, bool) {
	if p, ok := t.m[nm]; ok {
		return p, true
	}
	if len([]rune(nm)) >= 4 {
		for _, k := range t.order {
			if len([]rune(k)) >= 4 && (strings.Contains(nm, k) || strings.Contains(k, nm)) {
				return t.m[k], true
			}
		}
	}
	return pkg{}, false
}

// ----------------------------------------------------- поиск менеджеров пакетов ---
var (
	findWinget = func() string { p, _ := exec.LookPath("winget"); return p }
	findChoco  = func() string {
		if p, err := exec.LookPath("choco"); err == nil {
			return p
		}
		root := os.Getenv("ChocolateyInstall")
		if root == "" {
			root = filepath.Join(envOr("ProgramData", `C:\ProgramData`), "chocolatey")
		}
		c := filepath.Join(root, "bin", "choco.exe")
		if _, err := os.Stat(c); err == nil {
			return c
		}
		return ""
	}
	findScoop = func() string {
		home, _ := os.UserHomeDir()
		for _, root := range []string{os.Getenv("SCOOP"), filepath.Join(home, "scoop")} {
			if root == "" {
				continue
			}
			for _, n := range []string{"scoop.cmd", "scoop.ps1"} {
				p := filepath.Join(root, "shims", n)
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
		p, _ := exec.LookPath("scoop")
		return p
	}
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func chocoCmd(args ...string) []string {
	p := findChoco()
	if p == "" {
		p = "choco"
	}
	return append([]string{p}, args...)
}

func scoopPrefix() string {
	p := findScoop()
	if p == "" || p == "scoop" {
		return "scoop"
	}
	return "& '" + p + "'"
}

func scoopPS(args string) []string { return psCmd(scoopPrefix() + " " + args) }

// --------------------------------------------------------------------- чтение ---
func wingetInstalled(d *Diag) []pkg {
	out := runText(d, append([]string{"winget", "list"}, wgFlags...), 240*time.Second, "winget list")
	valid := func(c []string) bool {
		if len(c) < 4 || c[1] == "" || strings.Contains(c[1], " ") || !hasDigit(c[2]) {
			return false
		}
		s := strings.ToLower(c[len(c)-1])
		return s == "winget" || s == "msstore"
	}
	var res []pkg
	for _, c := range tableRows(out, valid) {
		res = append(res, pkg{Name: c[0], ID: c[1], Version: strings.TrimLeft(c[2], "<> "), Source: strings.ToLower(c[len(c)-1])})
	}
	return res
}

func wingetOutdated(d *Diag) []pkg {
	out := runText(d, append([]string{"winget", "upgrade"}, wgFlags...), 240*time.Second, "winget upgrade")
	valid := func(c []string) bool {
		return len(c) >= 4 && c[1] != "" && !strings.Contains(c[1], " ") && c[2] != "" && hasDigit(c[3])
	}
	var res []pkg
	for _, c := range tableRows(out, valid) {
		src := "winget"
		if len(c) > 4 && c[4] != "" {
			src = strings.ToLower(c[4])
		}
		if strings.HasPrefix(src, "msstore") {
			src = "msstore"
		} else {
			src = "winget"
		}
		res = append(res, pkg{Name: c[0], ID: c[1], Version: strings.TrimLeft(c[2], "<> "), Available: strings.TrimLeft(c[3], "<> "), Source: src})
	}
	return res
}

func chocoInstalled(d *Diag) []pkg {
	var res []pkg
	for _, line := range reLineSplit.Split(runText(d, chocoCmd("list", "--local-only", "-r", "--no-color"), 240*time.Second, "choco list"), -1) {
		p := strings.Split(strings.TrimSpace(line), "|")
		if len(p) == 2 && hasDigit(p[1]) {
			res = append(res, pkg{Name: p[0], ID: p[0], Version: p[1], Source: "choco"})
		}
	}
	return res
}

func chocoOutdated(d *Diag) []pkg {
	var res []pkg
	for _, line := range reLineSplit.Split(runText(d, chocoCmd("outdated", "-r", "--no-color"), 240*time.Second, "choco outdated"), -1) {
		p := strings.Split(strings.TrimSpace(line), "|")
		if len(p) >= 3 && hasDigit(p[1]) && hasDigit(p[2]) {
			res = append(res, pkg{Name: p[0], ID: p[0], Version: p[1], Available: p[2], Source: "choco"})
		}
	}
	return res
}

func scoopInstalled(d *Diag) []pkg {
	valid := func(c []string) bool {
		return len(c) >= 2 && c[0] != "" && !strings.Contains(c[0], " ") && hasDigit(c[1])
	}
	var res []pkg
	for _, c := range tableRows(runText(d, scoopPS("list"), 240*time.Second, "scoop list"), valid) {
		res = append(res, pkg{Name: c[0], ID: c[0], Version: c[1], Source: "scoop"})
	}
	return res
}

func scoopOutdated(d *Diag) []pkg {
	valid := func(c []string) bool {
		return len(c) >= 3 && c[0] != "" && !strings.Contains(c[0], " ") && hasDigit(c[1]) && hasDigit(c[2])
	}
	var res []pkg
	for _, c := range tableRows(runText(d, scoopPS("status"), 240*time.Second, "scoop status"), valid) {
		res = append(res, pkg{Name: c[0], ID: c[0], Version: c[1], Available: c[2], Source: "scoop"})
	}
	return res
}

// readInstalledFn подменяется в тестах.
var readInstalledFn = readInstalled

// scanPrograms собирает список программ: реестр + winget/Store/Chocolatey/Scoop.
func scanPrograms(sources map[string]bool, log func(string), d *Diag) []Program {
	reg := readInstalledFn()
	log(fmt.Sprintf("   Реестр Windows: программ найдено — %d", len(reg)))
	useW := (sources["winget"] || sources["msstore"]) && findWinget() != ""
	useC := sources["choco"] && findChoco() != ""
	useS := sources["scoop"] && findScoop() != ""
	var wInv, wUp, cInv, cUp, sInv, sUp []pkg
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }
	if useW {
		run(func() { wInv = wingetInstalled(d) })
		run(func() { wUp = wingetOutdated(d) })
	}
	if useC {
		run(func() { cInv = chocoInstalled(d) })
		run(func() { cUp = chocoOutdated(d) })
	}
	if useS {
		run(func() { sInv = scoopInstalled(d) })
		run(func() { sUp = scoopOutdated(d) })
	}
	wg.Wait()

	for _, e := range d.Errs {
		log("   ⚠ " + e)
	}
	switch {
	case useW:
		log(fmt.Sprintf("   winget: известных программ %d, обновлений %d", len(wInv), len(wUp)))
		if len(wInv) == 0 && len(wUp) == 0 {
			log("   ⚠ winget не вернул таблицу. Начало вывода: " + d.head("winget list"))
		}
	case sources["winget"] || sources["msstore"]:
		log("   ⚠ winget не найден (установите «Установщик приложений» из Microsoft Store)")
	}
	if useC {
		log(fmt.Sprintf("   Chocolatey: пакетов %d, обновлений %d", len(cInv), len(cUp)))
	}
	if useS {
		log(fmt.Sprintf("   Scoop: пакетов %d, обновлений %d", len(sInv), len(sUp)))
	}

	inv := map[string]*ordTable{"winget": newTable(wInv, sources), "choco": newTable(cInv, sources), "scoop": newTable(sInv, sources)}
	ups := map[string]*ordTable{"winget": newTable(wUp, sources), "choco": newTable(cUp, sources), "scoop": newTable(sUp, sources)}

	names := make([]string, 0, len(reg))
	for n := range reg {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })

	var items []Program
	used := map[[2]string]bool{}
	for _, name := range names {
		r := reg[name]
		nm := norm(name)
		it := Program{Name: name, Version: r.Version, Publisher: r.Publisher, Status: "unknown", Location: r.Location}
		for _, grp := range []string{"winget", "choco", "scoop"} {
			if up, ok := ups[grp].match(nm); ok {
				it.ID, it.Source, it.Available, it.Status = up.ID, up.Source, up.Available, "update"
				if it.Version == "" {
					it.Version = up.Version
				}
				used[[2]string{up.Source, up.ID}] = true
				break
			}
			if kn, ok := inv[grp].match(nm); ok {
				it.ID, it.Source, it.Status = kn.ID, kn.Source, "ok"
				if it.Version == "" {
					it.Version = kn.Version
				}
				used[[2]string{kn.Source, kn.ID}] = true
				break
			}
		}
		if it.Status == "update" { // та же программа в других менеджерах — запасные источники
			for _, grp := range []string{"winget", "choco", "scoop"} {
				if up, ok := ups[grp].match(nm); ok && (up.Source != it.Source || up.ID != it.ID) {
					it.Alts = append(it.Alts, Alt{up.Source, up.ID, up.Available})
					used[[2]string{up.Source, up.ID}] = true
				}
			}
		}
		items = append(items, it)
	}
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.Key()] = true
	}
	for _, grp := range []string{"winget", "choco", "scoop"} { // то, чего нет в реестре (Store, Scoop…)
		var rows []pkg
		for _, k := range ups[grp].order {
			rows = append(rows, ups[grp].m[k])
		}
		for _, k := range inv[grp].order {
			rows = append(rows, inv[grp].m[k])
		}
		for _, r := range rows {
			if used[[2]string{r.Source, r.ID}] || seen[norm(r.Name)] {
				continue
			}
			if r.Source == "msstore" && r.Available == "" {
				continue // не засоряем список всеми Store-приложениями
			}
			seen[norm(r.Name)] = true
			used[[2]string{r.Source, r.ID}] = true
			st := "ok"
			if r.Available != "" {
				st = "update"
			}
			items = append(items, Program{Name: r.Name, Version: r.Version, Available: r.Available, ID: r.ID, Source: r.Source, Status: st})
		}
	}
	return items
}

// --------------------------------------------------------- команды обновления ---
func upgradeCmd(p Program) []string {
	switch p.Source {
	case "winget", "msstore":
		c := append([]string{"winget", "upgrade", "--id", p.ID, "--exact"}, wgPkg...)
		if p.Source == "msstore" {
			c = append(c, "--source", "msstore")
		}
		return c
	case "choco":
		return chocoCmd("upgrade", p.ID, "-y", "--no-progress")
	case "scoop":
		return scoopPS("update " + p.ID)
	}
	return nil
}

// installCmd — «установка поверх»: обходной путь, когда winget upgrade отвечает «обновление не применимо».
func installCmd(p Program, force bool) []string {
	if p.Source != "winget" && p.Source != "msstore" {
		return nil
	}
	c := append([]string{"winget", "install", "--id", p.ID, "--exact"}, wgPkg...)
	if p.Source == "msstore" {
		c = append(c, "--source", "msstore")
	}
	if force {
		c = append(c, "--force")
	}
	return c
}

func rollbackCmd(p Program, ver string) []string {
	switch p.Source {
	case "winget":
		return append([]string{"winget", "install", "--id", p.ID, "--exact", "--version", ver, "--force"}, wgPkg...)
	case "choco":
		return chocoCmd("install", p.ID, "--version", ver, "-y", "--force", "--allow-downgrade", "--no-progress")
	case "scoop":
		pre := scoopPrefix()
		return psCmd(fmt.Sprintf("%s uninstall %s; %s install %s@%s", pre, p.ID, pre, p.ID, ver))
	}
	return nil // msstore и неизвестные — откат невозможен
}

var reSepLine = regexp.MustCompile(`^-{3,}$`)

func listVersions(d *Diag, p Program) []string {
	var vers []string
	switch p.Source {
	case "winget":
		out := runText(d, append([]string{"winget", "show", "--id", p.ID, "--exact", "--versions"}, wgFlags...), 120*time.Second, "")
		sep := false
		for _, l := range reLineSplit.Split(out, -1) {
			l = strings.TrimSpace(l)
			if reSepLine.MatchString(l) {
				sep = true
			} else if sep && l != "" && hasDigit(l) {
				vers = append(vers, l)
			}
		}
	case "choco":
		out := runText(d, chocoCmd("list", p.ID, "--exact", "--all-versions", "-r"), 120*time.Second, "")
		for _, l := range reLineSplit.Split(out, -1) {
			if p := strings.Split(strings.TrimSpace(l), "|"); len(p) == 2 && hasDigit(p[1]) {
				vers = append(vers, p[1])
			}
		}
	}
	return vers
}

// ------------------------------------------------------------------- процессы ---
var critical = map[string]bool{"explorer.exe": true, "winget.exe": true, "powershell.exe": true, "pwsh.exe": true,
	"cmd.exe": true, "conhost.exe": true, "svchost.exe": true, "python.exe": true, "pythonw.exe": true,
	"windowsterminal.exe": true, "applicationframehost.exe": true, "choco.exe": true, "msiexec.exe": true,
	"taskmgr.exe": true, "msedge.exe": true}

type procInfo struct {
	PID  int
	Name string
	Path string
}

var listProcessesFn = func(d *Diag) []procInfo {
	out := runText(d, psCmd(`Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath } | `+
		`ForEach-Object { "$($_.ProcessId)|$($_.Name)|$($_.ExecutablePath)" }`), 60*time.Second, "")
	var res []procInfo
	for _, l := range reLineSplit.Split(out, -1) {
		p := strings.SplitN(strings.TrimSpace(l), "|", 3)
		if len(p) == 3 {
			var pid int
			if _, err := fmt.Sscanf(p[0], "%d", &pid); err == nil {
				res = append(res, procInfo{pid, p[1], p[2]})
			}
		}
	}
	return res
}

var reTok = regexp.MustCompile(`[.\-_ ]`)

func processesFor(p Program, procs []procInfo, selfPID int, selfExe string) []procInfo {
	loc := strings.TrimRight(strings.ToLower(p.Location), `\`)
	tokens := map[string]bool{}
	for _, t := range reTok.Split(strings.ToLower(p.ID), -1) {
		if len([]rune(t)) >= 4 {
			tokens[t] = true
		}
	}
	nm := norm(p.Name)
	win := strings.ToLower(envOr("SystemRoot", `C:\Windows`))
	var found []procInfo
	for _, pr := range procs {
		low := strings.ToLower(pr.Name)
		if pr.PID == selfPID || critical[low] || low == strings.ToLower(selfExe) || strings.HasPrefix(strings.ToLower(pr.Path), win) {
			continue
		}
		base := norm(strings.TrimSuffix(low, filepath.Ext(low)))
		inLoc := len(loc) > 6 && strings.HasPrefix(strings.ToLower(pr.Path), loc+`\`)
		byName := len([]rune(base)) >= 4 && (tokens[base] || strings.Contains(nm, base))
		if inLoc || byName {
			found = append(found, pr)
		}
	}
	return found
}

// closeProcesses: сначала мягкое закрытие окна, через 8 с — принудительное.
func closeProcesses(ctx context.Context, pids []int, log func(string)) {
	for _, pid := range pids {
		gracefulClose(pid)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range pids {
			if pidAlive(pid) {
				alive = true
			}
		}
		if !alive || ctx.Err() != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	for _, pid := range pids {
		if pidAlive(pid) {
			log(fmt.Sprintf("   принудительное закрытие PID %d", pid))
			killTree(pid)
		}
	}
}
