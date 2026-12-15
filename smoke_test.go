package main

import (
	"os"
	"runtime"
	"testing"
	"time"
)

// TestSmokeRealSystem — только чтение: проверка на настоящей Windows (запускается в CI: UC_SMOKE=1).
func TestSmokeRealSystem(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("UC_SMOKE") != "1" {
		t.Skip("только Windows и UC_SMOKE=1")
	}
	t.Logf("admin=%v winget=%q choco=%q scoop=%q browser=%q", isAdmin(), findWinget(), findChoco(), findScoop(), findBrowser())
	reg := readInstalled()
	t.Logf("программ в реестре: %d", len(reg))
	if len(reg) == 0 {
		t.Error("реестр программ пуст")
	}
	cpu, io := activitySample(os.Getpid())
	t.Logf("activitySample(self): cpu=%d мс, io=%d байт", cpu, io)
	if cpu == 0 {
		t.Error("activitySample не видит процессорное время текущего процесса")
	}
	d := NewDiag()
	st := time.Now()
	inv := driverInventory(d)
	t.Logf("драйверов в системе: %d (%.1f c); ошибки: %v", len(inv), time.Since(st).Seconds(), d.Errs)
	if len(inv) == 0 {
		t.Error("список драйверов пуст — проверьте PowerShell-скрипт")
	}
	if len(inv) > 0 {
		t.Logf("пример: %+v", inv[0])
	}
	d3 := NewDiag()
	miss := missingDevices(d3)
	t.Logf("устройств без драйвера: %d; ошибки: %v", len(miss), d3.Errs)
	for i, m := range miss {
		if i < 5 {
			t.Logf("  без драйвера: %q класс=%q шина=%s %s_%s проблема=%d (%s) id=%q", m.Name, m.Cls, m.Bus, m.Ven, m.Dev, m.Problem, m.ProblemText, shortHWID(m.HWIDs))
		}
	}
	d2 := NewDiag()
	st = time.Now()
	ups, ok := driverUpdates(d2, 150*time.Second)
	t.Logf("Центр обновления: доступен=%v обновлений=%d (%.1f c); ошибки: %v", ok, len(ups), time.Since(st).Seconds(), d2.Errs)
	logf := func(s string) { t.Log(s) }
	items, wuOK := scanDrivers(logf, true, 150*time.Second, NewDiag(), newCatalogClient())
	t.Logf("scanDrivers: %d записей, wuOK=%v", len(items), wuOK)
	progs := scanPrograms(map[string]bool{"winget": true, "msstore": true, "choco": true, "scoop": true}, logf, NewDiag())
	upd, known := 0, 0
	for _, p := range progs {
		if p.Status == "update" {
			upd++
		}
		if p.ID != "" {
			known++
		}
	}
	t.Logf("scanPrograms: %d программ, с обновлением %d, известны менеджеру %d", len(progs), upd, known)
}
