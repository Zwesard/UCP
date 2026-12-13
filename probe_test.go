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
	for _, q := range []string{`PCI\VEN_8086&DEV_A0F0`, `USB\VID_0BDA&PID_8153`, `PCI\VEN_10DE&DEV_2503`} {
		u := "https://www.catalog.update.microsoft.com/Search.aspx?q=" + url.QueryEscape(q)
		code, final, body := get(u)
		fmt.Printf("\n##### QUERY %s\nHTTP %d final=%s len=%d\n", q, code, final, len(body))
		if code != 200 {
			fmt.Println(body[:min(300, len(body))])
			continue
		}
		rows := regexp.MustCompile(`(?s)<tr[^>]*id="[^"]*"[^>]*>`).FindAllString(body, -1)
		fmt.Printf("tr-with-id count=%d; first ids:", len(rows))
		for i, r := range rows {
			if i < 6 {
				fmt.Print(" ", r)
			}
		}
		fmt.Println()
		fmt.Println("pager:", regexp.MustCompile(`(?i)(Page\s+\d+\s+of\s+\d+|Страница\s+\d+\s+из\s+\d+)`).FindString(body), "| 'no results' marker:", strings.Contains(strings.ToLower(body), "did not return any results"))
		if i := strings.Index(body, `_R0"`); i > 0 {
			s := body[max(0, strings.LastIndex(body[:i], "<tr")):]
			if j := strings.Index(s, "</tr>"); j > 0 {
				s = s[:j+5]
			}
			fmt.Println("FIRST ROW RAW:\n" + regexp.MustCompile(`\s+`).ReplaceAllString(s, " "))
		}
		if i := strings.Index(body, "tableContainer"); i > 0 {
			fmt.Println("tableContainer snippet:", regexp.MustCompile(`\s+`).ReplaceAllString(body[i:min(len(body), i+700)], " "))
		}
		if m := regexp.MustCompile(`id="([0-9a-fA-F-]{36})_link"`).FindStringSubmatch(body); m != nil && strings.Contains(q, "8086") {
			form := url.Values{"updateIDs": {`[{"size":0,"languages":"","uidInfo":"` + m[1] + `","updateID":"` + m[1] + `"}]`}}
			req, _ := http.NewRequest("POST", "https://www.catalog.update.microsoft.com/DownloadDialog.aspx", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0")
			if resp, err := c.Do(req); err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				resp.Body.Close()
				fmt.Printf("DOWNLOADDIALOG HTTP %d len=%d\n", resp.StatusCode, len(b))
				for _, l := range regexp.MustCompile(`downloadInformation[^;\n]{0,300}`).FindAllString(string(b), 8) {
					fmt.Println("  ", l)
				}
			} else {
				fmt.Println("DOWNLOADDIALOG error:", err)
			}
		}
	}
}
