package main

import (
	"bytes"
	"embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	app      *App
	token    string
	port     int
	lastPing atomic.Int64
	pings    atomic.Int64
	started  time.Time
	quit     chan struct{}
	mux      *http.ServeMux
}

func NewServer(a *App, token string, port int) *Server {
	s := &Server{app: a, token: token, port: port, started: time.Now(), quit: make(chan struct{}), mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.mux }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}
func okJSON(w http.ResponseWriter, extra map[string]any) {
	m := map[string]any{"ok": true}
	for k, v := range extra {
		m[k] = v
	}
	writeJSON(w, 200, m)
}

func readBody(r *http.Request, v any) bool {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return false
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	return json.Unmarshal(b, v) == nil
}

// guard: запросы только с localhost-хоста и с токеном сеанса (защита от чужих сайтов и DNS rebinding).
func (s *Server) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || (host != "127.0.0.1" && host != "localhost") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		t := r.Header.Get("X-Token")
		if t == "" {
			t = r.URL.Query().Get("t")
		}
		if t != s.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /{$}", s.index)
	m.HandleFunc("GET /app.css", s.static("web/app.css", "text/css; charset=utf-8"))
	m.HandleFunc("GET /app.js", s.static("web/app.js", "application/javascript; charset=utf-8"))
	m.HandleFunc("GET /favicon.svg", s.static("web/favicon.svg", "image/svg+xml"))
	g := s.guard
	m.HandleFunc("GET /api/state", g(func(w http.ResponseWriter, r *http.Request) {
		st := s.app.snapshot()
		st["pings"], st["clients"] = s.pings.Load(), s.app.clientCount() // для диагностики связи окна с программой
		writeJSON(w, 200, st)
	}))
	m.HandleFunc("GET /api/events", g(s.events))
	m.HandleFunc("POST /api/ping", g(func(w http.ResponseWriter, r *http.Request) {
		s.lastPing.Store(time.Now().UnixNano())
		s.pings.Add(1)
		okJSON(w, nil)
	}))
	m.HandleFunc("POST /api/scan/programs", g(s.run(func(r *http.Request) error { return s.app.startScanPrograms() })))
	m.HandleFunc("POST /api/scan/drivers", g(s.run(func(r *http.Request) error { return s.app.startScanDrivers() })))
	m.HandleFunc("POST /api/stop", g(func(w http.ResponseWriter, r *http.Request) { okJSON(w, map[string]any{"stopped": s.app.stop()}) }))
	m.HandleFunc("POST /api/programs/precheck", g(s.precheck))
	m.HandleFunc("GET /api/plan", g(func(w http.ResponseWriter, r *http.Request) {
		okJSON(w, map[string]any{"items": s.app.updatePlan()})
	}))
	m.HandleFunc("POST /api/plan", g(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Choices []PlanChoice `json:"choices"`
		}
		if !readBody(r, &req) {
			fail(w, 400, "bad request")
			return
		}
		if err := s.app.startPlan(req.Choices); err != nil {
			fail(w, 409, err.Error())
			return
		}
		okJSON(w, nil)
	}))
	m.HandleFunc("POST /api/snapshots", g(s.run(func(r *http.Request) error { return s.app.startSnapshot() })))
	m.HandleFunc("GET /api/snapshots", g(func(w http.ResponseWriter, r *http.Request) {
		s.app.mu.Lock()
		defer s.app.mu.Unlock()
		ss := s.app.set.Snapshots
		if from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to"); from != "" && to != "" {
			var a, b *StateSnapshot
			for i := range ss {
				if ss[i].ID == from {
					a = &ss[i]
				}
				if ss[i].ID == to {
					b = &ss[i]
				}
			}
			if a == nil || b == nil {
				fail(w, 404, "Снимок не найден")
				return
			}
			okJSON(w, map[string]any{"changes": diffStates(a.Items, b.Items)})
			return
		}
		type summary struct {
			ID    string `json:"id"`
			Time  string `json:"time"`
			Label string `json:"label"`
			Count int    `json:"count"`
		}
		list := []summary{}
		for i := len(ss) - 1; i >= 0; i-- {
			x := ss[i]
			list = append(list, summary{x.ID, x.Time, x.Label, len(x.Items)})
		}
		okJSON(w, map[string]any{"snapshots": list})
	}))
	m.HandleFunc("POST /api/history/verify", g(s.run(func(r *http.Request) error {
		var req keysReq
		if !readBody(r, &req) {
			return fmt.Errorf("bad request")
		}
		return s.app.startVerification(req.Index)
	})))
	m.HandleFunc("POST /api/programs/update", g(s.programsUpdate))
	m.HandleFunc("POST /api/programs/rollback", g(s.programsRollback))
	m.HandleFunc("GET /api/programs/versions", g(s.versions))
	m.HandleFunc("POST /api/programs/pin", g(s.pin("programs")))
	m.HandleFunc("POST /api/programs/open_folder", g(s.openFolder))
	m.HandleFunc("POST /api/programs/web", g(s.programWeb))
	m.HandleFunc("POST /api/programs/open_download", g(s.openDownload))
	m.HandleFunc("POST /api/programs/clear_failed", g(func(w http.ResponseWriter, r *http.Request) {
		var req keysReq
		readBody(r, &req)
		s.app.clearFailed(req.Keys)
		okJSON(w, nil)
	}))
	m.HandleFunc("POST /api/drivers/update", g(s.driversUpdate))
	m.HandleFunc("POST /api/drivers/rollback", g(s.driversRollback))
	m.HandleFunc("POST /api/drivers/pin", g(s.pin("drivers")))
	m.HandleFunc("POST /api/drivers/backup_all", g(s.run(func(r *http.Request) error { return s.app.startBackupAll() })))
	m.HandleFunc("POST /api/drivers/vendor", g(s.vendor))
	m.HandleFunc("POST /api/drivers/open", g(s.driverOpen))
	m.HandleFunc("POST /api/drivers/rescan_hw", g(s.run(func(r *http.Request) error { return s.app.startRescanHardware() })))
	m.HandleFunc("POST /api/settings", g(s.settings))
	m.HandleFunc("POST /api/ui", g(s.uiSizes))
	m.HandleFunc("GET /api/history/log", g(s.historyLog))
	m.HandleFunc("POST /api/history/clear", g(func(w http.ResponseWriter, r *http.Request) {
		s.app.mu.Lock()
		s.app.set.History = nil
		s.app.save()
		s.app.mu.Unlock()
		s.app.changed()
		okJSON(w, nil)
	}))
	m.HandleFunc("GET /api/export.csv", g(s.export))
	m.HandleFunc("POST /api/reboot", g(func(w http.ResponseWriter, r *http.Request) {
		if err := rebootSystem(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		okJSON(w, nil)
	}))
	m.HandleFunc("POST /api/restart_admin", g(func(w http.ResponseWriter, r *http.Request) {
		if !relaunchAsAdmin([]string{"--elevated"}) {
			fail(w, 500, "Запрос прав администратора отклонён")
			return
		}
		okJSON(w, nil)
		go func() { time.Sleep(400 * time.Millisecond); s.requestQuit() }()
	}))
	m.HandleFunc("POST /api/quit", g(func(w http.ResponseWriter, r *http.Request) {
		okJSON(w, nil)
		go func() { time.Sleep(200 * time.Millisecond); s.requestQuit() }()
	}))
}

