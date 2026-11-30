package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Driver — драйвер устройства и (если есть) доступное обновление из Центра обновления Windows.
type Driver struct {
	Name         string `json:"name"`
	Manufacturer string `json:"manufacturer"`
	Cls          string `json:"cls"`
	Version      string `json:"version"`
	Date         string `json:"date"`
	Inf          string `json:"inf"`
	HWID         string `json:"hwid"`
	DeviceID     string `json:"device_id"`
	Provider     string `json:"provider"`
	Available    string `json:"available"`
	AvailDate    string `json:"avail_date"`
	UID          string `json:"uid"`
	Title        string `json:"title"`
	Size         int64  `json:"size"`
	Reboot       bool   `json:"reboot"`
	Status       string `json:"status"` // update | ok
	Risk         string `json:"risk"`   // low | mid | high
}

func (d Driver) Key() string {
	if d.DeviceID != "" {
		return norm(d.DeviceID)
	}
	if d.UID != "" {
		return norm("u" + d.UID)
	}
	return norm("u" + d.Name)
}

var highRisk = map[string]bool{"firmware": true, "system": true, "scsiadapter": true, "hdc": true, "processor": true,
	"securitydevices": true, "computer": true, "smrdevice": true}
var midRisk = map[string]bool{"display": true, "net": true, "bluetooth": true, "usb": true, "media": true, "wpd": true}

func driverRisk(cls string) string {
	c := strings.ToLower(cls)
	switch {
	case highRisk[c]:
		return "high"
	case midRisk[c]:
		return "mid"
	}
	return "low"
}

var classAdvice = map[string]string{
	"display":     "Видеодрайвер. Центр обновления ставит проверенные, но часто более старые версии; самые свежие (для игр и приложений) выходят у NVIDIA / AMD / Intel. Если всё работает, обновлять необязательно.",
	"net":         "Сетевой драйвер. Перед обновлением убедитесь, что есть запасной способ выйти в интернет. Если сеть работает стабильно — лучше не трогать.",
	"media":       "Аудиодрайвер. Обновляйте, только если есть проблемы со звуком.",
	"bluetooth":   "Bluetooth. Обновление помогает при обрывах связи; после него может понадобиться заново подключить устройства.",
	"firmware":    "Прошивка (UEFI/BIOS/ME/контроллеры) — самое рискованное обновление. Подключите питание и не выключайте ПК во время установки.",
	"system":      "Системный драйвер (чипсет, управление питанием). Ставьте по одному, перезагружайтесь после каждого, держите свежую точку восстановления.",
	"scsiadapter": "Контроллер накопителя. Ошибка может помешать загрузке Windows — только с точкой восстановления и копией драйвера.",
	"hdc":         "Контроллер накопителя. Ошибка может помешать загрузке Windows — только с точкой восстановления и копией драйвера.",
	"processor":   "Драйвер процессора/питания. Обновляйте только при рекомендации производителя.",
}

const defaultAdvice = "Обновляйте, если у устройства есть проблема или в обновлении исправлена нужная ошибка; иначе можно подождать."

func driverAdvice(d Driver) string {
	a, ok := classAdvice[strings.ToLower(d.Cls)]
	if !ok {
		a = defaultAdvice
	}
	return a
}

type vendor struct {
	re         *regexp.Regexp
	label, url string
}

var vendors = []vendor{
	{regexp.MustCompile(`nvidia`), "NVIDIA", "https://www.nvidia.com/Download/index.aspx"},
	{regexp.MustCompile(`advanced micro devices|\bamd\b|\bati\b`), "AMD", "https://www.amd.com/en/support"},
	{regexp.MustCompile(`intel`), "Intel (Driver & Support Assistant)", "https://www.intel.com/content/www/us/en/support/detect.html"},
	{regexp.MustCompile(`realtek`), "Realtek", "https://www.realtek.com/Download"},
	{regexp.MustCompile(`qualcomm|atheros`), "Qualcomm", "https://www.qualcomm.com/support"},
	{regexp.MustCompile(`\bdell\b`), "Dell", "https://www.dell.com/support/home"},
	{regexp.MustCompile(`hewlett|\bhp\b`), "HP", "https://support.hp.com/us-en/drivers"},
	{regexp.MustCompile(`lenovo`), "Lenovo", "https://support.lenovo.com/"},
	{regexp.MustCompile(`\basus`), "ASUS", "https://www.asus.com/support/"},
}

