package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type ProgJob struct {
	Item    Program
	Action  string // update | rollback
	Version string
	Close   bool
}

type DrvJob struct {
	Item   Driver
	Action string // update | rollback
	Extra  map[string]string
	To     string
}

func newJID(n int) string { return fmt.Sprintf("%d_%d", time.Now().UnixMilli(), n) }

func trunc(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

var demoMode = false

func (a *App) idleLimit(drivers bool) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if drivers {
		return time.Duration(a.set.DriverIdleSeconds) * time.Second
	}
	return time.Duration(a.set.IdleSeconds) * time.Second
}

// ------------------------------------------------------------------ программы ---
type PreItem struct {
	Key   string   `json:"key"`
	Name  string   `json:"name"`
	Procs []string `json:"procs"`
}

// precheck ищет запущенные процессы обновляемых программ.
func (a *App) precheck(keys []string) []PreItem {
	procs := listProcessesFn(NewDiag())
	out := []PreItem{} // не nil: в JSON должен быть [], а не null
	for _, k := range keys {
		a.mu.Lock()
		p, ok := a.findProgram(k)
		a.mu.Unlock()
		if !ok {
			continue
		}
		found := processesFor(p, procs, os.Getpid(), exeBaseName())
		if len(found) == 0 {
			continue
		}
		counts := map[string]int{}
		var order []string
		for _, f := range found {
			if counts[f.Name] == 0 {
				order = append(order, f.Name)
			}
			counts[f.Name]++
		}
		it := PreItem{Key: k, Name: p.Name}
		for _, n := range order {
			it.Procs = append(it.Procs, fmt.Sprintf("%s ×%d", n, counts[n]))
		}
		out = append(out, it)
	}
	return out
}

func (a *App) startProgramJobs(jobs []ProgJob) error {
	if len(jobs) == 0 {
		return fmt.Errorf("нечего выполнять")
	}
	title := "Установка обновлений…"
	if jobs[0].Action == "rollback" {
		title = "Откат версии…"
	}
	ctx, err := a.begin("programs_jobs", title, true)
	if err != nil {
		return err
	}
	a.changed()
	go a.runProgramJobs(ctx, jobs)
	return nil
}

// Коды, при которых winget upgrade «видит» новую версию, но обновить «на месте» не может.
var notApplicableCodes = map[uint32]bool{0x8A15002B: true, 0x8A150010: true}

var wingetHints = map[uint32]string{
	0x8A15002B: "winget нашёл новую версию, но её установщик не подходит к вашей установке (другой тип установщика или установка «для всех пользователей»)",
	0x8A150010: "ни один установщик из каталога winget не подходит к этой системе",
	0x8A15002D: "установщик не прошёл проверку безопасности",
	0x8A150049: "не удалось выполнить установку MSI",
}

var reURL = regexp.MustCompile(`https?://([^/\s]+)`)

// lastHost — адрес сайта из последней строки со ссылкой (куда шла загрузка).
func lastHost(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if m := reURL.FindStringSubmatch(lines[i]); m != nil {
			return m[1]
		}
	}
	return ""
}

type outcome struct {
	OK, Cancelled bool
	Reboot        bool
	Reason, Code  string // not_applicable | hang | msi_failed | error
	InstCode      int    // код выхода самого установщика (например 1603), если winget его показал
	Path          string // папка со скачанным установщиком (после неудачи обходного пути)
}

var srcRU = map[string]string{"winget": "winget", "msstore": "Microsoft Store", "choco": "Chocolatey", "scoop": "Scoop"}

