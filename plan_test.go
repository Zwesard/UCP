package main

import (
	"reflect"
	"testing"
)

func TestPlanEligibilityAndChoices(t *testing.T) {
	old := listProcessesFn
	listProcessesFn = func(*Diag) []procInfo { return nil }
	t.Cleanup(func() { listProcessesFn = old })
	a := &App{set: defaultSettings()}
	a.programs = []Program{
		{Name: "App", ID: "app", Source: "winget", Version: "1", Available: "2", Status: "update"},
		{Name: "Pinned", ID: "pin", Status: "update"},
		{Name: "Failed", ID: "fail", Available: "3", Status: "update"},
	}
	a.set.Pins["pinned"] = Pin{Name: "Pinned"}
	a.set.Failed["failed"] = FailRec{Available: "3"}
	a.drivers = []Driver{{Name: "Storage", DeviceID: "dev", UID: "uid", Cls: "system", Status: "update", Available: "2"}}
	items := a.updatePlan()
	if len(items) != 3 || !items[0].Default || items[1].Default || items[2].Default || items[2].Risk != "high" {
		t.Fatalf("unexpected plan: %+v", items)
	}
	ps, ds, err := a.resolvePlan([]PlanChoice{{Kind: "program", Key: "app", Close: true}, {Kind: "program", Key: "app"}, {Kind: "driver", Key: a.drivers[0].Key()}})
	if err != nil || len(ps) != 1 || !ps[0].Close || len(ds) != 1 {
		t.Fatalf("%v %v %v", ps, ds, err)
	}
	if _, _, err = a.resolvePlan([]PlanChoice{{Kind: "program", Key: "pinned"}}); err == nil {
		t.Fatal("pinned item accepted")
	}
	if _, _, err = a.resolvePlan([]PlanChoice{{Kind: "other", Key: "app"}}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestStateDiff(t *testing.T) {
	before := []StateItem{{"program", "a", "A", "1"}, {"driver", "b", "B", "1"}, {"program", "c", "C", "1"}}
	after := []StateItem{{"program", "a", "A", "2"}, {"driver", "b", "B", "1"}, {"program", "d", "D", "1"}}
	want := []StateChange{{"program", "A", "changed", "1", "2"}, {"program", "C", "removed", "1", ""}, {"program", "D", "added", "", "1"}}
	if got := diffStates(before, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestVerificationAndReboot(t *testing.T) {
	for _, tc := range []struct {
		target, observed string
		reboot           bool
		status           string
	}{
		{"2", "2", false, "verified"}, {"2", "1", true, "pending"}, {"2", "1", false, "mismatch"}, {"2", "", true, "unknown"},
	} {
		v := compareInstalled(tc.target, tc.observed, tc.reboot)
		if v.Status != tc.status || v.Reboot != tc.reboot {
			t.Fatalf("%+v", v)
		}
	}
	o := judge(RunResult{Code: 3010}, func(string) {}, nil)
	if !o.OK || !o.Reboot {
		t.Fatalf("%+v", o)
	}
}
