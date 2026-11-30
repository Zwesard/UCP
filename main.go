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
func openWindow(url string, ui UISettings) {
	if b := findBrowser(); b != "" {
		profile := filepath.Join(os.TempDir(), "UpdateChecker-profile")
		args := append([]string{"--app=" + url, "--user-data-dir=" + profile, "--no-first-run",
			"--no-default-browser-check", "--disable-extensions"}, windowArgs(ui)...)
		c := exec.Command(b, args...)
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
		app.mu.Lock()
		ui := app.set.UI
		app.mu.Unlock()
		openWindow(url, ui)
	}
	time.AfterFunc(600*time.Millisecond, func() { _ = app.startScanPrograms() }) // проверка при каждом запуске

	// Окно закрыто (нет потока событий и пульса) — выходим, когда нет активных операций.
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
loop:
	for {
		select {
		case <-srv.quit:
			break loop
		case <-tick.C:
			var lp time.Time
			if n := srv.lastPing.Load(); n != 0 {
				lp = time.Unix(0, n)
			}
			if shouldQuit(time.Now(), app.clientCount(), lp, srv.started, app.busy()) {
				break loop
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}

// shouldQuit: пора ли завершать программу. Окно считается открытым, пока есть поток событий (он не засыпает,
// даже когда Edge «усыпляет» таймеры свёрнутого окна) или недавний пульс. Во время операций не выходим.
func shouldQuit(now time.Time, clients int, lastPing, started time.Time, busy bool) bool {
	if busy || clients > 0 {
		return false
	}
	if lastPing.IsZero() { // окно так и не открылось
		return now.Sub(started) > 120*time.Second
	}
	return now.Sub(lastPing) > 20*time.Second
}

// windowArgs — размер, положение и «развёрнутость» окна из сохранённых настроек (с проверкой на разумность).
func windowArgs(u UISettings) []string {
	w, h := 1320, 900
	if u.WinW >= 900 && u.WinW <= 12000 && u.WinH >= 560 && u.WinH <= 12000 {
		w, h = u.WinW, u.WinH
	}
	args := []string{fmt.Sprintf("--window-size=%d,%d", w, h)}
	if u.WinPos && u.WinX > -12000 && u.WinX < 20000 && u.WinY > -12000 && u.WinY < 20000 {
		args = append(args, fmt.Sprintf("--window-position=%d,%d", u.WinX, u.WinY))
	}
	if u.WinMax {
		args = append(args, "--start-maximized")
	}
	return args
}