// judge разбирает итог запуска, пишет понятное объяснение в журнал и возвращает исход.
func judge(res RunResult, jl func(string), lines []string) outcome {
	switch {
	case res.Cancelled:
		jl("⏹ Остановлено пользователем")
		return outcome{Cancelled: true}
	case res.OK():
		jl("   ✔ готово")
		return outcome{OK: true}
	case res.Err == nil && !res.Idle && !res.TimedOut && (res.Code == 3010 || res.Code == 1641):
		jl("   ✔ установка завершена, требуется перезагрузка")
		return outcome{OK: true, Reboot: true}
	case res.Idle:
		msg := "   ⚠ установка прервана: нет активности — вероятно, установщик завис"
		if h := lastHost(lines); h != "" {
			msg += fmt.Sprintf(" (последняя загрузка шла с %s: сайт мог не отвечать или быть слишком медленным)", h)
		}
		jl(msg)
		return outcome{Reason: "hang"}
	case res.Err != nil:
		jl("   ⚠ не удалось запустить: " + res.Err.Error())
		return outcome{Reason: "error"}
	}
	code := uint32(res.Code)
	h, known := wingetHints[code]
	if !known {
		h = "попробуйте повторить или запустите программу от администратора"
	}
	jl(fmt.Sprintf("   ⚠ код 0x%x: %s", code, h))
	o := outcome{Reason: "error", Code: fmt.Sprintf("0x%x", code)}
	// установщик программы (MSI и др.) завершился с ошибкой — расшифруем код и журнал
	logPath, ic := parseInstallerOutput(lines)
	if ic != 0 || code == 0x8A150049 {
		if ic != 0 {
			jl(fmt.Sprintf("   ℹ Установщик программы вернул код %d: %s", ic, installerCodeHint(ic)))
		}
		for _, l := range diagnoseInstallerLog(logPath) {
			jl("   ℹ журнал установщика: " + l)
		}
		o.Reason, o.InstCode = "msi_failed", ic
	}
	if notApplicableCodes[code] {
		o.Reason = "not_applicable"
	}
	return o
}

func (a *App) stepCmd(it Program, step string) []string {
	if demoMode {
		return demoStepCmd(it, step)
	}
	switch step {
	case "install":
		return installCmd(it, false)
	case "force":
		return installCmd(it, true)
	}
	return upgradeCmd(it)
}

// updateProgram обновляет программу по цепочке: upgrade → (код 1618: ждать и повторить) → установка поверх →
// обходной путь (скачать установщик самим) → другие источники.
func (a *App) updateProgram(ctx context.Context, it Program, idle time.Duration, jl func(string), lines *[]string) outcome {
	run := func(cmd []string) RunResult {
		return streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, Sample: defaultSampler, SampleEvery: sampleEvery()})
	}
	// step запускает команду и судит только по её собственному выводу
	step := func(cmd []string) outcome {
		from := len(*lines)
		res := run(cmd)
		return judge(res, jl, (*lines)[from:])
	}
	cmd := a.stepCmd(it, "upgrade")
	if cmd == nil {
		jl("⚠ " + it.Name + ": действие не поддерживается для этого источника")
		return outcome{Reason: "error"}
	}
	first := step(cmd)
	if first.OK || first.Cancelled {
		return first
	}
	for n := 1; first.InstCode == 1618 && n <= 3; n++ { // идёт другая установка Windows
		jl(fmt.Sprintf("   ↪ Идёт другая установка. Жду %d с и повторяю (%d/3)…", int(busyWait.Seconds()), n))
		if !sleepCtx(ctx, busyWait) {
			jl("⏹ Остановлено пользователем")
			return outcome{Cancelled: true}
		}
		o := step(cmd)
		if o.OK || o.Cancelled {
			return o
		}
		first = o
	}
	if first.Reason == "not_applicable" && (it.Source == "winget" || it.Source == "msstore") {
		jl("   ↪ Обновление «на месте» не применимо. Пробую установить новую версию поверх (winget install)…")
		for i, st := range []string{"install", "force"} {
			if i == 1 {
				jl("   ↪ Ещё одна попытка: winget install --force…")
			}
			o := step(a.stepCmd(it, st))
			if o.OK {
				jl("   ✔ готово (установка поверх)")
				return o
			}
			if o.Cancelled {
				return o
			}
		}
	}
	if first.Reason != "not_applicable" && it.Source == "winget" {
		o := a.bypassInstall(ctx, it, first, run, idle, jl)
		if o.OK || o.Cancelled {
			return o
		}
		first.Path = o.Path
	}
	for _, alt := range it.Alts {
		jl(fmt.Sprintf("   ↪ Проверяю другой источник: %s (%s)…", srcRU[alt.Source], alt.ID))
		ap := Program{Name: it.Name, ID: alt.ID, Source: alt.Source, Available: alt.Available, Version: it.Version}
		c := a.stepCmd(ap, "upgrade")
		if c == nil {
			continue
		}
		o := step(c)
		if o.OK {
			jl("   ✔ готово (источник: " + srcRU[alt.Source] + ")")
			return o
		}
		if o.Cancelled {
			return o
		}
	}
	if first.Path != "" {
		jl("   ℹ Автоматически обновить не удалось. Установщик скачан: ПКМ по программе → «Открыть папку с установщиком».")
	} else {
		jl("   ℹ Автоматически обновить не удалось. Скачать установщик вручную: ПКМ по программе → «Найти установщик».")
	}
	return first
}