func (s *Server) requestQuit() {
	defer func() { _ = recover() }() // повторное закрытие канала
	close(s.quit)
}

func (s *Server) run(f func(r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := f(r); err != nil {
			fail(w, 409, err.Error())
			return
		}
		okJSON(w, nil)
	}
}

func (s *Server) static(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := webFS.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(b)
	}
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	b, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.app.mu.Lock()
	ui, _ := json.Marshal(s.app.set.UI) // только числа и булевы значения — безопасно для атрибута
	s.app.mu.Unlock()
	page := strings.NewReplacer("__TOKEN__", s.token, "__VERSION__", Version, "__UI__", string(ui)).Replace(string(b))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	ch := s.app.subscribe()
	defer s.app.unsubscribe(ch)
	fmt.Fprint(w, ": hello\n\n")
	fl.Flush()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case e := <-ch:
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

// ------------------------------------------------------------------ программы ---
type keysReq struct {
	Keys    []string `json:"keys"`
	Key     string   `json:"key"`
	Close   bool     `json:"close"`
	Version string   `json:"version"`
	Index   int      `json:"index"`
}

func (s *Server) precheck(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	if !readBody(r, &req) {
		fail(w, 400, "bad request")
		return
	}
	okJSON(w, map[string]any{"found": s.app.precheck(req.Keys)})
}

