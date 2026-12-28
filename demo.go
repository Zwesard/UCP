package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Демо-режим (--demo) нужен для проверки интерфейса без реальной установки: данные и команды подменяются.

func sampleEvery() time.Duration {
	if demoMode {
		return 500 * time.Millisecond
	}
	return 5 * time.Second
}

func demoStepCmd(p Program, step string) []string {
	out := func(lines string, code int) []string {
		return []string{"sh", "-c", lines + "; exit " + strconv.Itoa(code)}
	}
	const notApplicable = "echo 'Применимые обновления не найдены.'; echo 'В настроенном источнике доступна более новая версия пакета, но она не применяется к системе или требованиям.'"
	n := p.Name
	switch {
	case strings.Contains(n, "Hang"):
		return out("echo 'Скачивание https://nodejs.org/dist/v26/node-x64.msi'; sleep 600", 0)
	case strings.Contains(n, "Failing"):
		return out("echo 'Found package'; sleep 0.5; echo 'Installer failed with exit code: 1603'", 1)
	case strings.Contains(n, "NotApplicable"): // upgrade не применим, установка поверх — успешна
		if step == "upgrade" {
			return out(notApplicable, 43)
		}
	case strings.Contains(n, "Stubborn"): // не помогает ни установка поверх; выручает другой источник (Chocolatey)
		if p.Source != "choco" {
			return out(notApplicable, 43)
		}
	case strings.Contains(n, "MsiRescue"), strings.Contains(n, "MsiFail"): // MSI 1603: обходной путь спасает только MsiRescue
		l := filepath.Join(os.TempDir(), "uc-demo-msi.log")
		return out("printf 'MSI (s): Product: Demo\\nReturn value 3\\nError 1603. Fatal error during installation.\\n' > '"+l+"'; echo 'Found "+n+"'; echo 'Starting package install...'; echo 'Installer failed with exit code: 1603'; echo 'Installer log is available at: "+l+"'", 73)
	case strings.Contains(n, "Busy") && demoBusyCounter != "": // 1618 два раза, затем успех
		c := demoBusyCounter
		return out(`n=$(cat '`+c+`' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '`+c+`'; if [ $n -le 2 ]; then echo 'Installer failed with exit code: 1618'; exit 73; fi; echo 'Successfully installed'`, 0)
	case strings.Contains(n, "Dead End"):
		return out(notApplicable, 43)
	}
	return out("echo 'Found "+n+"'; sleep 0.4; echo 'Downloading...'; sleep 0.4; echo 'Starting package install...'; sleep 0.8; echo 'Successfully installed'", 0)
}

// demoDownloadCmd эмулирует `winget download`: кладёт в папку фиктивный msi.
func demoDownloadCmd(p Program, dir string) []string {
	if !strings.Contains(p.Name, "Msi") { // для остальных демо-программ winget download не помогает
		return []string{"sh", "-c", "echo 'Не удалось скачать установщик'; exit 1"}
	}
	return []string{"sh", "-c", `mkdir -p "$1"; echo 'Скачивание установщика...'; sleep 0.3; printf demo > "$1/` + dlSafeName(p.ID) + `.msi"; echo 'Установщик скачан'`, "sh", dir}
}

// demoMsiexec эмулирует msiexec: для «MsiFail» — код 1603 и журнал, иначе успех.
func demoMsiexec(msi, logPath string) []string {
	if strings.Contains(msi, "MsiFail") {
		return []string{"sh", "-c", `printf 'Return value 3\nError 1603. Fatal error during installation.\n' > "$2"; echo 'msiexec: ошибка'; exit 1`, "sh", msi, logPath}
	}
	return []string{"sh", "-c", `echo 'msiexec: установка'; sleep 0.3; exit 0`, "sh", msi, logPath}
}

func demoDriverCmd(d Driver) []string {
	if strings.Contains(d.Name, "Camera") {
		return []string{"sh", "-c", "echo 'Загрузка драйвера...'; sleep 0.5; echo 'ERROR: загрузка не удалась, код 4'; exit 4"}
	}
	return []string{"sh", "-c", "echo 'Пакет: " + d.Title + "'; echo 'Загрузка драйвера...'; sleep 0.4; echo 'Загрузка: 50%'; sleep 0.4; echo 'Установка драйвера...'; sleep 0.5; echo 'RESULT:2 REBOOT:True HRESULT:0x00000000'"}
}