func vendorLink(d Driver) (string, string) {
	hay := strings.ToLower(d.Manufacturer + " " + d.Provider + " " + d.Name)
	for _, v := range vendors {
		if v.re.MatchString(hay) {
			return v.label, v.url
		}
	}
	return "Поиск драйвера", "https://www.bing.com/search?q=" + url.QueryEscape(d.Name+" driver")
}

func extractVersion(title string) string {
	f := reVersion.FindAllString(title, -1)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

func isInbox(d Driver) bool {
	c := strings.ToLower(d.Cls)
	return strings.HasPrefix(strings.ToLower(d.Manufacturer), "microsoft") && !reOEM.MatchString(d.Inf) &&
		c != "display" && c != "net" && c != "media" && c != "bluetooth"
}

// --------------------------------------------------------- сценарии PowerShell ---
const inventoryPS = `
$ErrorActionPreference = 'SilentlyContinue'
$list = @()
foreach ($d in (Get-CimInstance Win32_PnPSignedDriver | Where-Object { $_.DeviceName })) {
  $date = ''
  if ($d.DriverDate) { $date = $d.DriverDate.ToString('yyyy-MM-dd') }
  $list += [pscustomobject]@{
    name = [string]$d.DeviceName; manufacturer = [string]$d.Manufacturer; cls = [string]$d.DeviceClass
    version = [string]$d.DriverVersion; date = $date; inf = [string]$d.InfName
    hwid = [string]$d.HardWareID; device_id = [string]$d.DeviceID; provider = [string]$d.DriverProviderName
  }
}
ConvertTo-Json -InputObject @($list) -Compress -Depth 3
`

const updatesPS = `
$ErrorActionPreference = 'Stop'
try {
  $session = New-Object -ComObject Microsoft.Update.Session
  $searcher = $session.CreateUpdateSearcher()
  $result = $searcher.Search("IsInstalled=0 and Type='Driver' and IsHidden=0")
  $list = @()
  foreach ($u in $result.Updates) {
    $date = ''
    try { $date = ([datetime]$u.DriverVerDate).ToString('yyyy-MM-dd') } catch {}
    $ver = ''
    try { $ver = [string]$u.DriverVerVersion } catch {}
    $list += [pscustomobject]@{
      uid = [string]$u.Identity.UpdateID; title = [string]$u.Title; model = [string]$u.DriverModel
      manufacturer = [string]$u.DriverManufacturer; provider = [string]$u.DriverProvider
      cls = [string]$u.DriverClass; hwid = [string]$u.DriverHardwareID; date = $date; ver = $ver
      size = [int64]$u.MaxDownloadSize; reboot = ([int]$u.InstallationBehavior.RebootBehavior -ne 0)
    }
  }
  ConvertTo-Json -InputObject @($list) -Compress -Depth 3
} catch {
  Write-Output ('ERROR:' + $_.Exception.Message)
  exit 1
}
`

const restorePS = `
try {
  $r = Checkpoint-Computer -Description 'Update Checker: драйверы' -RestorePointType MODIFY_SETTINGS -ErrorAction Stop 3>&1
  if ($r) { ($r | Out-String).Trim() }
  Write-Output 'RESULT:OK'
} catch { Write-Output ('WARN:' + $_.Exception.Message) }
`

// installTmpl: загрузка и установка идут через Begin*/End* с опросом прогресса — это даёт строки
// «Загрузка: N%», по которым видно, что процесс жив; при сбое асинхронного API используется синхронный.
const installTmpl = `
$ErrorActionPreference = 'Stop'
function Wait-Wua($job, $label) {
  try {
    $last = -1
    while (-not $job.IsCompleted) {
      Start-Sleep -Seconds 2
      $p = [int]$job.GetProgress().PercentComplete
      if ($p -ne $last) { Write-Output ($label + ': ' + $p + '%'); $last = $p }
    }
  } catch { Write-Output ('i ' + $_.Exception.Message); Start-Sleep -Seconds 1 }
}
try {
  $session = New-Object -ComObject Microsoft.Update.Session
  $r = $session.CreateUpdateSearcher().Search("UpdateID='__UID__'")
  if ($r.Updates.Count -eq 0) { Write-Output 'ERROR: обновление больше не доступно в Центре обновления'; exit 2 }
  $u = $r.Updates.Item(0)
  Write-Output ('Пакет: ' + $u.Title)
  if (-not $u.EulaAccepted) { $u.AcceptEula() }
  $c = New-Object -ComObject Microsoft.Update.UpdateColl
  [void]$c.Add($u)
  Write-Output 'Загрузка драйвера...'
  $d = $session.CreateUpdateDownloader(); $d.Updates = $c
  $job = $null
  try { $job = $d.BeginDownload($null, $null, $null) } catch { $job = $null }
  if ($job) { Wait-Wua $job 'Загрузка'; $dr = $d.EndDownload($job) } else { $dr = $d.Download() }
  if ($dr.ResultCode -ne 2) { Write-Output ('ERROR: загрузка не удалась, код ' + $dr.ResultCode); exit 3 }
  Write-Output 'Установка драйвера...'
  $i = $session.CreateUpdateInstaller(); $i.Updates = $c
  $job = $null
  try { $job = $i.BeginInstall($null, $null, $null) } catch { $job = $null }
  if ($job) { Wait-Wua $job 'Установка'; $ir = $i.EndInstall($job) } else { $ir = $i.Install() }
  Write-Output ('RESULT:' + $ir.ResultCode + ' REBOOT:' + $ir.RebootRequired + ' HRESULT:0x' + ('{0:X8}' -f $ir.HResult))
  if ($ir.ResultCode -eq 2 -or $ir.ResultCode -eq 3) { exit 0 } else { exit 4 }
} catch { Write-Output ('ERROR:' + $_.Exception.Message); exit 1 }
`

const rollbackTmpl = `
$dev = Get-CimInstance Win32_PnPSignedDriver | Where-Object { $_.DeviceID -eq '__DEV__' } | Select-Object -First 1
$cur = $dev.InfName
Write-Output ('Текущий драйвер: ' + $dev.DriverVersion + ' (' + $cur + ')')
if ($cur -and $cur -match '^oem\d+\.inf$' -and $cur -ne '__OLD__') {
  & pnputil.exe /delete-driver $cur /uninstall /force
} else { Write-Output 'Удалять нечего' }
__ADD__
& pnputil.exe /scan-devices
$new = Get-CimInstance Win32_PnPSignedDriver | Where-Object { $_.DeviceID -eq '__DEV__' } | Select-Object -First 1
Write-Output ('Теперь установлен: ' + $new.DriverVersion + ' (' + $new.InfName + ')')
Write-Output 'ROLLBACK:DONE'
`

var reDevID = regexp.MustCompile(`^[\w\\&.\-{}#@() ]+$`)

func installScript(uid string) (string, error) {
	if !reGUID.MatchString(uid) {
		return "", fmt.Errorf("некорректный идентификатор обновления")
	}
	return strings.ReplaceAll(installTmpl, "__UID__", uid), nil
}

func rollbackScript(deviceID, oldInf, backup string) (string, error) {
	if !reDevID.MatchString(deviceID) {
		return "", fmt.Errorf("некорректный идентификатор устройства")
	}
	if oldInf != "" && !reOEM.MatchString(oldInf) {
		oldInf = ""
	}
	if st, err := os.Stat(backup); backup != "" && (err != nil || !st.IsDir() || strings.Contains(backup, "'")) {
		backup = ""
	}
	add := "Write-Output 'Копии нет — Windows выберет предыдущий или встроенный драйвер'"
	if backup != "" {
		add = "& pnputil.exe /add-driver '" + backup + `\*.inf' /install /subdirs`
	}
	if oldInf == "" {
		oldInf = "none"
	}
	r := strings.NewReplacer("__DEV__", deviceID, "__OLD__", oldInf, "__ADD__", add)
	return r.Replace(rollbackTmpl), nil
}

// ------------------------------------------------------------------ чтение ---
type update struct {
	UID, Title, Model, Manufacturer, Provider, Cls, HWID, Date, Ver string
	Size                                                            int64
	Reboot                                                          bool
}

func driverInventory(d *Diag) []Driver {
	out := runText(d, psEnc(inventoryPS), 180*time.Second, "drv inventory")
	data, ok := parseJSONList(out)
	if !ok {
		d.err("не удалось прочитать список драйверов: " + d.head("drv inventory"))
		return nil
	}
	var res []Driver
	for _, m := range data {
		if str(m, "name") == "" {
			continue
		}
		res = append(res, Driver{Name: str(m, "name"), Manufacturer: str(m, "manufacturer"), Cls: str(m, "cls"),
			Version: str(m, "version"), Date: str(m, "date"), Inf: str(m, "inf"), HWID: str(m, "hwid"),
			DeviceID: str(m, "device_id"), Provider: str(m, "provider")})
	}
	return res
}

// driverUpdates: nil, false — Центр обновления недоступен.
func driverUpdates(d *Diag, timeout time.Duration) ([]update, bool) {
	out := runText(d, psEnc(updatesPS), timeout, "drv updates")
	if i := strings.Index(out, "ERROR:"); i >= 0 {
		line := strings.SplitN(out[i+6:], "\n", 2)[0]
		d.err("Центр обновления Windows: " + strings.TrimSpace(line))
		return nil, false
	}
	data, ok := parseJSONList(out)
	if !ok {
		d.err("Центр обновления Windows не ответил: " + d.head("drv updates"))
		return nil, false
	}
	var res []update
	for _, m := range data {
		if str(m, "uid") == "" {
			continue
		}
		u := update{UID: str(m, "uid"), Title: str(m, "title"), Model: str(m, "model"), Manufacturer: str(m, "manufacturer"),
			Provider: str(m, "provider"), Cls: str(m, "cls"), HWID: str(m, "hwid"), Date: str(m, "date"), Ver: str(m, "ver")}
		if f, ok := m["size"].(float64); ok {
			u.Size = int64(f)
		}
		u.Reboot, _ = m["reboot"].(bool)
		res = append(res, u)
	}
	return res, true
}

// scanDrivers возвращает список драйверов и признак доступности Центра обновления.
func scanDrivers(log func(string), hideInbox bool, wuTimeout time.Duration, d *Diag) ([]Driver, bool) {
	var inv []Driver
	var ups []update
	var wuOK bool
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); inv = driverInventory(d) }()
	go func() { defer wg.Done(); ups, wuOK = driverUpdates(d, wuTimeout) }()
	wg.Wait()
	for _, e := range d.Errs {
		log("   ⚠ " + e)
	}
	if policyDriversBlocked() {
		log("   ⚠ Политика Windows отключает драйверы в Центре обновления (ExcludeWUDriversInQualityUpdate): обновления драйверов могут не находиться")
	}
	nUp := "нет данных"
	if wuOK {
		nUp = fmt.Sprint(len(ups))
	}
	log(fmt.Sprintf("   Драйверов в системе: %d; обновлений в Центре обновления: %s", len(inv), nUp))

	byHW, byName := map[string]Driver{}, map[string]Driver{}
	var hwOrder []string
	for _, v := range inv {
		if v.HWID != "" {
			k := strings.ToLower(v.HWID)
			if _, dup := byHW[k]; !dup {
				byHW[k] = v
				hwOrder = append(hwOrder, k)
			}
		}
		if _, dup := byName[norm(v.Name)]; !dup {
			byName[norm(v.Name)] = v
		}
	}
	best := map[string]Driver{}
	matched := map[string]bool{}
	for _, u := range ups {
		hw := strings.ToLower(u.HWID)
		dev, found := byHW[hw]
		if !found && hw != "" {
			for _, k := range hwOrder {
				if strings.HasPrefix(k, hw) || strings.HasPrefix(hw, k) {
					dev, found = byHW[k], true
					break
				}
			}
		}
		if !found && u.Model != "" {
			dev, found = byName[norm(u.Model)]
		}
		base := dev
		if !found {
			name := u.Model
			if name == "" {
				name = u.Title
			}
			base = Driver{Name: name, Manufacturer: u.Manufacturer, Cls: u.Cls, HWID: u.HWID, Provider: u.Provider}
		}
		if base.Cls == "" {
			base.Cls = u.Cls
		}
		ver := u.Ver
		if ver == "" {
			ver = extractVersion(u.Title)
		}
		if ver == "" {
			ver = "новая версия"
		}
		base.Available, base.AvailDate, base.UID, base.Title, base.Size, base.Reboot = ver, u.Date, u.UID, u.Title, u.Size, u.Reboot
		base.Status, base.Risk = "update", driverRisk(base.Cls)
		k := base.Key()
		if cur, ok := best[k]; !ok || cur.AvailDate < base.AvailDate {
			best[k] = base
		}
		if found {
			matched[dev.Key()] = true
		}
	}
	items := make([]Driver, 0, len(best)+len(inv))
	for _, v := range best {
		items = append(items, v)
	}
	sort.Slice(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	for _, v := range inv {
		if matched[v.Key()] || (hideInbox && isInbox(v)) {
			continue
		}
		v.Status, v.Risk = "ok", driverRisk(v.Cls)
		items = append(items, v)
	}
	return items, wuOK
}

// ------------------------------------------------------- резервная копия драйвера ---
var reSafe = regexp.MustCompile(`[^\w.\-]+`)

func safeName(s string) string {
	s = reSafe.ReplaceAllString(s, "_")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// backupDir возвращает папку для копии драйвера (создаётся при экспорте).
func backupDir(root string, d Driver) string {
	return filepath.Join(root, "driver_backups", fmt.Sprintf("%s_%s_%s", time.Now().Format("20060102_150405"), safeName(d.Name), safeName(d.Version)))
}
