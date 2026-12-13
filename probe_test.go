package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Разведка структуры Каталога Центра обновления Майкрософт (временный тест; запускается только с UC_PROBE=1).
func TestProbeCatalog(t *testing.T) {
	if os.Getenv("UC_PROBE") != "1" {
		t.Skip("разведка")
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Timeout: 60 * time.Second, Jar: jar}
	get := func(u string) (int, string, string) {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		resp, err := c.Do(req)
		if err != nil {
			return 0, "", err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return resp.StatusCode, resp.Request.URL.String(), string(b)
	}
	type row struct{ id, title, products, class, date, ver, size string }
	cell := func(h, id, c string) string {
		m := regexp.MustCompile(`(?s)id="` + id + `_` + c + `_R\d+"[^>]*>(.*?)</td>`).FindStringSubmatch(h)
		if m == nil {
			return ""
		}
		return strings.TrimSpace(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[1], " "))
	}
	parse := func(body string) []row {
		var out []row
		for _, m := range regexp.MustCompile(`<tr id="([0-9a-fA-F-]{36})_R\d+"`).FindAllStringSubmatch(body, -1) {
			id := m[1]
			out = append(out, row{id, cell(body, id, "C1"), cell(body, id, "C2"), cell(body, id, "C3"), cell(body, id, "C4"), cell(body, id, "C5"), cell(body, id, "C6")})
		}
		return out
	}
	var firstID string
	for _, q := range []string{`PCI\VEN_8086&DEV_A0F0`, `"PCI\VEN_8086&DEV_A0F0"`, `PCI\VEN_10DE&DEV_2503`, `USB\VID_0BDA&PID_8153`, `VEN_8086&DEV_A0F0`} {
		code, _, body := get("https://www.catalog.update.microsoft.com/Search.aspx?q=" + url.QueryEscape(q))
		fmt.Printf("\n##### %s  HTTP %d len=%d pager=%s\n", q, code, len(body), regexp.MustCompile(`(?i)page\s+\d+\s+of\s+\d+`).FindString(body))
		for i, r := range parse(body) {
			if i < 12 {
				pr := r.products
				if len(pr) > 44 {
					pr = pr[:44]
				}
				fmt.Printf("%2d | %s | %s | %s | v%s | %s | %s\n", i, r.date, r.class, r.title, r.ver, r.size, pr)
			}
			if firstID == "" && i == 0 {
				firstID = r.id
			}
		}
	}
	form := url.Values{"updateIDs": {`[{"size":0,"languages":"","uidInfo":"` + firstID + `","updateID":"` + firstID + `"}]`}}
	req, _ := http.NewRequest("POST", "https://www.catalog.update.microsoft.com/DownloadDialog.aspx", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0")
	if resp, err := c.Do(req); err == nil {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		fmt.Printf("\nDOWNLOADDIALOG id=%s HTTP %d len=%d\n", firstID, resp.StatusCode, len(b))
		for _, l := range regexp.MustCompile(`(?i)(downloadInformation|\.cab|\.msu|download\.windowsupdate)[^;\n]{0,260}`).FindAllString(string(b), 12) {
			fmt.Println("  ", l)
		}
	} else {
		fmt.Println("DOWNLOADDIALOG error:", err)
	}
}