func (s *Server) programsUpdate(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	if !readBody(r, &req) {
		fail(w, 400, "bad request")
		return
	}
	var jobs []ProgJob
	s.app.mu.Lock()
	for _, k := range req.Keys {
		if p, ok := s.app.findProgram(k); ok && s.app.updatableP(p) {
			jobs = append(jobs, ProgJob{Item: p, Action: "update", Close: req.Close})
		}
	}
	s.app.mu.Unlock()
	if len(jobs) == 0 {
		fail(w, 400, "Нет программ с доступными обновлениями среди выбранных")
		return
	}
	if err := s.app.startProgramJobs(jobs); err != nil {
		fail(w, 409, err.Error())
		return
	}
	okJSON(w, map[string]any{"count": len(jobs)})
}

func (s *Server) programsRollback(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	if !readBody(r, &req) || strings.TrimSpace(req.Version) == "" {
		fail(w, 400, "Укажите версию")
		return
	}
	s.app.mu.Lock()
	p, ok := s.app.findProgram(req.Key)
	s.app.mu.Unlock()
	if !ok || p.ID == "" || p.Source == "" || p.Source == "msstore" {
		fail(w, 400, "Откат работает для программ из winget, Chocolatey и Scoop")
		return
	}
	if err := s.app.startProgramJobs([]ProgJob{{Item: p, Action: "rollback", Version: strings.TrimSpace(req.Version), Close: req.Close}}); err != nil {
		fail(w, 409, err.Error())
		return
	}
	okJSON(w, nil)
}

func (s *Server) versions(w http.ResponseWriter, r *http.Request) {
	s.app.mu.Lock()
	p, ok := s.app.findProgram(r.URL.Query().Get("key"))
	s.app.mu.Unlock()
	if !ok {
		fail(w, 404, "программа не найдена")
		return
	}
	var vers []string
	if demoMode {
		vers = []string{p.Available, p.Version, "0.9.5", "0.9.0"}
	} else {
		vers = listVersions(NewDiag(), p)
	}
	if vers == nil {
		vers = []string{}
	}
	okJSON(w, map[string]any{"versions": vers})
}

func (s *Server) pin(tab string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req keysReq
		if !readBody(r, &req) {
			fail(w, 400, "bad request")
			return
		}
		s.app.togglePins(tab, req.Keys)
		okJSON(w, nil)
	}
}

func (s *Server) openFolder(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	readBody(r, &req)
	s.app.mu.Lock()
	p, ok := s.app.findProgram(req.Key)
	s.app.mu.Unlock()
	if !ok || p.Location == "" {
		fail(w, 404, "Папка установки этой программы неизвестна")
		return
	}
	if err := openTarget(p.Location); err != nil {
		fail(w, 500, err.Error())
		return
	}
	okJSON(w, nil)
}

// openDownload открывает папку со скачанным установщиком (после неудачи обходного пути).
func (s *Server) openDownload(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	readBody(r, &req)
	s.app.mu.Lock()
	f, ok := s.app.set.Failed[req.Key]
	s.app.mu.Unlock()
	if !ok || f.Path == "" {
		fail(w, 404, "Скачанного установщика для этой программы нет")
		return
	}
	if st, err := os.Stat(f.Path); err != nil || !st.IsDir() {
		fail(w, 404, "Папка с установщиком уже удалена")
		return
	}
	if !demoMode {
		if err := openTarget(f.Path); err != nil {
			fail(w, 500, err.Error())
			return
		}
	}
	s.app.globalLog("📂 Открываю папку с установщиком: " + f.Path)
	okJSON(w, map[string]any{"path": f.Path})
}

// -------------------------------------------------------------------- драйверы ---
func (s *Server) driversUpdate(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	if !readBody(r, &req) {
		fail(w, 400, "bad request")
		return
	}
	var jobs []DrvJob
	s.app.mu.Lock()
	for _, k := range req.Keys {
		if d, ok := s.app.findDriver(k); ok && s.app.updatableD(d) {
			jobs = append(jobs, DrvJob{Item: d, Action: "update"})
		}
	}
	s.app.mu.Unlock()
	if len(jobs) == 0 {
		fail(w, 400, "Нет драйверов с доступными обновлениями среди выбранных")
		return
	}
	if err := s.app.startDriverJobs(jobs); err != nil {
		fail(w, 409, err.Error())
		return
	}
	okJSON(w, map[string]any{"count": len(jobs)})
}

