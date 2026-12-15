package main

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	neturl "net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Каталог Центра обновления Майкрософт (catalog.update.microsoft.com) — второй источник драйверов.
// Покрывает только драйверы, подписанные Microsoft (WHQL); драйверы OEM вне каталога сюда не попадают.
//
// Поиск:   GET  /Search.aspx?q="PCI\VEN_8086&DEV_A0F0"  (25 строк, новые сверху)
// Ссылка:  POST /DownloadDialog.aspx updateIDs=[{"size":0,"languages":"","uidInfo":GUID,"updateID":GUID}]

var catalogBase = "https://www.catalog.update.microsoft.com"

var (
	catBackoff   = 1500 * time.Millisecond
	catWorkers   = 4
	catMaxQuery  = 200
	catReqTimout = 25 * time.Second
)

type catEntry struct {
	GUID, Title, Products, Class string
	Date                         string // 2006-01-02
	Version                      string // как в таблице (бывает «n/a»)
	Size                         int64
}

type catalogClient struct {
	hc *http.Client
	mu sync.Mutex
	// кэш результатов поиска: короткий ID оборудования → строки каталога
	cache map[string][]catEntry
}

func newCatalogClient() *catalogClient {
	return &catalogClient{hc: &http.Client{Timeout: catReqTimout}, cache: map[string][]catEntry{}}
}

var (
	reCatRow  = regexp.MustCompile(`(?is)<tr[^>]*\bid=['"]([0-9a-fA-F-]{36})_R\d+['"][^>]*>(.*?)</tr>`)
	reCatCell = regexp.MustCompile(`(?is)<td[^>]*\bid=['"][0-9a-fA-F-]{36}_C(\d)_R\d+['"][^>]*>(.*?)</td>`)
	reTags    = regexp.MustCompile(`(?s)<[^>]*>`)
	reSpaces  = regexp.MustCompile(`\s+`)
	reOrigSz  = regexp.MustCompile(`(?i)originalSize['"][^>]*>\s*(\d+)`)
	reMDY     = regexp.MustCompile(`(\d{1,2})/(\d{1,2})/(\d{4})`)
)

func plainText(s string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(html.UnescapeString(reTags.ReplaceAllString(s, " ")), " "))
}

// parseCatalogRows разбирает страницу результатов поиска.
func parseCatalogRows(page string) []catEntry {
	var out []catEntry
	for _, m := range reCatRow.FindAllStringSubmatch(page, -1) {
		e := catEntry{GUID: strings.ToLower(m[1])}
		for _, c := range reCatCell.FindAllStringSubmatch(m[2], -1) {
			switch c[1] {
			case "1":
				e.Title = plainText(c[2])
			case "2":
				e.Products = plainText(c[2])
			case "3":
				e.Class = plainText(c[2])
			case "4":
				if d := reMDY.FindStringSubmatch(plainText(c[2])); d != nil {
					mo, _ := strconv.Atoi(d[1])
					da, _ := strconv.Atoi(d[2])
					e.Date = fmt.Sprintf("%s-%02d-%02d", d[3], mo, da)
				}
			case "5":
				e.Version = plainText(c[2])
			case "6":
				if s := reOrigSz.FindStringSubmatch(c[2]); s != nil {
					e.Size, _ = strconv.ParseInt(s[1], 10, 64)
				}
			}
		}
		if e.Title != "" {
			out = append(out, e)
		}
	}
	return out
}

// ----------------------------------------------------------------- версии ---
var reNum = regexp.MustCompile(`\d+`)

func parseVer(s string) []int {
	var v []int
	for _, n := range reNum.FindAllString(s, -1) {
		x, _ := strconv.Atoi(n)
		v = append(v, x)
	}
	return v
}

// cmpVer сравнивает версии по числовым группам: -1, 0, 1. Недостающие группы считаются нулями.
func cmpVer(a, b string) int {
	x, y := parseVer(a), parseVer(b)
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			if p < q {
				return -1
			}
			return 1
		}
	}
	return 0
}

// entryVersion — версия строки каталога: колонка «Версия» или, если там «n/a», версия из названия.
func entryVersion(e catEntry) string {
	v := strings.TrimSpace(e.Version)
	if v == "" || strings.EqualFold(v, "n/a") || len(parseVer(v)) == 0 {
		return extractVersion(e.Title)
	}
	return v
}

// ---------------------------------------------------- совместимость с Windows ---
type prodGroup struct {
	min   int  // минимальная сборка
	later bool // «and later»
	win11 bool
}

var (
	reProdW11   = regexp.MustCompile(`(?i)Windows 11(?: Client)?,? version (\d{2}H\d)( and later)?`)
	reProdW10   = regexp.MustCompile(`(?i)Windows 10(?: Client)?,? version (\d{4}|\d{2}H\d)( and later)?`)
	reProdVib   = regexp.MustCompile(`(?i)Windows 10,? Vibranium( and later)?`)
	reProdAny10 = regexp.MustCompile(`(?i)Windows 10(?: S)? and later`)
	reProdAny11 = regexp.MustCompile(`(?i)Windows 11 and later`)
)

