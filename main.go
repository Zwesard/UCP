package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeCrash(dir string, r any) {
	f, err := os.OpenFile(filepath.Join(dir, "uc-crash.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintf(f, "%s v%s: %v\n", time.Now().Format(time.RFC3339), Version, r)
		f.Close()
	}
}

// openWindow открывает интерфейс в отдельном окне-приложении Edge/Chrome (без вкладок и адресной строки).
func openWindow(url string) {
	if b := findBrowser(); b != "" {
		profile := filepath.Join(os.TempDir(), "UpdateChecker-profile")
		c := exec.Command(b, "--app="+url, "--user-data-dir="+profile, "--no-first-run",
			"--no-default-browser-check", "--window-size=1320,900", "--disable-extensions")
		if c.Start() == nil {
			return
		}
	}
	_ = openTarget(url) // запасной вариант — браузер по умолчанию
}

func main() {
	var noElevate, noWindow, demo, elevated bool
	port, dataArg := 0, ""
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-elevate":
			noElevate = true
		case "--no-window":
			noWindow = true
		case "--demo":
			demo, noElevate = true, true
		case "--elevated":
			elevated = true
		case "--port":
			if i+1 < len(args) {
				port, _ = strconv.Atoi(args[i+1])
				i++
			}
		case "--data":
			if i+1 < len(args) {
				dataArg = args[i+1]
				i++
			}
		case "--version":
			fmt.Println(AppName, Version)
			return
		}
	}
	// Запуск от имени администратора (если exe собран с манифестом, UAC запрашивается ещё при старте).
	if runtime.GOOS == "windows" && !isAdmin() && !noElevate && !elevated {
		if relaunchAsAdmin(append(append([]string{}, args...), "--elevated")) {
			return
		}
	}
	if dataArg != "" {
		os.Setenv("UC_DATA_DIR", dataArg)
	}
	dir := dataDir()
	defer func() {
		if r := recover(); r != nil {
			writeCrash(dir, r)
		}
	}()
	app := NewApp(dir)
	if demo {
		app.enableDemo()
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		writeCrash(dir, err)
		return
	}
	token := randomToken()
	srv := NewServer(app, token, ln.Addr().(*net.TCPAddr).Port)
	httpSrv := &http.Server{Handler: srv.Handler()}
	go func() { _ = httpSrv.Serve(ln) }()
	url := fmt.Sprintf("http://127.0.0.1:%d/", srv.port)
	if noWindow {
		fmt.Println("URL:", url)
	} else {
		openWindow(url)
	}
	time.AfterFunc(600*time.Millisecond, func() { _ = app.startScanPrograms() }) // проверка при каждом запуске

	// Окно закрыто (нет пульса от страницы) — выходим, когда нет активных операций.
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
loop:
	for {
		select {
		case <-srv.quit:
			break loop
		case <-tick.C:
			last := time.Unix(0, srv.lastPing.Load())
			limit := 25 * time.Second
			if srv.lastPing.Load() == 0 {
				last, limit = srv.started, 120*time.Second // окно так и не открылось
			}
			if time.Since(last) > limit && !app.busy() {
				break loop
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