func (a *App) runProgramJobs(ctx context.Context, jobs []ProgJob, batch ...bool) bool {
	idle := a.idleLimit(false)
	okN, total, cancelled := 0, len(jobs), false
	reboot := false
	for n, j := range jobs {
		if ctx.Err() != nil {
			a.globalLog("⏹ Остановлено — оставшиеся программы пропущены")
			cancelled = true
			break
		}
		jid := newJID(n + 1)
		var lines []string
		jl := func(t string) { lines = append(lines, trunc(t, 300)); a.logLine(jid, t) }
		it := j.Item
		title, mark, target := "Обновление", "⬆", it.Available
		if j.Action == "rollback" {
			title, mark, target = "Откат", "↩", j.Version
		}
		a.setProgress(n, total, fmt.Sprintf("%s %d/%d: %s", title, n+1, total, it.Name))
		jl(fmt.Sprintf("%s %s → %s", mark, it.Name, target))
		if j.Close {
			if pids := a.pidsFor(it); len(pids) > 0 {
				jl("⏹ Закрываю запущенные процессы: " + it.Name)
				closeProcesses(ctx, pids, jl)
			}
		}
		var out outcome
		if j.Action == "rollback" {
			cmd := rollbackCmd(it, j.Version)
			if demoMode {
				cmd = demoStepCmd(it, "upgrade")
			}
			if cmd == nil {
				jl("⚠ " + it.Name + ": действие не поддерживается для этого источника")
				out = outcome{Reason: "error"}
			} else {
				out = judge(streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, Sample: defaultSampler, SampleEvery: sampleEvery()}), jl, lines)
			}
		} else {
			out = a.updateProgram(ctx, it, idle, jl, &lines)
		}
		if out.Cancelled {
			cancelled = true
			break
		}
		if out.OK {
			okN++
		} else if j.Action == "update" {
			a.markFailed(it, out.Reason, out.Code, out.Path)
		}
		var v Verification
		if out.OK {
			v = verifyProgram(it, target, out.Reboot)
			jl(verificationText(v))
			reboot = reboot || v.Reboot
		}
		a.addHistory(HistEntry{Time: time.Now().Format("02.01.2006 15:04"), Name: it.Name, ID: it.ID, Source: it.Source,
			Action: j.Action, From: it.Version, To: target, OK: out.OK, Kind: "program", JID: jid, Log: lines,
			Verification: v.Status, Observed: v.Observed, Reboot: v.Reboot})
	}
	if len(batch) > 0 && batch[0] {
		return reboot
	}
	a.setProgress(total, total, "Завершено")
	msg := fmt.Sprintf("ЗАВЕРШЕНО — УСПЕШНО %d ИЗ %d", okN, total)
	kind := "ok"
	if okN < total {
		kind = "error"
	}
	if cancelled {
		msg, kind = "ОСТАНОВЛЕНО ПОЛЬЗОВАТЕЛЕМ", "idle"
	}
	a.end(kind, msg)
	if reboot {
		a.emit(Event{T: "reboot"})
	}
	if !cancelled {
		_ = a.startScanPrograms()
	}
	return reboot
}