func demoMissing(name, cls, hwid, uid, avail string) Driver {
	ids := []string{hwid, strings.SplitN(hwid, "&SUBSYS", 2)[0]}
	info := describeHWIDs(ids)
	dd := Driver{Name: name, Cls: cls, HWID: hwid, HWIDs: ids, DeviceID: `DEMO\` + norm(name), Missing: true, Problem: 28, ProblemText: problemText(28),
		Bus: info.Bus, Ven: info.Ven, Dev: info.Dev, Subsys: info.Subsys, VendorName: info.Vendor, Risk: driverRisk(cls), Status: "missing"}
	if uid != "" {
		dd.UID, dd.Available, dd.AvailDate, dd.Status = uid, avail, "2024-06-01", "update"
		dd.Title, dd.Size = "Intel - System - "+avail, 5<<20
	}
	return dd
}

func withAlt(p Program, a Alt) Program { p.Alts = []Alt{a}; return p }

func demoData() ([]Program, []Driver, []HistEntry) {
	p := func(n, v, av, id, src, st string) Program {
		return Program{Name: n, Version: v, Available: av, Publisher: "Demo Corp", ID: id, Source: src, Status: st, Location: `C:\Program Files\` + n}
	}
	progs := []Program{
		p("Mozilla Firefox", "130.0", "131.0", "Mozilla.Firefox", "winget", "update"),
		p("7-Zip", "23.01", "24.08", "7zip.7zip", "winget", "update"),
		p("Google Chrome", "120.0", "121.0", "googlechrome", "choco", "update"),
		p("Hanging App", "1.0", "2.0", "Demo.Hang", "winget", "update"),
		p("Failing App", "3.1", "3.2", "Demo.Fail", "winget", "update"),
		p("NotApplicable App", "2.0", "2.1", "Demo.NotApplicable", "winget", "update"),
		withAlt(p("Stubborn App", "7.0", "7.5", "Demo.Stubborn", "winget", "update"), Alt{"choco", "stubborn", "7.5"}),
		p("MsiRescue App", "1.0", "1.1", "Demo.MsiRescue", "winget", "update"),
		p("MsiFail App", "2.0", "2.1", "Demo.MsiFail", "winget", "update"),
		p("Dead End", "1.1", "1.2", "Demo.DeadEnd", "winget", "update"),
		p("Telegram Desktop", "4.0", "5.0", "9NZTWSQNTD0S", "msstore", "update"),
		p("Notepad++", "8.6", "", "Notepad++.Notepad++", "winget", "ok"),
		p("VLC media player", "3.0.18", "", "vlc", "choco", "ok"),
		p("git", "2.40.0", "", "git", "scoop", "ok"),
		p("Random Tool", "1.0", "", "", "", "unknown"),
	}
	dv := func(n, cls, ver, av, uid, inf string, reboot bool) Driver {
		st := "ok"
		if uid != "" {
			st = "update"
		}
		return Driver{Name: n, Manufacturer: strings.Fields(n)[0], Cls: cls, Version: ver, Date: "2024-01-10", Inf: inf, HWID: "H" + n,
			DeviceID: `PCI\VEN_` + norm(n), Provider: strings.Fields(n)[0], Available: av, AvailDate: "2024-06-01", UID: uid,
			Title: strings.Fields(n)[0] + " - " + cls + " - " + av, Size: 700 << 20, Reboot: reboot, Status: st, Risk: driverRisk(cls)}
	}
	drivers := []Driver{
		dv("NVIDIA GeForce RTX 3060", "Display", "31.0.15.3623", "31.0.15.5123", "11111111-2222-3333-4444-555555555555", "oem12.inf", false),
		dv("Intel Management Engine Interface", "System", "2300.5.1", "2400.1.2", "66666666-7777-8888-9999-000000000000", "oem9.inf", true),
		dv("Realtek High Definition Audio", "MEDIA", "6.0.9", "6.0.9500", "abcdefab-cdef-abcd-efab-cdefabcdefab", "oem3.inf", false),
		dv("Integrated Camera", "Camera", "10.0.1", "10.0.2", "99999999-2222-3333-4444-555555555555", "oem5.inf", false),
		dv("Intel Wi-Fi 6 AX201", "Net", "22.0.0.1", "", "", "oem7.inf", false),
		dv("Samsung NVMe Controller", "SCSIAdapter", "3.0.0.1", "", "", "oem2.inf", false),
		dv("USB Input Device", "HIDClass", "10.0.2", "", "", "input.inf", false),
		demoMissing("Неизвестное устройство (Intel A0E0)", "System", `PCI\VEN_8086&DEV_A0E0&SUBSYS_72708086&REV_20`, "fedcba98-7654-3210-fedc-ba9876543210", "2400.1.2"),
		demoMissing("Unknown USB Device (Device Descriptor Request Failed)", "", `USB\VID_0BDA&PID_8153&REV_3000`, "", ""),
	}
	drivers[2].Source, drivers[2].Title = "catalog", "Realtek Semiconductor Corp. - MEDIA - 6.0.9500"
	hist := []HistEntry{{Time: "28.11.2026 21:10", Name: "VLC media player", ID: "vlc", Source: "choco", Action: "update", From: "3.0.17", To: "3.0.18", OK: true, Kind: "program", JID: "old1",
		Log: []string{"⬆ VLC media player → 3.0.18", "   Downloading...", "   ✔ готово"}},
		{Time: "28.11.2026 21:05", Name: "Failing App", ID: "Demo.Fail", Source: "winget", Action: "update", From: "3.0", To: "3.1", OK: false, Kind: "program", JID: "old2",
			Log: []string{"⬆ Failing App → 3.1", "   Found package", "   Starting package install...", "   Installer failed with exit code: 1603", "   ⚠ код 0x1: попробуйте повторить или запустите программу от администратора"}}}
	return progs, drivers, hist
}

func (a *App) enableDemo() {
	demoMode = true
	startDemoCatalog()
	notApplicableCodes[43] = true // в демо «не применимо» эмулируется кодом выхода 43
	p, d, h := demoData()
	a.mu.Lock()
	a.programs, a.drivers, a.set.History = p, d, h
	a.set.CacheTime, a.set.DrvCacheTime = "29.11.2026 10:00", "29.11.2026 10:00"
	a.mu.Unlock()
	readInstalledFn = func() map[string]RegApp { return map[string]RegApp{} }
	listProcessesFn = func(*Diag) []procInfo { return nil }
	scanDemo = true
}

var scanDemo = false

// demoBusyCounter — файл-счётчик для демо-сценария «Busy App» (код 1618); пусто — сценарий выключен.
var demoBusyCounter = ""