func (s *Server) driversRollback(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	if !readBody(r, &req) {
		fail(w, 400, "bad request")
		return
	}
	s.app.mu.Lock()
	if req.Index < 0 || req.Index >= len(s.app.set.History) {
		s.app.mu.Unlock()
		fail(w, 404, "запись не найдена")
		return
	}
	h := s.app.set.History[req.Index]
	s.app.mu.Unlock()
	if h.Kind != "driver" || h.Action != "update" || !h.OK || h.Extra["device_id"] == "" {
		fail(w, 400, "Откатить можно только успешное обновление драйвера")
		return
	}
	d := Driver{Name: h.Name, Version: h.To, DeviceID: h.Extra["device_id"]}
	s.app.mu.Lock()
	if cur, ok := s.app.findDriver(Driver{DeviceID: h.Extra["device_id"], Name: h.Name}.Key()); ok {
		d = cur
	}
	s.app.mu.Unlock()
	if err := s.app.startDriverJobs([]DrvJob{{Item: d, Action: "rollback", Extra: h.Extra, To: h.From}}); err != nil {
		fail(w, 409, err.Error())
		return
	}
	okJSON(w, nil)
}

func (s *Server) vendor(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	readBody(r, &req)
	s.app.mu.Lock()
	d, ok := s.app.findDriver(req.Key)
	s.app.mu.Unlock()
	if !ok {
		fail(w, 404, "драйвер не найден")
		return
	}
	label, url := vendorLink(d)
	s.app.globalLog("🌐 Открываю: " + label + " — " + url)
	if !demoMode {
		_ = openTarget(url)
	}
	okJSON(w, map[string]any{"label": label, "url": url})
}

// ------------------------------------------------------- настройки / история ---
type settingsPatch struct {
	CloseMode         *string         `json:"close_mode"`
	Sources           map[string]bool `json:"sources"`
	Drivers           *DriverOpts     `json:"drivers"`
	IdleSeconds       *int            `json:"idle_seconds"`
	DriverIdleSeconds *int            `json:"driver_idle_seconds"`
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	var p settingsPatch
	if !readBody(r, &p) {
		fail(w, 400, "bad request")
		return
	}
	a := s.app
	a.mu.Lock()
	if p.CloseMode != nil && (*p.CloseMode == "ask" || *p.CloseMode == "auto" || *p.CloseMode == "never") {
		a.set.CloseMode = *p.CloseMode
	}
	for k, v := range p.Sources {
		if _, known := a.set.Sources[k]; known {
			a.set.Sources[k] = v
		}
	}
	if p.Drivers != nil {
		a.set.Drivers = *p.Drivers
	}
	if p.IdleSeconds != nil && *p.IdleSeconds >= 10 && *p.IdleSeconds <= 3600 {
		a.set.IdleSeconds = *p.IdleSeconds
	}
	if p.DriverIdleSeconds != nil && *p.DriverIdleSeconds >= 30 && *p.DriverIdleSeconds <= 7200 {
		a.set.DriverIdleSeconds = *p.DriverIdleSeconds
	}
	a.save()
	a.mu.Unlock()
	a.changed()
	okJSON(w, nil)
}

func (s *Server) historyLog(w http.ResponseWriter, r *http.Request) {
	var i int
	fmt.Sscanf(r.URL.Query().Get("i"), "%d", &i)
	lines, ok := s.app.historyLog(i)
	if !ok {
		fail(w, 404, "запись не найдена")
		return
	}
	okJSON(w, map[string]any{"lines": lines})
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("tab")
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	cw := csv.NewWriter(&buf)
	cw.Comma = ';'
	a := s.app
	a.mu.Lock()
	if tab == "drivers" {
		_ = cw.Write([]string{"Устройство", "Класс", "Установлен", "Дата", "Доступен", "Риск", "Производитель", "INF", "Статус"})
		for _, d := range a.drivers {
			st := d.Status
			if _, pin := a.set.DrvPins[d.Key()]; pin {
				st = "pinned"
			}
			if d.Status == "missing" {
				st = "missing"
			}
			_ = cw.Write([]string{d.Name, d.Cls, d.Version, d.Date, d.Available, d.Risk, d.Manufacturer, d.Inf, st})
		}
	} else {
		tab = "programs"
		_ = cw.Write([]string{"Программа", "Установлена", "Доступна", "Издатель", "Источник", "ID", "Статус"})
		for _, p := range a.programs {
			st := p.Status
			if _, pin := a.set.Pins[p.Key()]; pin {
				st = "pinned"
			}
			_ = cw.Write([]string{p.Name, p.Version, p.Available, p.Publisher, p.Source, p.ID, st})
		}
	}
	a.mu.Unlock()
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="UpdateChecker-v%s-%s.csv"`, Version, tab))
	_, _ = w.Write(buf.Bytes())
}

type uiPatch struct {
	LogH, DetailsH, WinW, WinH, WinX, WinY *int
	WinPos, WinMax                         *bool
}

func (p *uiPatch) UnmarshalJSON(b []byte) error {
	// Числа принимаем и дробными (размеры при перетаскивании бывают дробными) — округляем.
	var raw struct {
		LogH     *float64 `json:"log_h"`
		DetailsH *float64 `json:"details_h"`
		WinW     *float64 `json:"win_w"`
		WinH     *float64 `json:"win_h"`
		WinX     *float64 `json:"win_x"`
		WinY     *float64 `json:"win_y"`
		WinPos   *bool    `json:"win_pos"`
		WinMax   *bool    `json:"win_max"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	toInt := func(f *float64) *int {
		if f == nil || math.IsNaN(*f) || math.IsInf(*f, 0) || math.Abs(*f) > 1e7 {
			return nil
		}
		n := int(math.Round(*f))
		return &n
	}
	*p = uiPatch{toInt(raw.LogH), toInt(raw.DetailsH), toInt(raw.WinW), toInt(raw.WinH), toInt(raw.WinX), toInt(raw.WinY), raw.WinPos, raw.WinMax}
	return nil
}