func (a *App) pidsFor(p Program) []int {
	var pids []int
	for _, f := range processesFor(p, listProcessesFn(NewDiag()), os.Getpid(), exeBaseName()) {
		pids = append(pids, f.PID)
	}
	return pids
}

// -------------------------------------------------------------------- драйверы ---
func (a *App) startDriverJobs(jobs []DrvJob) error {
	if len(jobs) == 0 {
		return fmt.Errorf("нечего выполнять")
	}
	title := "Установка драйверов…"
	if jobs[0].Action == "rollback" {
		title = "Откат драйвера…"
	}
	ctx, err := a.begin("drivers_jobs", title, true)
	if err != nil {
		return err
	}
	a.changed()
	go a.runDriverJobs(ctx, jobs)
	return nil
}

func demoPS(lines ...string) []string {
	return []string{"sh", "-c", "for l in \"$@\"; do echo \"$l\"; sleep 0.3; done", "sh"}
}

func (a *App) runDriverJobs(ctx context.Context, jobs []DrvJob, batch ...bool) bool {
	a.mu.Lock()
	opt := a.set.Drivers
	a.mu.Unlock()
	idle := a.idleLimit(true)
	root := a.dir
	okN, total, cancelled, reboot := 0, len(jobs), false, false

	if opt.RestorePoint && jobs[0].Action == "update" {
		a.globalLog("🛟 Создаю точку восстановления…")
		var buf []string
		cmd := psEnc(restorePS)
		if demoMode {
			cmd = []string{"sh", "-c", "echo 'RESULT:OK'"}
		}
		streamCmd(ctx, cmd, func(t string) { buf = append(buf, t); a.globalLog(t) }, RunOpts{IdleLimit: idle, HardLimit: 7 * time.Minute})
		joined := strings.Join(buf, "\n")
		if strings.Contains(joined, "WARN:") && !strings.Contains(joined, "1440") && !strings.Contains(strings.ToLower(joined), "already") {
			a.globalLog("   ⚠ Точка восстановления не создана (возможно, выключена «Защита системы») — продолжаю.")
		}
	}
	for n, j := range jobs {
		if ctx.Err() != nil {
			a.globalLog("⏹ Остановлено — оставшиеся драйверы пропущены")
			cancelled = true
			break
		}
		jid := newJID(n + 1)
		var lines []string
		jl := func(t string) { lines = append(lines, trunc(t, 300)); a.logLine(jid, t) }
		d := j.Item
		a.setProgress(n, total, fmt.Sprintf("Драйвер %d/%d: %s", n+1, total, d.Name))
		ok := false
		needReboot := false
		from, to := d.Version, d.Available
		var extra map[string]string
		var res RunResult
		if j.Action == "update" {
			jl(fmt.Sprintf("⬆ Драйвер: %s: %s → %s", d.Name, orQ(d.Version), d.Available))
			backup := ""
			if opt.Backup {
				backup = a.backupDriver(ctx, root, d, jl)
			}
			if d.Source == "catalog" {
				ci := a.installFromCatalog(ctx, d, idle, jl)
				ok, needReboot = ci.OK, ci.Reboot
				reboot = reboot || needReboot
				extra = map[string]string{"device_id": d.DeviceID, "backup": backup, "old_inf": d.Inf, "old_version": d.Version}
				switch {
				case ci.Cancelled:
					jl("⏹ Остановлено пользователем")
					cancelled = true
				case ok:
					jl("   ✔ установлено" + map[bool]string{true: " (нужна перезагрузка)", false: ""}[ci.Reboot])
				default:
					jl("   ⚠ установка из каталога не удалась — подробности выше")
				}
			} else {
				script, err := installScript(d.UID)
				if err != nil {
					jl("   ❌ " + err.Error())
				} else {
					cmd := psEnc(script)
					if demoMode {
						cmd = demoDriverCmd(d)
					}
					res = streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, HardLimit: time.Hour})
					text := strings.Join(lines, "\n")
					needReboot = strings.Contains(text, "REBOOT:True")
					reboot = reboot || needReboot
					ok = res.OK()
					extra = map[string]string{"device_id": d.DeviceID, "backup": backup, "old_inf": d.Inf, "old_version": d.Version}
					switch {
					case res.Cancelled:
						jl("⏹ Остановлено пользователем")
						cancelled = true
					case ok:
						jl("   ✔ установлено" + map[bool]string{true: " (нужна перезагрузка)", false: ""}[needReboot])
					case res.Idle:
						jl("   ⚠ установка прервана: нет прогресса — служба обновления не отвечает")
					default:
						jl(fmt.Sprintf("   ⚠ установка не удалась (код 0x%x) — подробности выше", uint32(res.Code)))
					}
				}
			}
		} else {
			ex := j.Extra
			from, to, extra = d.Version, j.To, ex
			jl(fmt.Sprintf("↩ Откат драйвера: %s → %s", d.Name, j.To))
			script, err := rollbackScript(ex["device_id"], ex["old_inf"], ex["backup"])
			if err != nil {
				jl("   ❌ " + err.Error())
			} else {
				cmd := psEnc(script)
				if demoMode {
					cmd = []string{"sh", "-c", "echo 'Текущий драйвер: ...'; sleep 0.5; echo 'ROLLBACK:DONE'"}
				}
				res = streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, HardLimit: 15 * time.Minute})
				ok = res.OK() && strings.Contains(strings.Join(lines, "\n"), "ROLLBACK:DONE")
				reboot = reboot || ok
				if res.Cancelled {
					jl("⏹ Остановлено пользователем")
					cancelled = true
				} else if ok {
					jl("   ✔ откат выполнен")
				} else {
					jl("   ⚠ откат не удался — подробности выше")
				}
			}
		}
		if cancelled {
			break
		}
		if ok {
			okN++
		}
		var v Verification
		if ok {
			v = verifyDriver(d, to, needReboot || (j.Action == "rollback"))
			jl(verificationText(v))
			reboot = reboot || v.Reboot
		}
		a.addHistory(HistEntry{Time: time.Now().Format("02.01.2006 15:04"), Name: d.Name, ID: d.UID, Source: srcOfDriver(d),
			Action: j.Action, From: from, To: to, OK: ok, Kind: "driver", JID: jid, Log: lines, Extra: extra,
			Verification: v.Status, Observed: v.Observed, Reboot: v.Reboot})
	}
	if len(batch) > 0 && batch[0] {
		return reboot
	}
	a.setProgress(total, total, "Завершено")
	msg, kind := fmt.Sprintf("ЗАВЕРШЕНО — УСПЕШНО %d ИЗ %d", okN, total), "ok"
	if okN < total {
		kind = "error"
	}
	if cancelled {
		msg, kind = "ОСТАНОВЛЕНО ПОЛЬЗОВАТЕЛЕМ", "idle"
	}
	a.end(kind, msg)
	if reboot && !cancelled {
		a.emit(Event{T: "reboot"})
	}
	if !cancelled {
		_ = a.startScanDrivers()
	}
	return reboot
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// backupDriver экспортирует текущий драйвер (только сторонние пакеты oem*.inf). Возвращает папку копии или "".
func (a *App) backupDriver(ctx context.Context, root string, d Driver, jl func(string)) string {
	if d.Missing {
		jl("   ℹ У устройства не было драйвера — копия не нужна")
		return ""
	}
	if !reOEM.MatchString(d.Inf) {
		jl("   ℹ Встроенный драйвер Windows — копия не нужна (откат вернёт встроенный)")
		return ""
	}
	dest := backupDir(root, d)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		jl("   ⚠ Не удалось создать папку резервной копии: " + err.Error())
		return ""
	}
	jl("💾 Резервная копия текущего драйвера → " + dest)
	cmd := []string{"pnputil.exe", "/export-driver", d.Inf, dest}
	if demoMode {
		cmd = []string{"sh", "-c", "echo 'Экспорт пакета драйвера: ' " + d.Inf}
	}
	if res := streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: 120 * time.Second, HardLimit: 5 * time.Minute}); res.OK() {
		return dest
	}
	jl("   ⚠ Резервную копию создать не удалось")
	return ""
}

