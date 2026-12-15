package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Демо-«каталог»: локальный сервер, который отвечает как catalog.update.microsoft.com, и безопасные
// заглушки expand/pnputil/проверки версии — чтобы установку из каталога можно было проверить без Windows.

var demoCab = []byte("DEMO-CAB-CONTENT")

func startDemoCatalog() {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return
	}
	base := "http://" + ln.Addr().String()
	sum := sha256.Sum256(demoCab)
	mux := http.NewServeMux()
	mux.HandleFunc("/DownloadDialog.aspx", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<script>downloadInformation[0].files[0].url = '%s/demo.cab'; downloadInformation[0].files[0].sha256 = '%s';</script>",
			base, base64.StdEncoding.EncodeToString(sum[:]))
	})
	mux.HandleFunc("/demo.cab", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "demo.cab", timeZero, bytesReader(demoCab))
	})
	go func() { _ = http.Serve(ln, mux) }()
	catalogBase = base
	expandCmd = func(cab, out string) []string {
		return []string{"sh", "-c", `echo 'Распаковка пакета...'; mkdir -p "$1"; printf x > "$1/demo.inf"`, "sh", out}
	}
	pnputilAddCmd = func(dir string) []string {
		return []string{"sh", "-c", `echo 'Пакет драйвера добавлен: oem99.inf'; sleep 0.4; exit 0`, "sh"}
	}
	verifyDriverCmd = func(deviceID string) []string {
		return []string{"sh", "-c", `echo 'VERSION:6.0.9500'`, "sh"}
	}
}

var timeZero = time.Time{}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