var w11Builds = map[string]int{"21H2": 22000, "22H2": 22621, "23H2": 22631, "24H2": 26100, "25H2": 26200, "26H1": 28000}
var w10Builds = map[string]int{"1507": 10240, "1511": 10586, "1607": 14393, "1703": 15063, "1709": 16299, "1803": 17134,
	"1809": 17763, "1903": 18362, "1909": 18363, "2004": 19041, "20H2": 19042, "21H1": 19043, "21H2": 19044, "22H2": 19045}

func productGroups(products string) []prodGroup {
	var g []prodGroup
	for _, m := range reProdW11.FindAllStringSubmatch(products, -1) {
		if b, ok := w11Builds[strings.ToUpper(m[1])]; ok {
			g = append(g, prodGroup{b, m[2] != "", true})
		}
	}
	for _, m := range reProdW10.FindAllStringSubmatch(products, -1) {
		if b, ok := w10Builds[strings.ToUpper(m[1])]; ok {
			g = append(g, prodGroup{b, m[2] != "", false})
		}
	}
	for _, m := range reProdVib.FindAllStringSubmatch(products, -1) {
		g = append(g, prodGroup{18362, m[1] != "", false})
	}
	if reProdAny10.MatchString(products) {
		g = append(g, prodGroup{10240, true, false})
	}
	if reProdAny11.MatchString(products) {
		g = append(g, prodGroup{22000, true, true})
	}
	return g
}

// productMinBuild — самая ранняя сборка Windows среди целевых версий строки (0 — не распознано).
func productMinBuild(products string) int {
	min := 0
	for _, g := range productGroups(products) {
		if min == 0 || g.min < min {
			min = g.min
		}
	}
	return min
}

