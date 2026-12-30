package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

//go:embed index.html
var indexHTML string

type app struct {
	host string
	dir  string
	mu   sync.Mutex
}

func tag(data []byte) string { return fmt.Sprintf(`"%x"`, sha256.Sum256(data)) }

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", `default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'`)
	origin := r.Header.Get("Origin")
	if r.Host != a.host || (origin != "" && origin != "http://"+a.host) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/" && r.Method == http.MethodGet {
		h.Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, indexHTML)
		return
	}
	if r.URL.Path != "/journal" || r.Header.Get("X-Shiguang") != "1" {
		http.NotFound(w, r)
		return
	}
	var next []byte
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if origin == "" || err != nil || media != "application/json" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxSize))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "journal exceeds 32 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil || !validJournal(next) {
			http.Error(w, "invalid journal", http.StatusBadRequest)
			return
		}
	default:
		h.Set("Allow", "GET, PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Read, compare and replace as a single operation across all tabs.
	a.mu.Lock()
	defer a.mu.Unlock()
	path := filepath.Join(a.dir, "journal.json")
	old, err := loadJournal(path)
	if err != nil {
		log.Println("Read:", err)
		http.Error(w, "data unavailable", http.StatusServiceUnavailable)
		return
	}
	current := tag(old)
	h.Set("ETag", current)
	if r.Method == http.MethodGet {
		h.Set("Content-Type", "application/json; charset=utf-8")
		w.Write(old)
		return
	}
	if r.Header.Get("If-Match") != current {
		http.Error(w, "changed", http.StatusConflict)
		return
	}
	if !bytes.Equal(old, next) {
		if err = backup(a.dir, old, r.Header.Get("X-Restore") == "1", time.Now()); err == nil {
			err = atomicWrite(path, next)
		}
		if err != nil {
			log.Println("Save:", err)
			http.Error(w, "save failed", http.StatusInternalServerError)
			return
		}
		h.Set("ETag", tag(next))
	}
	w.WriteHeader(http.StatusNoContent)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Run(); err != nil {
		log.Printf("Open %s manually (%v)", url, err)
	}
}

func run(port int, noBrowser bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	a := &app{host: listener.Addr().String(), dir: filepath.Join(filepath.Dir(exe), "data")}
	lock, err := openStore(a.dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	url := "http://" + a.host + "/"
	fmt.Println("Shiguang |", url, "| Ctrl+C to stop")
	if !noBrowser {
		go openBrowser(url)
	}
	server := &http.Server{
		Handler:      a,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  45 * time.Second,
	}
	return server.Serve(listener)
}

func main() {
	port := flag.Int("port", 17207, "local HTTP port (0 selects a free port)")
	noBrowser := flag.Bool("no-browser", false, "do not open the default browser")
	flag.Parse()
	if err := run(*port, *noBrowser); err != nil {
		log.Fatal(err)
	}
}
