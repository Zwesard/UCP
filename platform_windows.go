//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const createNoWindow = 0x08000000

type RegApp struct{ Version, Publisher, Location string }

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	procGetProcessIoCounters = kernel32.NewProc("GetProcessIoCounters")
	procIsUserAnAdmin        = shell32.NewProc("IsUserAnAdmin")
	procShellExecuteW        = shell32.NewProc("ShellExecuteW")
)

var defaultSampler = activitySample

func prepCmd(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	prepCmd(c)
	return c
}

func killTree(pid int)      { _ = hidden("taskkill", "/PID", itoa(pid), "/T", "/F").Run() }
func gracefulClose(pid int) { _ = hidden("taskkill", "/PID", itoa(pid)).Run() }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func isAdmin() bool {
	r, _, _ := procIsUserAnAdmin.Call()
	return r != 0
}

func shellExecute(verb, file, params string) bool {
	v, _ := syscall.UTF16PtrFromString(verb)
	f, _ := syscall.UTF16PtrFromString(file)
	p, _ := syscall.UTF16PtrFromString(params)
	r, _, _ := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(f)),
		uintptr(unsafe.Pointer(p)), 0, 1)
	return r > 32
}

func relaunchAsAdmin(args []string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return shellExecute("runas", exe, strings.Join(args, " "))
}

func openTarget(t string) error {
	if !shellExecute("open", t, "") {
		return os.ErrInvalid
	}
	return nil
}

func rebootSystem() error {
	return hidden("shutdown", "/r", "/t", "15", "/c", "Update Checker: установка драйверов").Run()
}

func findBrowser() string {
	var roots []string
	for _, e := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		if v := os.Getenv(e); v != "" {
			roots = append(roots, v)
		}
	}
	for _, rel := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
		for _, r := range roots {
			p := filepath.Join(r, rel)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- процессы ---
type procEntry struct {
	PID, PPID int
	Name      string
}

func snapshotProcs() []procEntry {
	h, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(h)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if syscall.Process32First(h, &pe) != nil {
		return nil
	}
	var out []procEntry
	for {
		out = append(out, procEntry{int(pe.ProcessID), int(pe.ParentProcessID), syscall.UTF16ToString(pe.ExeFile[:])})
		if syscall.Process32Next(h, &pe) != nil {
			break
		}
	}
	return out
}

func pidAlive(pid int) bool {
	for _, p := range snapshotProcs() {
		if p.PID == pid {
			return true
		}
	}
	return false
}

type ioCounters struct{ ReadOps, WriteOps, OtherOps, ReadBytes, WriteBytes, OtherBytes uint64 }

func ft(f syscall.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }

// activitySample суммирует время процессора (мс) и ввод-вывод (байт) у дерева процессов команды
// и у всех msiexec.exe (реальную работу MSI-установщика выполняет служба Windows Installer).
func activitySample(root int) (uint64, uint64) {
	procs := snapshotProcs()
	children := map[int][]int{}
	var extra []int
	for _, p := range procs {
		children[p.PPID] = append(children[p.PPID], p.PID)
		if strings.EqualFold(p.Name, "msiexec.exe") {
			extra = append(extra, p.PID)
		}
	}
	seen := map[int]bool{root: true}
	queue := []int{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if !seen[ch] {
				seen[ch] = true
				queue = append(queue, ch)
			}
		}
	}
	for _, pid := range extra {
		seen[pid] = true
	}
	var cpu, io uint64
	for pid := range seen {
		h, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
		if err != nil {
			continue
		}
		var c, e, k, u syscall.Filetime
		if syscall.GetProcessTimes(h, &c, &e, &k, &u) == nil {
			cpu += (ft(k) + ft(u)) / 10000 // 100 нс -> мс
		}
		var ic ioCounters
		if r, _, _ := procGetProcessIoCounters.Call(uintptr(h), uintptr(unsafe.Pointer(&ic))); r != 0 {
			io += ic.ReadBytes + ic.WriteBytes + ic.OtherBytes
		}
		syscall.CloseHandle(h)
	}
	return cpu, io
}

