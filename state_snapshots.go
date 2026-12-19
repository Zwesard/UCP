package main

import (
	"fmt"
	"sort"
	"time"
)

type StateItem struct {
	Kind    string `json:"kind"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

type StateSnapshot struct {
	ID    string      `json:"id"`
	Time  string      `json:"time"`
	Label string      `json:"label"`
	Items []StateItem `json:"items"`
}

type StateChange struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Change string `json:"change"`
	From   string `json:"from"`
	To     string `json:"to"`
}

func stateItems(ps []Program, ds []Driver) []StateItem {
	out := make([]StateItem, 0, len(ps)+len(ds))
	for _, p := range ps {
		out = append(out, StateItem{"program", p.Key(), p.Name, p.Version})
	}
	for _, d := range ds {
		out = append(out, StateItem{"driver", d.Key(), d.Name, d.Version})
	}
	return out
}

func diffStates(before, after []StateItem) []StateChange {
	old := map[string]StateItem{}
	for _, x := range before {
		old[x.Kind+":"+x.Key] = x
	}
	out := []StateChange{}
	for _, x := range after {
		k := x.Kind + ":" + x.Key
		y, ok := old[k]
		if !ok {
			out = append(out, StateChange{x.Kind, x.Name, "added", "", x.Version})
		} else if y.Version != x.Version {
			out = append(out, StateChange{x.Kind, x.Name, "changed", y.Version, x.Version})
		}
		delete(old, k)
	}
	for _, x := range old {
		out = append(out, StateChange{x.Kind, x.Name, "removed", x.Version, ""})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// saveStateSnapshot must be called with a.mu held.
func (a *App) saveStateSnapshot(label string, ps []Program, ds []Driver) {
	now := time.Now()
	s := StateSnapshot{ID: fmt.Sprint(now.UnixNano()), Time: now.Format(time.RFC3339), Label: label, Items: stateItems(ps, ds)}
	a.set.Snapshots = append(a.set.Snapshots, s)
	if len(a.set.Snapshots) > 10 {
		a.set.Snapshots = a.set.Snapshots[len(a.set.Snapshots)-10:]
	}
	a.save()
}

// collectState reads installed software and device inventory. Avoid recording an
// empty inventory after a failed scan as a mass removal.
func (a *App) collectState(label string) error {
	a.mu.Lock()
	sources := map[string]bool{}
	for k, v := range a.set.Sources {
		sources[k] = v
	}
	ps, ds := a.programs, a.drivers
	a.mu.Unlock()
	if !scanDemo {
		ps = scanPrograms(sources, a.globalLog, NewDiag())
		ds = driverInventory(NewDiag())
		if len(ps) == 0 || len(ds) == 0 {
			return fmt.Errorf("Не удалось получить полный список программ и драйверов")
		}
	}
	a.mu.Lock()
	a.saveStateSnapshot(label, ps, ds)
	a.mu.Unlock()
	a.changed()
	return nil
}

func (a *App) startSnapshot() error {
	_, err := a.begin("snapshot", "Создание снимка состояния…", false)
	if err != nil {
		return err
	}
	a.changed()
	go func() {
		if err := a.collectState("Вручную"); err != nil {
			a.end("error", err.Error())
			return
		}
		a.end("ok", "СНИМОК СОХРАНЁН")
	}()
	return nil
}