func (a *App) startBackupAll() error {
	ctx, err := a.begin("drivers_backup", "Копия всех драйверов…", true)
	if err != nil {
		return err
	}
	dest := filepath.Join(a.dir, "driver_backups", "all_"+time.Now().Format("20060102_150405"))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		a.end("error", "НЕ УДАЛОСЬ СОЗДАТЬ ПАПКУ")
		return err
	}
	a.changed()
	go func() {
		a.globalLog("💾 Копия всех драйверов → " + dest)
		var buf []string
		cmd := psEnc("Export-WindowsDriver -Online -Destination '" + strings.ReplaceAll(dest, "'", "''") + "' | Out-String; Write-Output 'EXPORT:DONE'")
		if demoMode {
			cmd = []string{"sh", "-c", "echo 'Экспорт...'; sleep 1; echo 'EXPORT:DONE'"}
		}
		res := streamCmd(ctx, cmd, func(t string) { buf = append(buf, t); a.globalLog(t) }, RunOpts{IdleLimit: a.idleLimit(true), HardLimit: time.Hour})
		switch {
		case res.Cancelled:
			a.end("idle", "ОСТАНОВЛЕНО ПОЛЬЗОВАТЕЛЕМ")
		case res.OK() && strings.Contains(strings.Join(buf, "\n"), "EXPORT:DONE"):
			a.end("ok", "КОПИЯ ДРАЙВЕРОВ СОХРАНЕНА")
		default:
			a.end("error", "КОПИЮ ДРАЙВЕРОВ СОЗДАТЬ НЕ УДАЛОСЬ — СМ. ЖУРНАЛ")
		}
	}()
	return nil
}

