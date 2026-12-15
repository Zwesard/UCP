package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Загрузчик для обходных путей (прямое скачивание установщика) и для Каталога Майкрософт:
// повторы, докачка по Range, сторож «нет данных N секунд», проверка SHA-256 (hex или base64).

var dlClient = &http.Client{Timeout: 0}

// downloadRetries — число попыток; dlBackoff — пауза между ними (в тестах уменьшается).
var (
	downloadRetries = 3
	dlBackoff       = 2 * time.Second
)

func sha256Matches(sum []byte, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return true
	}
	if strings.EqualFold(hex.EncodeToString(sum), want) {
		return true
	}
	return base64.StdEncoding.EncodeToString(sum) == want
}

func fileSHA256(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// httpDownload скачивает url в dest (через временный .part), проверяет SHA-256, если он задан.
func httpDownload(ctx context.Context, url, dest, wantSHA string, idle time.Duration, log func(string)) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	part := dest + ".part"
	var last error
	for try := 1; try <= downloadRetries; try++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if try > 1 {
			log(fmt.Sprintf("   ↻ Повтор загрузки (%d/%d)…", try, downloadRetries))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(dlBackoff):
			}
		}
		last = downloadOnce(ctx, url, part, idle, log)
		if last != nil {
			if errors.Is(last, context.Canceled) {
				return last
			}
			log("   ⚠ загрузка: " + last.Error())
			continue
		}
		sum, err := fileSHA256(part)
		if err != nil {
			last = err
			continue
		}
		if !sha256Matches(sum, wantSHA) {
			last = errors.New("контрольная сумма SHA-256 не совпала — файл повреждён или подменён")
			log("   ⚠ " + last.Error())
			_ = os.Remove(part) // докачивать нечего: качаем заново
			continue
		}
		if wantSHA != "" {
			log("   ✔ SHA-256 совпала")
		}
		_ = os.Remove(dest)
		return os.Rename(part, dest)
	}
	return last
}

// downloadOnce — одна попытка с докачкой уже скачанной части.
func downloadOnce(ctx context.Context, url, part string, idle time.Duration, log func(string)) error {
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "UpdateChecker/"+Version)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusOK:
		flags |= os.O_TRUNC // сервер не поддерживает докачку — с начала
		have = 0
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(part)
		return errors.New("сервер отклонил докачку, начну заново")
	default:
		return fmt.Errorf("сервер ответил: %s", resp.Status)
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	if total > 0 {
		total += have
	}
	if have > 0 {
		log(fmt.Sprintf("   ⤓ докачка с %d КБ", have/1024))
	}
	// сторож: если данные не приходят idle секунд — обрываем запрос
	var lastData atomic.Int64
	lastData.Store(time.Now().UnixNano())
	stop := make(chan struct{})
	defer close(stop)
	stalled := make(chan struct{}, 1)
	if idle > 0 {
		go func() {
			t := time.NewTicker(250 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					if time.Since(time.Unix(0, lastData.Load())) > idle {
						stalled <- struct{}{}
						cancel()
						return
					}
				}
			}
		}()
	}
	buf := make([]byte, 64*1024)
	got, nextPct := have, int64(10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			got += int64(n)
			lastData.Store(time.Now().UnixNano())
			if total > 256<<10 { // для маленьких файлов проценты только шумят
				if pct := got * 100 / total; pct >= nextPct {
					log(fmt.Sprintf("   ⤓ загрузка: %d%% (%d из %d КБ)", pct, got/1024, total/1024))
					nextPct = pct/10*10 + 10
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			select {
			case <-stalled:
				return fmt.Errorf("нет данных от сервера %d с — загрузка прервана", int(idle.Seconds()))
			default:
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return rerr
		}
	}
	if total > 0 && got < total {
		return fmt.Errorf("получено %d из %d байт", got, total)
	}
	return nil
}