// ----------------------------------------------------------------- реестр ---
const (
	hkeyLocalMachine = syscall.Handle(0x80000002)
	hkeyCurrentUser  = syscall.Handle(0x80000001)
	keyRead          = 0x20019
	keyWow64_64      = 0x0100
)

func regOpen(root syscall.Handle, path string, flags uint32) (syscall.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(root, p, 0, keyRead|flags, &h); err != nil {
		return 0, err
	}
	return h, nil
}

func regSubkeys(h syscall.Handle) []string {
	var out []string
	for i := uint32(0); ; i++ {
		buf := make([]uint16, 512)
		n := uint32(len(buf))
		if err := syscall.RegEnumKeyEx(h, i, &buf[0], &n, nil, nil, nil, nil); err != nil {
			if err == syscall.Errno(259) { // ERROR_NO_MORE_ITEMS
				break
			}
			if err == syscall.Errno(234) { // ERROR_MORE_DATA — пропускаем слишком длинное имя
				continue
			}
			break
		}
		out = append(out, syscall.UTF16ToString(buf[:n]))
	}
	return out
}

func regValue(h syscall.Handle, name string) string {
	np, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	size := uint32(2048)
	for try := 0; try < 3; try++ {
		buf := make([]byte, size)
		n := size
		var typ uint32
		err := syscall.RegQueryValueEx(h, np, nil, &typ, &buf[0], &n)
		if err == syscall.Errno(234) {
			size = n + 2
			continue
		}
		if err != nil {
			return ""
		}
		switch typ {
		case 1, 2: // REG_SZ, REG_EXPAND_SZ
			u := make([]uint16, 0, n/2)
			for i := 0; i+1 < int(n); i += 2 {
				u = append(u, uint16(buf[i])|uint16(buf[i+1])<<8)
			}
			return strings.TrimSpace(syscall.UTF16ToString(u))
		case 4: // REG_DWORD
			if n >= 4 {
				return itoa(int(uint32(buf[0]) | uint32(buf[1])<<8 | uint32(buf[2])<<16 | uint32(buf[3])<<24))
			}
		}
		return ""
	}
	return ""
}

func readInstalled() map[string]RegApp {
	result := map[string]RegApp{}
	type src struct {
		root  syscall.Handle
		path  string
		flags uint32
	}
	const base = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	const base32 = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`
	for _, s := range []src{{hkeyLocalMachine, base, keyWow64_64}, {hkeyLocalMachine, base32, 0}, {hkeyCurrentUser, base, 0}} {
		h, err := regOpen(s.root, s.path, s.flags)
		if err != nil {
			continue
		}
		for _, sub := range regSubkeys(h) {
			k, err := regOpen(h, sub, 0)
			if err != nil {
				continue
			}
			name := regValue(k, "DisplayName")
			if name != "" && regValue(k, "SystemComponent") != "1" && regValue(k, "ParentKeyName") == "" && !isHotfix(name) {
				loc := strings.Trim(regValue(k, "InstallLocation"), `"`)
				if loc == "" {
					icon := strings.Trim(strings.SplitN(regValue(k, "DisplayIcon"), ",", 2)[0], `"`)
					if strings.HasSuffix(strings.ToLower(icon), ".exe") {
						loc = filepath.Dir(icon)
					}
				}
				if _, dup := result[name]; !dup {
					result[name] = RegApp{regValue(k, "DisplayVersion"), regValue(k, "Publisher"), loc}
				}
			}
			syscall.RegCloseKey(k)
		}
		syscall.RegCloseKey(h)
	}
	return result
}

func policyDriversBlocked() bool {
	h, err := regOpen(hkeyLocalMachine, `SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate`, 0)
	if err != nil {
		return false
	}
	defer syscall.RegCloseKey(h)
	return regValue(h, "ExcludeWUDriversInQualityUpdate") == "1"
}

// windowsBuild читает номер сборки Windows из реестра (0 — не удалось).
func windowsBuild() int {
	h, err := regOpen(hkeyLocalMachine, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, 0)
	if err != nil {
		return 0
	}
	defer syscall.RegCloseKey(h)
	n := 0
	for _, c := range regValue(h, "CurrentBuildNumber") {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
