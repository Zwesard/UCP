package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

var wingetHints = map[uint32]string{0x8A15002B: "обновление не применимо (программа уже актуальна или нужен другой источник)"}

func (a *App) runProgramJobs(ctx context.Context, jobs []ProgJob) {
	idle := a.idleLimit(false)
	okN, total, cancelled := 0, len(jobs), false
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
		cmd := upgradeCmd(it)
		if j.Action == "rollback" {
			title, mark, target = "Откат", "↩", j.Version
			cmd = rollbackCmd(it, j.Version)
		}
		if demoMode {
			cmd = demoCmd(it)
		}
		a.setProgress(n, total, fmt.Sprintf("%s %d/%d: %s", title, n+1, total, it.Name))
		jl(fmt.Sprintf("%s %s → %s", mark, it.Name, target))
		ok := false
		if cmd == nil {
			jl("⚠ " + it.Name + ": действие не поддерживается для этого источника")
		} else {
			if j.Close {
				if pids := a.pidsFor(it); len(pids) > 0 {
					jl("⏹ Закрываю запущенные процессы: " + it.Name)
					closeProcesses(ctx, pids, jl)
				}
			}
			res := streamCmd(ctx, cmd, jl, RunOpts{IdleLimit: idle, Sample: defaultSampler, SampleEvery: sampleEvery()})
			switch {
			case res.Cancelled:
				jl("⏹ Остановлено пользователем")
				cancelled = true
			case res.OK():
				ok = true
				jl("   ✔ готово")
			case res.Idle:
				jl("   ⚠ установка прервана: нет активности — вероятно, установщик завис. Закройте программу и повторите.")
			case res.Err != nil:
				jl("   ⚠ не удалось запустить: " + res.Err.Error())
			default:
				h, known := wingetHints[uint32(res.Code)]
				if !known {
					h = "попробуйте повторить или запустите программу от администратора"
				}
				jl(fmt.Sprintf("   ⚠ код 0x%x: %s", uint32(res.Code), h))
			}
		}
		if cancelled {
			break
		}
		if ok {
			okN++
		}
		a.addHistory(HistEntry{Time: time.Now().Format("02.01.2006 15:04"), Name: it.Name, ID: it.ID, Source: it.Source,
			Action: j.Action, From: it.Version, To: target, OK: ok, Kind: "program", JID: jid, Log: lines})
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
	if !cancelled {
		_ = a.startScanPrograms()
	}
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

func (a *App) runDriverJobs(ctx context.Context, jobs []DrvJob) {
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
		from, to := d.Version, d.Available
		var extra map[string]string
		var res RunResult
		if j.Action == "update" {
			jl(fmt.Sprintf("⬆ Драйвер: %s: %s → %s", d.Name, orQ(d.Version), d.Available))
			backup := ""
			if opt.Backup {
				backup = a.backupDriver(ctx, root, d, jl)
			}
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
				needReboot := strings.Contains(text, "REBOOT:True")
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
		a.addHistory(HistEntry{Time: time.Now().Format("02.01.2006 15:04"), Name: d.Name, ID: d.UID, Source: "Windows Update",
			Action: j.Action, From: from, To: to, OK: ok, Kind: "driver", JID: jid, Log: lines, Extra: extra})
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
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// backupDriver экспортирует текущий драйвер (только сторонние пакеты oem*.inf). Возвращает папку копии или "".
func (a *App) backupDriver(ctx context.Context, root string, d Driver, jl func(string)) string {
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