func inRange(p *int, lo, hi int) (int, bool) {
	if p == nil || *p < lo || *p > hi {
		return 0, false
	}
	return *p, true
}

// uiSizes сохраняет размеры панелей и окна (значения вне разумных пределов игнорируются).
func (s *Server) uiSizes(w http.ResponseWriter, r *http.Request) {
	var p uiPatch
	if !readBody(r, &p) {
		fail(w, 400, "bad request")
		return
	}
	a := s.app
	a.mu.Lock()
	u := &a.set.UI
	if v, ok := inRange(p.LogH, 60, 3000); ok {
		u.LogH = v
	}
	if v, ok := inRange(p.DetailsH, 90, 3000); ok {
		u.DetailsH = v
	}
	if v, ok := inRange(p.WinW, 600, 12000); ok {
		u.WinW = v
	}
	if v, ok := inRange(p.WinH, 400, 12000); ok {
		u.WinH = v
	}
	if x, ok := inRange(p.WinX, -12000, 20000); ok {
		if y, ok2 := inRange(p.WinY, -12000, 20000); ok2 {
			u.WinX, u.WinY, u.WinPos = x, y, true
		}
	}
	if p.WinMax != nil {
		u.WinMax = *p.WinMax
	}
	a.save()
	a.mu.Unlock() // состояние не рассылаем: размеры не должны перерисовывать интерфейс
	okJSON(w, nil)
}

// programWeb открывает поиск установщика программы (когда автоматическое обновление не удалось).
func (s *Server) programWeb(w http.ResponseWriter, r *http.Request) {
	var req keysReq
	readBody(r, &req)
	s.app.mu.Lock()
	p, ok := s.app.findProgram(req.Key)
	s.app.mu.Unlock()
	if !ok {
		fail(w, 404, "программа не найдена")
		return
	}
	target := "https://www.bing.com/search?q=" + neturl.QueryEscape(p.Name+" скачать последняя версия")
	s.app.globalLog("🌐 Открываю поиск установщика: " + p.Name)
	if !demoMode {
		_ = openTarget(target)
	}
	okJSON(w, map[string]any{"url": target})
}

// driverOpen открывает ссылку для драйвера: search — поиск по ID оборудования, ids — определить устройство,
// vendor — сайт производителя, wu — необязательные обновления в «Параметрах» Windows.
func (s *Server) driverOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key  string `json:"key"`
		Kind string `json:"kind"`
	}
	readBody(r, &req)
	s.app.mu.Lock()
	d, ok := s.app.findDriver(req.Key)
	s.app.mu.Unlock()
	if !ok {
		fail(w, 404, "драйвер не найден")
		return
	}
	var label, target string
	switch req.Kind {
	case "search":
		label = "Поиск по ID оборудования"
		target, _, _, _ = hwLinks(d)
	case "ids":
		label = "Определение устройства по ID"
		_, target, _, _ = hwLinks(d)
	case "vendor":
		if d.Missing {
			_, _, label, target = hwLinks(d)
		}
		if target == "" {
			label, target = vendorLink(d)
		}
	case "wu":
		label, target = "Необязательные обновления Windows", "ms-settings:windowsupdate-optionalupdates"
	default:
		fail(w, 400, "неизвестное действие")
		return
	}
	if target == "" {
		fail(w, 404, "для этого устройства ссылка недоступна (ID оборудования не распознан)")
		return
	}
	s.app.globalLog("🌐 Открываю: " + label + " — " + target)
	if !demoMode {
		_ = openTarget(target)
	}
	okJSON(w, map[string]any{"label": label, "url": target})
}
