package main

import (
	"fmt"
	"time"
)

type PlanItem struct {
	Kind      string   `json:"kind"`
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Source    string   `json:"source"`
	Risk      string   `json:"risk"`
	Processes []string `json:"processes"`
	Reboot    bool     `json:"reboot"`
	Default   bool     `json:"default"`
	Warning   string   `json:"warning,omitempty"`
}

// updatePlan uses the same eligibility and risk information as the update actions.
func (a *App) updatePlan() []PlanItem {
	a.mu.Lock()
	items := []PlanItem{}
	keys := []string{}
	for _, p := range a.programs {
		if !a.updatableP(p) {
			continue
		}
		v := PlanItem{Kind: "program", Key: p.Key(), Name: p.Name, From: p.Version, To: p.Available, Source: p.Source, Risk: "unknown", Processes: []string{}, Default: true}
		if f, ok := a.set.Failed[p.Key()]; ok && f.Available == p.Available {
			v.Default = false
			v.Warning = "Предыдущая попытка не удалась"
		}
		items = append(items, v)
		keys = append(keys, p.Key())
	}
	for _, d := range a.drivers {
		if !a.updatableD(d) {
			continue
		}
		risk := d.Risk
		if risk == "" {
			risk = driverRisk(d.Cls)
		}
		v := PlanItem{Kind: "driver", Key: d.Key(), Name: d.Name, From: d.Version, To: d.Available, Source: srcOfDriver(d), Risk: risk, Reboot: d.Reboot, Processes: []string{}, Default: true}
		if risk == "high" && a.set.Drivers.SkipHighRisk {
			v.Default = false
			v.Warning = "Критичный драйвер"
		}
		items = append(items, v)
	}
	a.mu.Unlock()
	found := map[string][]string{}
	if len(keys) > 0 {
		for _, p := range a.precheck(keys) {
			found[p.Key] = p.Procs
		}
	}
	for i := range items {
		if p := found[items[i].Key]; items[i].Kind == "program" && len(p) > 0 {
			items[i].Processes = p
		}
	}
	return items
}

type PlanChoice struct {
	Kind  string `json:"kind"`
	Key   string `json:"key"`
	Close bool   `json:"close"`
}

// Resolve choices against current state immediately before starting. Ignore duplicates.
func (a *App) resolvePlan(choices []PlanChoice) ([]ProgJob, []DrvJob, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ps []ProgJob
	var ds []DrvJob
	seen := map[string]bool{}
	for _, c := range choices {
		id := c.Kind + ":" + c.Key
		if seen[id] {
			continue
		}
		seen[id] = true
		switch c.Kind {
		case "program":
			p, ok := a.findProgram(c.Key)
			if !ok || !a.updatableP(p) {
				return nil, nil, fmt.Errorf("План устарел: %s", c.Key)
			}
			ps = append(ps, ProgJob{Item: p, Action: "update", Close: c.Close && a.set.CloseMode != "never"})
		case "driver":
			d, ok := a.findDriver(c.Key)
			if !ok || !a.updatableD(d) {
				return nil, nil, fmt.Errorf("План устарел: %s", c.Key)
			}
			ds = append(ds, DrvJob{Item: d, Action: "update"})
		default:
			return nil, nil, fmt.Errorf("Неизвестный тип обновления")
		}
	}
	if len(ps)+len(ds) == 0 {
		return nil, nil, fmt.Errorf("Выберите обновления")
	}
	return ps, ds, nil
}

func (a *App) startPlan(choices []PlanChoice) error {
	ps, ds, err := a.resolvePlan(choices)
	if err != nil {
		return err
	}
	ctx, err := a.begin("update_plan", "Выполнение плана обновлений…", true)
	if err != nil {
		return err
	}
	a.changed()
	go func() {
		if err := a.collectState("До плана"); err != nil {
			a.globalLog("⚠ Снимок не создан: " + err.Error())
		}
		reboot := false
		if len(ps) > 0 {
			reboot = a.runProgramJobs(ctx, ps, true)
		}
		if len(ds) > 0 && ctx.Err() == nil {
			r := a.runDriverJobs(ctx, ds, true)
			reboot = reboot || r
		}
		if ctx.Err() != nil {
			if reboot {
				a.emit(Event{T: "reboot"})
			}
			a.end("idle", "ОСТАНОВЛЕНО ПОЛЬЗОВАТЕЛЕМ")
			return
		}
		if reboot {
			a.emit(Event{T: "reboot"})
		}
		// Refresh inventories without allowing the two scans to race for the task slot.
		a.refreshAfterPlan()
	}()
	return nil
}

func (a *App) refreshAfterPlan() {
	a.mu.Lock()
	sources := map[string]bool{}
	for k, v := range a.set.Sources {
		sources[k] = v
	}
	hide := a.set.Drivers.HideInbox
	catalog := a.set.Drivers.Catalog
	a.mu.Unlock()
	if scanDemo {
		a.mu.Lock()
		a.saveStateSnapshot("После плана", a.programs, a.drivers)
		a.mu.Unlock()
		a.end("ok", "ПЛАН ЗАВЕРШЁН")
		return
	}
	ps := scanPrograms(sources, a.globalLog, NewDiag())
	var cat *catalogClient
	if catalog {
		cat = newCatalogClient()
	}
	ds, wu := scanDrivers(a.globalLog, hide, 420*time.Second, NewDiag(), cat)
	// Use the same unfiltered device inventory as the initial snapshot.
	inventory := driverInventory(NewDiag())
	a.mu.Lock()
	a.programs, a.drivers, a.wuOK = ps, ds, wu
	a.set.Cache, a.set.DrvCache = ps, ds
	a.set.CacheTime = time.Now().Format("02.01.2006 15:04")
	a.set.DrvCacheTime = a.set.CacheTime
	if len(ps) > 0 && len(inventory) > 0 {
		a.saveStateSnapshot("После плана", ps, inventory)
	}
	a.save()
	a.mu.Unlock()
	a.end("ok", "ПЛАН ЗАВЕРШЁН")
}
