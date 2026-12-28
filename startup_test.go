package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestStartupChecksProgramsAndDrivers(t *testing.T) {
	old := scanDemo
	scanDemo = true
	t.Cleanup(func() { scanDemo = old })
	s := defaultSettings()
	s.Drivers.ScanOnStart = false // старые настройки не отключают проверку при запуске
	a := &App{set: s, path: filepath.Join(t.TempDir(), "settings.json")}
	if err := a.startStartupScan(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.busy() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.task != nil || a.set.CacheTime == "" || a.set.DrvCacheTime == "" {
		t.Fatalf("startup scan incomplete: task=%v programs=%q drivers=%q", a.task, a.set.CacheTime, a.set.DrvCacheTime)
	}
	if a.status.Kind != "ok" {
		t.Fatalf("unexpected status: %+v", a.status)
	}
}