// compatibleWith: подходит ли строка каталога к сборке build. Нераспознанные продукты считаем подходящими.
func compatibleWith(products string, build int) bool {
	gs := productGroups(products)
	if len(gs) == 0 || build <= 0 {
		return true
	}
	for _, g := range gs {
		if build < g.min {
			continue
		}
		if g.later {
			return true
		}
		// конкретная версия без «and later»: Windows 11 — только сборки 11, Windows 10 — только сборки 10
		if g.win11 == (build >= 22000) {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------ производитель ---
// vendorCanon приводит разные написания производителя к одному ключу.
var vendorCanon = []struct{ sub, key string }{
	{"advancedmicrodevices", "amd"}, {"qualcomm", "qualcomm"}, {"atheros", "qualcomm"}, {"ralink", "mediatek"},
	{"mediatek", "mediatek"}, {"nvidia", "nvidia"}, {"realtek", "realtek"}, {"intel", "intel"},
}

func vendorKey(s string) string {
	n := norm(s)
	for _, c := range vendorCanon {
		if strings.Contains(n, c.sub) {
			return c.key
		}
	}
	if n == "amd" || strings.HasPrefix(n, "amd") {
		return "amd"
	}
	return vendorWord(s)
}

// titleVendor — производитель из названия строки каталога («Intel - System - 2400.1.2» → «Intel»).
func titleVendor(title string) string {
	if i := strings.Index(title, " - "); i > 0 {
		return strings.TrimSpace(title[:i])
	}
	return ""
}

func vendorWord(s string) string {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }) {
		if len(w) >= 3 && w != "the" && w != "inc" && w != "corp" && w != "ltd" {
			return w
		}
	}
	return ""
}

// vendorMatches: совпадает ли производитель из названия с известными сведениями об устройстве.
// Если об устройстве производитель не известен — считаем, что совпадает.
func vendorMatches(tv string, known ...string) bool {
	tk := vendorKey(tv)
	any := false
	for _, k := range known {
		if strings.TrimSpace(k) == "" {
			continue
		}
		any = true
		kk := vendorKey(k)
		if tk == "" || kk == "" || tk == kk || strings.Contains(norm(k), tk) || strings.Contains(norm(tv), kk) {
			return true
		}
	}
	return !any
}

// -------------------------------------------------------------- выбор строки ---
// catalogPick выбирает из строк каталога самую новую, подходящую к сборке Windows и (по возможности)
// к производителю, и только если она новее установленной (curVer/curDate; пусто — драйвера нет).
func catalogPick(entries []catEntry, build int, curVer, curDate string, vendors ...string) (catEntry, bool) {
	seen := map[string]bool{}
	var ok, vend []catEntry
	for _, e := range entries {
		if !compatibleWith(e.Products, build) {
			continue
		}
		k := strings.ToLower(e.Title + "|" + entryVersion(e) + "|" + e.Date)
		if seen[k] { // одна версия приходит строками по целевым версиям Windows
			continue
		}
		seen[k] = true
		ok = append(ok, e)
		if vendorMatches(titleVendor(e.Title), vendors...) {
			vend = append(vend, e)
		}
	}
	if len(vend) > 0 {
		ok = vend
	}
	if len(ok) == 0 {
		return catEntry{}, false
	}
	sort.SliceStable(ok, func(i, j int) bool {
		if c := cmpVer(entryVersion(ok[i]), entryVersion(ok[j])); c != 0 {
			return c > 0
		}
		return ok[i].Date > ok[j].Date
	})
	best := ok[0]
	if len(parseVer(entryVersion(best))) == 0 {
		return catEntry{}, false
	}
	if curVer != "" && len(parseVer(curVer)) > 0 {
		if cmpVer(entryVersion(best), curVer) <= 0 {
			return catEntry{}, false
		}
		if curDate != "" && best.Date != "" && best.Date < curDate { // новая версия, но выпущена раньше — не «обновление»
			return catEntry{}, false
		}
	}
	return best, true
}

// ------------------------------------------------------------ идентификаторы ---
var allowedBus = map[string]bool{"PCI": true, "USB": true, "HDAUDIO": true, "ACPI": true}

// catShortID оставляет часть ID, по которой каталог находит все драйверы устройства (без SUBSYS/REV/MI).
// Возвращает "" для служебных устройств, которым в каталоге делать нечего.
func catShortID(id string) string {
	id = strings.TrimSpace(id)
	bus, _, ok := strings.Cut(id, `\`)
	if !ok || !allowedBus[strings.ToUpper(bus)] {
		return ""
	}
	up := strings.ToUpper(id)
	for _, cut := range []string{"&SUBSYS", "&REV", "&MI_", "&CC_"} {
		if i := strings.Index(up, cut); i > 0 {
			id, up = id[:i], up[:i]
		}
	}
	switch strings.ToUpper(bus) {
	case "USB":
		if !strings.Contains(up, "VID_") {
			return ""
		}
	case "ACPI":
		rest := up[len("ACPI\\"):]
		if strings.HasPrefix(rest, "PNP") || strings.HasPrefix(rest, "ACPI") {
			return ""
		}
	}
	return id
}

func deviceShortIDs(d Driver) []string {
	ids := d.HWIDs
	if len(ids) == 0 && d.HWID != "" {
		ids = []string{d.HWID}
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		s := catShortID(id)
		if s != "" && !seen[strings.ToLower(s)] {
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
		if len(out) == 2 {
			break
		}
	}
	return out
}

// ------------------------------------------------------------------- сеть ---
func (c *catalogClient) get(ctx context.Context, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) UpdateChecker/"+Version)
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("каталог ответил: %s", resp.Status)
	}
	return string(b), nil
}

// search ищет драйверы по короткому ID оборудования (с повторами при сбое сети/перегрузке каталога).
func (c *catalogClient) search(ctx context.Context, short string) ([]catEntry, error) {
	key := strings.ToLower(short)
	c.mu.Lock()
	if e, ok := c.cache[key]; ok {
		c.mu.Unlock()
		return e, nil
	}
	c.mu.Unlock()
	u := catalogBase + "/Search.aspx?q=" + neturl.QueryEscape(`"`+short+`"`)
	var last error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(catBackoff * time.Duration(try)):
			}
		}
		page, err := c.get(ctx, u)
		if err != nil {
			last = err
			continue
		}
		rows := parseCatalogRows(page)
		if len(rows) == 0 && strings.Contains(page, "Error ") && strings.Contains(page, "8DDD") {
			last = fmt.Errorf("каталог временно отклонил запрос")
			continue
		}
		c.mu.Lock()
		c.cache[key] = rows
		c.mu.Unlock()
		return rows, nil
	}
	return nil, last
}

type catResult struct {
	Entry catEntry
	Short string
}

// lookup ищет обновления в каталоге для списка устройств (пул из catWorkers запросов).
// Возвращает выбранные строки по ключу устройства, число запросов и число ошибок.
func (c *catalogClient) lookup(ctx context.Context, devs []Driver, build int, log func(string)) (map[string]catResult, int, int) {
	shorts := map[string]string{} // ключ в нижнем регистре → как есть
	var order []string
	for _, d := range devs {
		for _, s := range deviceShortIDs(d) {
			if _, dup := shorts[strings.ToLower(s)]; !dup && len(order) < catMaxQuery {
				shorts[strings.ToLower(s)] = s
				order = append(order, strings.ToLower(s))
			}
		}
	}
	jobs := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	errs := 0
	var firstErr error
	for i := 0; i < catWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range jobs {
				if _, err := c.search(ctx, shorts[k]); err != nil {
					mu.Lock()
					errs++
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
				}
			}
		}()
	}
	for _, k := range order {
		if ctx.Err() != nil {
			break
		}
		jobs <- k
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		log("   ⚠ Каталог Майкрософт: " + firstErr.Error())
	}
	res := map[string]catResult{}
	for _, d := range devs {
		var all []catEntry
		short := ""
		for _, s := range deviceShortIDs(d) {
			c.mu.Lock()
			rows := c.cache[strings.ToLower(s)]
			c.mu.Unlock()
			all = append(all, rows...)
			if short == "" && len(rows) > 0 {
				short = s
			}
		}
		cur, date := d.Version, d.Date
		if d.Missing {
			cur, date = "", ""
		}
		if e, ok := catalogPick(all, build, cur, date, d.VendorName, d.Manufacturer, d.Provider); ok {
			res[d.Key()] = catResult{e, short}
		}
	}
	return res, len(order), errs
}
