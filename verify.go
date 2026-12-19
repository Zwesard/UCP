package main

import "fmt"

// Verification reports what the inventory actually observed after an installer exits.
type Verification struct {
	Status   string
	Observed string
	Reboot   bool
}

func compareInstalled(target, observed string, reboot bool) Verification {
	v := Verification{Status: "unknown", Observed: observed, Reboot: reboot}
	if target == "" || observed == "" {
		return v
	}
	if target == observed {
		v.Status = "verified"
	} else if reboot {
		v.Status = "pending"
	} else {
		v.Status = "mismatch"
	}
	return v
}

func verifyProgram(p Program, target string, reboot bool) Verification {
	if demoMode {
		return compareInstalled(target, target, reboot)
	}
	var rows []pkg
	d := NewDiag()
	switch p.Source {
	case "winget", "msstore":
		rows = wingetInstalled(d)
	case "choco":
		rows = chocoInstalled(d)
	case "scoop":
		rows = scoopInstalled(d)
	}
	for _, row := range rows {
		if row.ID == p.ID && row.Source == p.Source {
			return compareInstalled(target, row.Version, reboot)
		}
	}
	for name, row := range readInstalledFn() {
		if norm(name) == norm(p.Name) {
			return compareInstalled(target, row.Version, reboot)
		}
	}
	return compareInstalled(target, "", reboot)
}

func verifyDriver(d Driver, target string, reboot bool) Verification {
	if demoMode {
		return compareInstalled(target, target, reboot)
	}
	if d.DeviceID != "" {
		for _, row := range driverInventory(NewDiag()) {
			if norm(row.DeviceID) == norm(d.DeviceID) {
				return compareInstalled(target, row.Version, reboot)
			}
		}
	}
	return compareInstalled(target, "", reboot)
}

func verificationText(v Verification) string {
	switch v.Status {
	case "verified":
		return "   ✔ Версия подтверждена: " + v.Observed
	case "pending":
		return "   ℹ После перезагрузки проверьте версию. Сейчас: " + v.Observed
	case "mismatch":
		return "   ⚠ Версия отличается от ожидаемой: " + v.Observed
	default:
		return "   ⚠ Не удалось подтвердить установленную версию"
	}
}

func (a *App) startVerification(index int) error {
	a.mu.Lock()
	if index < 0 || index >= len(a.set.History) {
		a.mu.Unlock()
		return fmt.Errorf("Запись не найдена")
	}
	h := a.set.History[index]
	a.mu.Unlock()
	if !h.OK {
		return fmt.Errorf("Установка не завершена")
	}
	_, err := a.begin("verify", "Проверка установленной версии…", false)
	if err != nil {
		return err
	}
	a.changed()
	go func() {
		var v Verification
		if h.Kind == "driver" {
			v = verifyDriver(Driver{DeviceID: h.Extra["device_id"]}, h.To, h.Reboot)
		} else {
			v = verifyProgram(Program{Name: h.Name, ID: h.ID, Source: h.Source}, h.To, h.Reboot)
		}
		a.mu.Lock()
		if index < len(a.set.History) && a.set.History[index].JID == h.JID {
			entry := &a.set.History[index]
			entry.Verification, entry.Observed = v.Status, v.Observed
			if v.Status == "verified" {
				entry.Reboot = false
			}
			a.save()
		}
		a.mu.Unlock()
		a.globalLog(verificationText(v))
		a.end("ok", "ПРОВЕРКА ЗАВЕРШЕНА")
	}()
	return nil
}
