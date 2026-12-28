package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var Version = "1.7.1"

const AppName = "Update Checker"

// Event — сообщение для интерфейса (поток SSE).
type Event struct {
	T     string `json:"t"` // log | progress | state | toast | reboot
	JID   string `json:"jid,omitempty"`
	Text  string `json:"text,omitempty"`
	Done  int    `json:"done,omitempty"`
	Total int    `json:"total,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

type Task struct {
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Cancelable bool   `json:"cancelable"`
	cancel     context.CancelFunc
}

type App struct {
	mu       sync.Mutex
	set      Settings
	path     string
	dir      string
	programs []Program
	drivers  []Driver
	wuOK     bool
	task     *Task
	status   struct{ Kind, Text string }
	prog     struct {
		Done, Total int
		Text        string
	}
	admin bool
	tools map[string]string

	cmu     sync.Mutex
	clients map[chan Event]struct{}
	backlog []Event
}

func NewApp(dir string) *App {
	a := &App{dir: dir, path: filepath.Join(dir, "settings.json"), clients: map[chan Event]struct{}{}, wuOK: true}
	a.set = loadSettings(a.path)
	a.programs, a.drivers = a.set.Cache, a.set.DrvCache
	a.admin = isAdmin()
	a.tools = map[string]string{"winget": findWinget(), "choco": findChoco(), "scoop": findScoop()}
	a.status.Kind, a.status.Text = "idle", "ГОТОВ К ПРОВЕРКЕ"
	return a
}

func (a *App) save() { saveSettings(a.path, a.set) }

// ---------------------------------------------------------------- события ---
func (a *App) subscribe() chan Event {
	ch := make(chan Event, 4096)
	a.cmu.Lock()
	for _, e := range a.backlog { // новый клиент (или перезагруженная страница) получает недавний журнал
		ch <- e
	}
	a.clients[ch] = struct{}{}
	a.cmu.Unlock()
	return ch
}

func (a *App) clientCount() int {
	a.cmu.Lock()
	defer a.cmu.Unlock()
	return len(a.clients)
}

func (a *App) unsubscribe(ch chan Event) {
	a.cmu.Lock()
	delete(a.clients, ch)
	a.cmu.Unlock()
}

func (a *App) emit(e Event) {
	a.cmu.Lock()
	if e.T == "log" {
		a.backlog = append(a.backlog, e)
		if len(a.backlog) > 400 {
			a.backlog = a.backlog[len(a.backlog)-400:]
		}
	}
	for ch := range a.clients {
		select {
		case ch <- e:
		default: // медленный клиент не должен блокировать работу
		}
	}
	a.cmu.Unlock()
}

func (a *App) logLine(jid, text string) { a.emit(Event{T: "log", JID: jid, Text: text}) }
func (a *App) globalLog(text string)    { a.logLine("", text) }
func (a *App) changed()                 { a.emit(Event{T: "state"}) }
func (a *App) toast(kind, text string)  { a.emit(Event{T: "toast", Kind: kind, Text: text}) }

func (a *App) setProgress(done, total int, text string) {
	a.mu.Lock()
	a.prog.Done, a.prog.Total, a.prog.Text = done, total, text
	a.mu.Unlock()
	a.emit(Event{T: "progress", Done: done, Total: total, Text: text})
}

// ------------------------------------------------------------------ задачи ---
func (a *App) begin(kind, title string, cancelable bool) (context.Context, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.task != nil {
		return nil, fmt.Errorf("уже выполняется операция: %s", a.task.Title)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.task = &Task{Kind: kind, Title: title, Cancelable: cancelable, cancel: cancel}
	a.status.Kind, a.status.Text = "busy", strings.ToUpper(title)
	a.prog.Done, a.prog.Total, a.prog.Text = 0, 0, title
	return ctx, nil
}

// end завершает текущую задачу. kind: ok | error | idle.
func (a *App) end(kind, text string) {
	a.mu.Lock()
	if a.task != nil {
		a.task.cancel()
	}
	a.task = nil
	a.status.Kind, a.status.Text = kind, text
	a.prog.Done, a.prog.Total, a.prog.Text = 0, 0, ""
	a.mu.Unlock()
	a.emit(Event{T: "progress"})
	a.changed()
}

func (a *App) stop() bool {
	a.mu.Lock()
	t := a.task
	a.mu.Unlock()
	if t == nil || !t.Cancelable {
		return false
	}
	t.cancel()
	a.mu.Lock()
	a.status.Text = "ОСТАНОВКА…"
	a.mu.Unlock()
	a.changed()
	return true
}

func (a *App) busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.task != nil
}

// ------------------------------------------------------------------- проверка ---
func (a *App) updatableP(p Program) bool {
	_, pinned := a.set.Pins[p.Key()]
	return p.Status == "update" && !pinned && p.ID != ""
}

func (a *App) updatableD(d Driver) bool {
	_, pinned := a.set.DrvPins[d.Key()]
	return d.Status == "update" && !pinned && d.UID != ""
}

func (a *App) countUpdates() (p, d int) {
	for _, x := range a.programs {
		if a.updatableP(x) {
			p++
		}
	}
	for _, x := range a.drivers {
		if a.updatableD(x) {
			d++
		}
	}
	return
}

// scanProgramList выполняет проверку внутри уже занятой задачи.
func (a *App) scanProgramList() string {
	a.globalLog("▶ Проверка обновлений программ…")
	a.mu.Lock()
	src := map[string]bool{}
	for k, v := range a.set.Sources {
		src[k] = v
	}
	a.mu.Unlock()
	var items []Program
	if scanDemo {
		time.Sleep(1200 * time.Millisecond)
		a.globalLog("   (демо) список не менялся")
		a.mu.Lock()
		items = a.programs
		a.mu.Unlock()
	} else {
		items = scanPrograms(src, a.globalLog, NewDiag())
	}
	a.mu.Lock()
	a.programs = items
	a.set.Cache, a.set.CacheTime = items, time.Now().Format("02.01.2006 15:04")
	a.save()
	n, _ := a.countUpdates()
	a.mu.Unlock()
	msg := "ГОТОВО — ОБНОВЛЕНИЙ НЕ НАЙДЕНО"
	if n > 0 {
		msg = fmt.Sprintf("ГОТОВО — НАЙДЕНО ОБНОВЛЕНИЙ: %d", n)
	}
	return msg
}

// scanDriverList возвращает статус проверки и признак доступности Windows Update.
func (a *App) scanDriverList() (string, bool) {
	a.globalLog("▶ Проверка драйверов (Центр обновления Windows и Каталог Майкрософт, до нескольких минут)…")
	a.mu.Lock()
	hide := a.set.Drivers.HideInbox
	var cat *catalogClient
	if a.set.Drivers.Catalog {
		cat = newCatalogClient()
	}
	a.mu.Unlock()
	var items []Driver
	wuOK := true
	if scanDemo {
		time.Sleep(1200 * time.Millisecond)
		a.globalLog("   (демо) список не менялся")
		a.mu.Lock()
		items = a.drivers
		a.mu.Unlock()
	} else {
		items, wuOK = scanDrivers(a.globalLog, hide, 420*time.Second, NewDiag(), cat)
	}
	a.mu.Lock()
	a.drivers, a.wuOK = items, wuOK
	a.set.DrvCache, a.set.DrvCacheTime = items, time.Now().Format("02.01.2006 15:04")
	a.save()
	_, n := a.countUpdates()
	miss := 0
	for _, d := range a.drivers {
		if d.Missing { // и те, для которых драйвер уже найден, и те, для которых нет
			miss++
		}
	}
	a.mu.Unlock()
	suffix := ""
	if miss > 0 {
		suffix = fmt.Sprintf("; БЕЗ ДРАЙВЕРА: %d", miss)
	}
	switch {
	case !wuOK:
		return "ЦЕНТР ОБНОВЛЕНИЯ WINDOWS НЕДОСТУПЕН — СМ. ЖУРНАЛ" + suffix, false
	case n > 0:
		return fmt.Sprintf("ГОТОВО — ОБНОВЛЕНИЙ ДРАЙВЕРОВ: %d%s", n, suffix), true
	default:
		return "ГОТОВО — ОБНОВЛЕНИЙ ДРАЙВЕРОВ НЕ НАЙДЕНО" + suffix, true
	}
}

func (a *App) startScanPrograms() error {
	if _, err := a.begin("scan_programs", "Проверка программ…", false); err != nil {
		return err
	}
	a.changed()
	go func() {
		a.end("ok", a.scanProgramList())
	}()
	return nil
}

func (a *App) startScanDrivers() error {
	if _, err := a.begin("scan_drivers", "Проверка драйверов…", false); err != nil {
		return err
	}
	a.changed()
	go func() {
		msg, ok := a.scanDriverList()
		kind := "ok"
		if !ok {
			kind = "error"
		}
		a.end(kind, msg)
	}()
	return nil
}

// Обе проверки запускаются одной задачей, чтобы между ними нельзя было
// потерять проверку драйверов из-за другой операции.
func (a *App) startStartupScan() error {
	if _, err := a.begin("scan_startup", "Проверка программ и драйверов…", false); err != nil {
		return err
	}
	a.changed()
	go func() {
		a.scanProgramList()
		a.mu.Lock()
		a.status.Text = "ПРОВЕРКА ДРАЙВЕРОВ…"
		a.prog.Text = "Проверка драйверов…"
		a.mu.Unlock()
		a.changed()
		_, ok := a.scanDriverList()
		a.mu.Lock()
		p, d := a.countUpdates()
		a.mu.Unlock()
		kind := "ok"
		msg := fmt.Sprintf("ПРОВЕРКА ЗАВЕРШЕНА — ПРОГРАММ: %d, ДРАЙВЕРОВ: %d", p, d)
		if !ok {
			kind = "error"
			msg += " · ЦЕНТР ОБНОВЛЕНИЯ WINDOWS НЕДОСТУПЕН"
		}
		a.end(kind, msg)
	}()
	return nil
}

// ------------------------------------------------------------------ закрепление ---
func (a *App) togglePins(tab string, keys []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, k := range keys {
		if tab == "drivers" {
			if _, ok := a.set.DrvPins[k]; ok {
				delete(a.set.DrvPins, k)
			} else if d, ok := a.findDriver(k); ok {
				a.set.DrvPins[k] = Pin{d.Name, d.Version}
			}
		} else {
			if _, ok := a.set.Pins[k]; ok {
				delete(a.set.Pins, k)
			} else if p, ok := a.findProgram(k); ok {
				a.set.Pins[k] = Pin{p.Name, p.Version}
			}
		}
	}
	a.save()
	go a.changed()
}

func (a *App) findProgram(key string) (Program, bool) {
	for _, p := range a.programs {
		if p.Key() == key {
			return p, true
		}
	}
	return Program{}, false
}

func (a *App) findDriver(key string) (Driver, bool) {
	for _, d := range a.drivers {
		if d.Key() == key {
			return d, true
		}
	}
	return Driver{}, false
}

// -------------------------------------------------------------------- история ---
func (a *App) addHistory(h HistEntry) {
	a.mu.Lock()
	if len(h.Log) > 60 {
		h.Log = h.Log[len(h.Log)-60:]
	}
	a.set.History = append(a.set.History, h)
	if len(a.set.History) > 200 {
		a.set.History = a.set.History[len(a.set.History)-200:]
	}
	a.applyResult(h)
	if h.OK && h.Kind == "program" {
		delete(a.set.Failed, norm(h.Name)) // успех снимает пометку «не удалось»
	}
	a.set.Cache, a.set.DrvCache = a.programs, a.drivers
	a.save()
	a.mu.Unlock()
	a.changed()
}

// applyResult сразу отражает результат в списках (до повторной проверки). Вызывать под a.mu.
func (a *App) applyResult(h HistEntry) {
	if !h.OK || (h.Verification != "" && h.Verification != "verified") {
		return
	}
	if h.Kind == "driver" {
		for i := range a.drivers {
			d := &a.drivers[i]
			if (h.Extra["device_id"] != "" && d.DeviceID == h.Extra["device_id"]) || d.Name == h.Name {
				if h.To != "" {
					d.Version = h.To
				}
				d.Available, d.UID, d.Status = "", "", "ok"
				d.Missing, d.Problem, d.ProblemText = false, 0, "" // драйвер для устройства установлен
				return
			}
		}
		return
	}
	for i := range a.programs {
		p := &a.programs[i]
		if p.Name != h.Name {
			continue
		}
		if h.Action == "update" {
			if h.To != "" {
				p.Version = h.To
			}
			p.Available, p.Status = "", "ok"
		} else { // откат: новая версия снова считается доступной
			p.Version, p.Available, p.Status = h.To, h.From, "update"
		}
		return
	}
}

func (a *App) historyLog(i int) ([]string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i < 0 || i >= len(a.set.History) {
		return nil, false
	}
	if a.set.History[i].Log == nil {
		return []string{}, true
	}
	return a.set.History[i].Log, true
}

// -------------------------------------------------------------------- снимок ---
type ProgramView struct {
	Program
	Key       string `json:"key"`
	Pinned    bool   `json:"pinned"`
	Updatable bool   `json:"updatable"`
	Failed    string `json:"failed,omitempty"` // причина прошлой неудачи (для этой же доступной версии)
	FailCode  string `json:"fail_code,omitempty"`
	FailPath  string `json:"fail_path,omitempty"` // папка со скачанным установщиком
}

type DriverView struct {
	Driver
	Key       string `json:"key"`
	Pinned    bool   `json:"pinned"`
	Updatable bool   `json:"updatable"`
}

type HistView struct {
	Index        int    `json:"index"`
	Time         string `json:"time"`
	Name         string `json:"name"`
	Action       string `json:"action"`
	Kind         string `json:"kind"`
	From         string `json:"from"`
	To           string `json:"to"`
	OK           bool   `json:"ok"`
	HasLog       bool   `json:"has_log"`
	JID          string `json:"jid"`
	Backup       bool   `json:"backup"`
	Verification string `json:"verification,omitempty"`
	Observed     string `json:"observed,omitempty"`
	Reboot       bool   `json:"reboot,omitempty"`
}

func (a *App) snapshot() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	progs := make([]ProgramView, 0, len(a.programs))
	for _, p := range a.programs {
		_, pin := a.set.Pins[p.Key()]
		v := ProgramView{Program: p, Key: p.Key(), Pinned: pin, Updatable: a.updatableP(p)}
		if f, bad := a.set.Failed[p.Key()]; bad && f.Available == p.Available && p.Status == "update" {
			v.Failed, v.FailCode = f.Reason, f.Code
			if f.Path != "" {
				if st, err := os.Stat(f.Path); err == nil && st.IsDir() {
					v.FailPath = f.Path
				}
			}
		}
		progs = append(progs, v)
	}
	drvs := make([]DriverView, 0, len(a.drivers))
	for _, d := range a.drivers {
		_, pin := a.set.DrvPins[d.Key()]
		drvs = append(drvs, DriverView{d, d.Key(), pin, a.updatableD(d)})
	}
	hist := make([]HistView, 0, len(a.set.History))
	for i, h := range a.set.History {
		hist = append(hist, HistView{i, h.Time, h.Name, h.Action, h.Kind, h.From, h.To, h.OK, len(h.Log) > 0, h.JID, h.Extra["backup"] != "", h.Verification, h.Observed, h.Reboot})
	}
	sort.SliceStable(hist, func(i, j int) bool { return hist[i].Index > hist[j].Index })
	var task any
	if a.task != nil {
		task = a.task
	}
	return map[string]any{
		"version": Version, "app": AppName, "admin": a.admin, "tools": a.tools,
		"task": task, "status": map[string]string{"kind": a.status.Kind, "text": a.status.Text},
		"progress": map[string]any{"done": a.prog.Done, "total": a.prog.Total, "text": a.prog.Text},
		"programs": progs, "drivers": drvs, "wu_ok": a.wuOK, "history": hist,
		"cache_time": a.set.CacheTime, "drv_cache_time": a.set.DrvCacheTime,
		"settings": map[string]any{
			"close_mode": a.set.CloseMode, "sources": a.set.Sources, "drivers": a.set.Drivers,
			"idle_seconds": a.set.IdleSeconds, "driver_idle_seconds": a.set.DriverIdleSeconds,
		},
		"data_dir": a.dir, "ui": a.set.UI,
	}
}

// exeBaseName нужен для исключения самой программы из списка закрываемых процессов.
func exeBaseName() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Base(exe)
}

// markFailed запоминает неудачную попытку: до выхода новой версии программа не попадает в «Обновить все».
func (a *App) markFailed(p Program, reason, code, path string) {
	a.mu.Lock()
	a.set.Failed[p.Key()] = FailRec{Available: p.Available, Reason: reason, Code: code, Path: path, Time: time.Now().Format("02.01.2006 15:04")}
	a.save()
	a.mu.Unlock()
}

func (a *App) clearFailed(keys []string) {
	a.mu.Lock()
	for _, k := range keys {
		delete(a.set.Failed, k)
	}
	a.save()
	a.mu.Unlock()
	a.changed()
}
