package main

import (
	"context"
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
	Status       string `json:"status"`           // update | ok | missing (нет драйвера)
	Risk         string `json:"risk"`             // low | mid | high
	Source       string `json:"source,omitempty"` // откуда обновление: wu (Центр обновления, по умолчанию) | catalog (Каталог Майкрософт)

	// Устройства без драйвера (код ошибки в Диспетчере устройств).
	Missing     bool     `json:"missing,omitempty"`
	Problem     int      `json:"problem,omitempty"`
	ProblemText string   `json:"problem_text,omitempty"`
	HWIDs       []string `json:"hwids,omitempty"`
	Bus         string   `json:"bus,omitempty"`
	Ven         string   `json:"ven,omitempty"`
	Dev         string   `json:"dev,omitempty"`
	Subsys      string   `json:"subsys,omitempty"`
	VendorName  string   `json:"vendor_name,omitempty"`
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

// ------------------------------------------------- устройства без драйвера ---
const missingPS = `
$ErrorActionPreference = 'SilentlyContinue'
$list = @()
foreach ($d in (Get-CimInstance Win32_PnPEntity | Where-Object { $_.ConfigManagerErrorCode -ne 0 })) {
  $list += [pscustomobject]@{
    name = [string]$d.Name; manufacturer = [string]$d.Manufacturer; cls = [string]$d.PNPClass
    device_id = [string]$d.PNPDeviceID; code = [int]$d.ConfigManagerErrorCode
    hwids = @($d.HardWareID | ForEach-Object { [string]$_ })
  }
}
ConvertTo-Json -InputObject @($list) -Compress -Depth 4
`

// problemTexts — расшифровка кодов ошибок Диспетчера устройств.
var problemTexts = map[int]string{
	1:  "Устройство настроено неправильно",
	3:  "Драйвер повреждён или не хватает памяти",
	10: "Устройство не удалось запустить",
	14: "Для работы устройства нужна перезагрузка",
	28: "Драйверы для устройства не установлены",
	31: "Устройство работает неправильно (Windows не может загрузить драйвер)",
	37: "Не удалось инициализировать драйвер устройства",
	39: "Драйвер повреждён или отсутствует",
	43: "Windows остановила устройство из-за сообщённых ошибок",
	52: "Не удаётся проверить цифровую подпись драйвера",
}

// ignoreProblems: отключено пользователем (22), «устройство не найдено» (24) и «не подключено» (45) — это не потеря драйвера.
var ignoreProblems = map[int]bool{22: true, 24: true, 45: true}

func problemText(code int) string {
	if t, ok := problemTexts[code]; ok {
		return t
	}
	return fmt.Sprintf("Ошибка устройства (код %d)", code)
}

var pciVendors = map[string]string{
	"8086": "Intel", "10DE": "NVIDIA", "1002": "AMD (ATI)", "1022": "AMD", "10EC": "Realtek", "168C": "Qualcomm Atheros",
	"17CB": "Qualcomm", "14E4": "Broadcom", "14C3": "MediaTek", "1969": "Qualcomm Atheros", "144D": "Samsung",
	"1B4B": "Marvell", "1B21": "ASMedia", "1912": "Renesas", "1106": "VIA", "15B7": "SanDisk", "1987": "Phison",
	"1C5C": "SK hynix", "126F": "Silicon Motion", "1D6A": "Aquantia", "197B": "JMicron", "1217": "O2 Micro", "1B73": "Fresco Logic",
}

var usbVendors = map[string]string{
	"0BDA": "Realtek", "8087": "Intel", "046D": "Logitech", "13D3": "IMC Networks", "04F2": "Chicony", "0CF3": "Qualcomm Atheros",
	"0A5C": "Broadcom", "0E8D": "MediaTek", "0B05": "ASUS", "045E": "Microsoft", "05AC": "Apple", "04E8": "Samsung",
	"0781": "SanDisk", "413C": "Dell", "03F0": "HP", "17EF": "Lenovo", "1532": "Razer", "04CA": "Lite-On", "0489": "Foxconn",
}

var (
	reVenDev = regexp.MustCompile(`(?i)VEN_([0-9A-F]{4})&DEV_([0-9A-F]{4})`)
	reVidPid = regexp.MustCompile(`(?i)VID_([0-9A-F]{4})&PID_([0-9A-F]{4})`)
	reSubsys = regexp.MustCompile(`(?i)SUBSYS_([0-9A-F]{8})`)
)

// genericNames — безликие имена, под которыми Windows показывает устройства без драйвера.
var genericNames = map[string]bool{
	"unknown device": true, "неизвестное устройство": true, "pci device": true, "pci-устройство": true, "usb device": true,
	"base system device": true, "базовое системное устройство": true, "unknown": true,
}

type hwInfo struct{ Bus, Ven, Dev, Subsys, Vendor string }

// describeHWIDs распознаёт шину, производителя и устройство по ID оборудования (PCI\VEN_8086&DEV_A0E0, USB\VID_0BDA&PID_8153 …).
func describeHWIDs(ids []string) hwInfo {
	var h hwInfo
	for _, id := range ids {
		bus := strings.ToUpper(strings.SplitN(id, `\`, 2)[0])
		if m := reVenDev.FindStringSubmatch(id); m != nil && (bus == "PCI" || bus == "HDAUDIO") {
			h = hwInfo{Bus: bus, Ven: strings.ToUpper(m[1]), Dev: strings.ToUpper(m[2])}
			if s := reSubsys.FindStringSubmatch(id); s != nil {
				h.Subsys = strings.ToUpper(s[1])
			}
			h.Vendor = pciVendors[h.Ven]
			return h
		}
		if m := reVidPid.FindStringSubmatch(id); m != nil && bus == "USB" {
			h = hwInfo{Bus: bus, Ven: strings.ToUpper(m[1]), Dev: strings.ToUpper(m[2])}
			h.Vendor = usbVendors[h.Ven]
			return h
		}
		if h.Bus == "" && strings.Contains(id, `\`) {
			h.Bus, h.Dev = bus, strings.SplitN(id, `\`, 2)[1]
		}
	}
	return h
}

// shortHWID — удобный для поиска ID без «хвоста» (PCI\VEN_8086&DEV_A0E0&SUBSYS… → PCI\VEN_8086&DEV_A0E0).
func shortHWID(ids []string) string {
	for _, id := range ids {
		up := strings.ToUpper(id)
		if i := strings.Index(up, "&SUBSYS"); i > 0 {
			return id[:i]
		}
		if i := strings.Index(up, "&REV"); i > 0 {
			return id[:i]
		}
	}
	if len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// hwLinks — ссылки для устройства без драйвера: поиск по ID оборудования, определение устройства, сайт производителя.
func hwLinks(d Driver) (search, ids, vendorLabel, vendorURL string) {
	q := d.Name
	if id := shortHWID(d.HWIDs); id != "" {
		q = `"` + id + `"`
	}
	search = "https://www.bing.com/search?q=" + url.QueryEscape(q+" driver")
	if d.Ven != "" && d.Dev != "" {
		switch d.Bus {
		case "PCI", "HDAUDIO":
			ids = "https://pci-ids.ucw.cz/read/PC/" + strings.ToLower(d.Ven) + "/" + strings.ToLower(d.Dev)
		case "USB":
			ids = "https://devicehunt.com/view/type/usb/vendor/" + d.Ven + "/device/" + d.Dev
		}
	}
	if d.VendorName != "" {
		vendorLabel, vendorURL = vendorLink(Driver{Manufacturer: d.VendorName, Name: d.VendorName})
	}
	return
}

func missingDevices(d *Diag) []Driver {
	out := runText(d, psEnc(missingPS), 120*time.Second, "drv missing")
	data, ok := parseJSONList(out)
	if !ok {
		d.err("не удалось прочитать список устройств без драйвера: " + d.head("drv missing"))
		return nil
	}
	var res []Driver
	for _, m := range data {
		code := 0
		if f, ok := m["code"].(float64); ok {
			code = int(f)
		}
		if code == 0 || ignoreProblems[code] || str(m, "device_id") == "" {
			continue
		}
		var ids []string
		switch v := m["hwids"].(type) {
		case []any:
			for _, x := range v {
				if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
					ids = append(ids, s)
				}
			}
		case string: // одно значение PowerShell может отдать строкой
			if s := strings.TrimSpace(v); s != "" {
				ids = []string{s}
			}
		}
		info := describeHWIDs(ids)
		name := str(m, "name")
		if name == "" {
			name = "Неизвестное устройство"
		}
		if info.Vendor != "" && genericNames[strings.ToLower(name)] { // безликое имя дополняем производителем и устройством по ID
			name += " (" + info.Vendor + " " + info.Dev + ")"
		}
		hw := ""
		if len(ids) > 0 {
			hw = ids[0]
		}
		res = append(res, Driver{Name: name, Manufacturer: str(m, "manufacturer"), Cls: str(m, "cls"), HWID: hw, DeviceID: str(m, "device_id"),
			Status: "missing", Missing: true, Problem: code, ProblemText: problemText(code), HWIDs: ids,
			Bus: info.Bus, Ven: info.Ven, Dev: info.Dev, Subsys: info.Subsys, VendorName: info.Vendor, Risk: driverRisk(str(m, "cls"))})
	}
	return res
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
// cat — клиент Каталога Майкрософт (nil — каталог выключен).
func scanDrivers(log func(string), hideInbox bool, wuTimeout time.Duration, d *Diag, cat *catalogClient) ([]Driver, bool) {
	var inv, missing []Driver
	var ups []update
	var wuOK bool
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); inv = driverInventory(d) }()
	go func() { defer wg.Done(); ups, wuOK = driverUpdates(d, wuTimeout) }()
	go func() { defer wg.Done(); missing = missingDevices(d) }()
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
	log(fmt.Sprintf("   Драйверов в системе: %d; обновлений в Центре обновления: %s; устройств без драйвера: %d", len(inv), nUp, len(missing)))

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
	missByHW := map[string]Driver{}
	var missOrder []string
	for _, m := range missing {
		for _, id := range m.HWIDs {
			k := strings.ToLower(id)
			if _, dup := missByHW[k]; !dup {
				missByHW[k] = m
				missOrder = append(missOrder, k)
			}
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
		if !found && hw != "" { // драйвер для устройства, у которого драйвера нет
			dev, found = missByHW[hw]
			if !found {
				for _, k := range missOrder {
					if strings.HasPrefix(k, hw) || strings.HasPrefix(hw, k) {
						dev, found = missByHW[k], true
						break
					}
				}
			}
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
	if cat != nil { // второй источник: Каталог Майкрософт — для устройств, которым Центр обновления ничего не предложил
		var targets []Driver
		for _, v := range inv {
			if !matched[v.Key()] && v.HWID != "" {
				targets = append(targets, v)
			}
		}
		for _, m := range missing {
			if !matched[m.Key()] {
				targets = append(targets, m)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		picks, queried, errs := cat.lookup(ctx, targets, windowsBuild(), log)
		cancel()
		for _, t := range targets {
			r, ok := picks[t.Key()]
			if !ok {
				continue
			}
			base := t
			base.Available, base.AvailDate, base.UID, base.Title, base.Size = entryVersion(r.Entry), r.Entry.Date, r.Entry.GUID, r.Entry.Title, r.Entry.Size
			if base.Available == "" {
				base.Available = "новая версия"
			}
			base.Status, base.Risk, base.Source = "update", driverRisk(base.Cls), "catalog"
			if base.Cls == "" {
				base.Cls = r.Entry.Class
			}
			best[base.Key()] = base
			matched[t.Key()] = true
		}
		log(fmt.Sprintf("   Каталог Майкрософт: проверено устройств — %d, найдено обновлений — %d, ошибок запросов — %d", queried, len(picks), errs))
	}
	items := make([]Driver, 0, len(best)+len(inv))
	for _, v := range best {
		items = append(items, v)
	}
	sort.Slice(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	for _, v := range missing { // без драйвера и без подходящего обновления — показываем первыми
		if !matched[v.Key()] {
			items = append(items, v)
		}
	}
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