// startRescanHardware просит Windows заново перечитать оборудование (pnputil /scan-devices): иногда драйвер для
// устройства уже есть в хранилище драйверов, и после этого он ставится сам. Затем список драйверов проверяется заново.
func (a *App) startRescanHardware() error {
	ctx, err := a.begin("hardware_rescan", "Перечитываю оборудование…", false)
	if err != nil {
		return err
	}
	a.changed()
	go func() {
		a.globalLog("🔄 Перечитываю оборудование (pnputil /scan-devices)…")
		cmd := []string{"pnputil.exe", "/scan-devices"}
		if demoMode {
			cmd = []string{"sh", "-c", "echo 'Сканирование устройств...'; sleep 0.6; echo 'Сканирование завершено.'"}
		}
		res := streamCmd(ctx, cmd, a.globalLog, RunOpts{IdleLimit: 120 * time.Second, HardLimit: 5 * time.Minute})
		if res.OK() {
			a.end("ok", "ОБОРУДОВАНИЕ ПЕРЕЧИТАНО — ПРОВЕРЯЮ ДРАЙВЕРЫ…")
		} else {
			a.end("error", "НЕ УДАЛОСЬ ПЕРЕЧИТАТЬ ОБОРУДОВАНИЕ — СМ. ЖУРНАЛ")
		}
		time.Sleep(300 * time.Millisecond)
		_ = a.startScanDrivers()
	}()
	return nil
}

func srcOfDriver(d Driver) string {
	if d.Source == "catalog" {
		return "Каталог Майкрософт"
	}
	return "Windows Update"
}
