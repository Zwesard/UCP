package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	reNonAlnum  = regexp.MustCompile(`[^0-9a-zа-я]+`)
	reDigit     = regexp.MustCompile(`\d`)
	reDash      = regexp.MustCompile(`^-[- ]{4,}$`)
	reHeaderCol = regexp.MustCompile(`\S+(?: \S+)*`)
	reDashGroup = regexp.MustCompile(`-+`)
	reGap       = regexp.MustCompile(`\s{2,}`)
	reLineSplit = regexp.MustCompile(`\r\n|\r|\n`)
	reANSI      = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")
	reVersion   = regexp.MustCompile(`\d+(?:\.\d+){1,}`)
	reGUID      = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	reOEM       = regexp.MustCompile(`(?i)^oem\d+\.inf$`)
)

func norm(s string) string { return reNonAlnum.ReplaceAllString(strings.ToLower(s), "") }

func hasDigit(s string) bool { return reDigit.MatchString(s) }

// Diag собирает диагностику одной проверки (ошибки запуска команд и «сырой» вывод).
type Diag struct {
	mu   sync.Mutex
	Errs []string
	Raw  map[string]string
}

func NewDiag() *Diag { return &Diag{Raw: map[string]string{}} }

func (d *Diag) err(s string) {
	d.mu.Lock()
	d.Errs = append(d.Errs, s)
	d.mu.Unlock()
}

func (d *Diag) raw(tag, out string) {
	if tag == "" {
		return
	}
	d.mu.Lock()
	d.Raw[tag] = out
	d.mu.Unlock()
}

// head — первые строки «сырого» вывода для сообщения об ошибке.
func (d *Diag) head(tag string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for _, l := range reLineSplit.Split(d.Raw[tag], -1) {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
			if len(out) == 4 {
				break
			}
		}
	}
	s := strings.Join(out, " | ")
	if len([]rune(s)) > 300 {
		s = string([]rune(s)[:300])
	}
	if s == "" {
		return "(пусто)"
	}
	return s
}

// execText — запуск команды с захватом stdout. Подменяется в тестах.
var execText = func(ctx context.Context, cmd []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	prepCmd(c)
	out, err := c.Output()
	if _, isExit := err.(*exec.ExitError); isExit {
		err = nil // ненулевой код — не ошибка запуска: вывод всё равно разбираем
	}
	return string(out), err
}

func runText(d *Diag, cmd []string, timeout time.Duration, tag string) string {
	out, err := execText(context.Background(), cmd, timeout)
	if err != nil {
		d.err(baseName(cmd[0]) + ": " + err.Error())
	}
	out = reANSI.ReplaceAllString(strings.TrimPrefix(out, "\ufeff"), "")
	if !utf8.ValidString(out) {
		out = strings.ToValidUTF8(out, "\ufffd")
	}
	d.raw(tag, out)
	return out
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// psEnc — PowerShell через -EncodedCommand: без проблем с кавычками и кодировкой.
func psEnc(script string) []string {
	prefix := "$ProgressPreference='SilentlyContinue'; [Console]::OutputEncoding=[Text.Encoding]::UTF8\n"
	u := utf16.Encode([]rune(prefix + script))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return []string{"powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", base64.StdEncoding.EncodeToString(b)}
}

// psCmd — короткая PowerShell-команда в одной строке.
func psCmd(command string) []string {
	return []string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; " + command}
}

func runeIdx(s string, spans [][]int) []int {
	out := make([]int, 0, len(spans))
	for _, sp := range spans {
		out = append(out, utf8.RuneCountInString(s[:sp[0]]))
	}
	return out
}

// tableRows разбирает таблицы winget/scoop. Для каждой строки пробуем два способа:
// нарезка по позициям колонок и разделение по 2+ пробелам (устойчиво к широким символам).
func tableRows(text string, valid func([]string) bool) [][]string {
	var rows [][]string
	var starts []int
	lines := reLineSplit.Split(text, -1)
	for i, line := range lines {
		s := strings.TrimSpace(line)
		if i > 0 && strings.TrimSpace(lines[i-1]) != "" && reDash.MatchString(s) {
			if strings.Contains(s, " ") { // scoop/PowerShell: группы дефисов под колонками
				starts = runeIdx(line, reDashGroup.FindAllStringIndex(line, -1))
			} else { // winget: сплошная линия, колонки берём из заголовка
				starts = runeIdx(lines[i-1], reHeaderCol.FindAllStringIndex(lines[i-1], -1))
			}
			continue
		}
		if starts == nil || s == "" {
			continue
		}
		r := []rune(line)
		pos := make([]string, 0, len(starts))
		for k, a := range starts {
			b := len(r)
			if k+1 < len(starts) && starts[k+1] < b {
				b = starts[k+1]
			}
			if a > len(r) {
				a = len(r)
			}
			if b < a {
				b = a
			}
			pos = append(pos, strings.TrimSpace(string(r[a:b])))
		}
		for _, cols := range [][]string{pos, reGap.Split(s, -1)} {
			if valid(cols) {
				rows = append(rows, cols)
				break
			}
		}
	}
	return rows
}

var reHotfix = regexp.MustCompile(`(?i)^(KB\d+|Update for|Security Update|Hotfix)`)

func isHotfix(name string) bool { return reHotfix.MatchString(name) }

func str(m map[string]any, k string) string {
	if v, ok := m[k]; ok && v != nil {
		return strings.TrimSpace(fmt.Sprint(v))
	}
	return ""
}

// parseJSONList извлекает JSON-массив из вывода (PowerShell иногда печатает посторонние строки).
func parseJSONList(text string) ([]map[string]any, bool) {
	a, b := strings.Index(text, "["), strings.LastIndex(text, "]")
	if a < 0 || b <= a {
		return nil, false
	}
	var data []map[string]any
	if err := json.Unmarshal([]byte(text[a:b+1]), &data); err != nil {
		return nil, false
	}
	return data, true
}
