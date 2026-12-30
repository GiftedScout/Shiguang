package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testAddress = "127.0.0.1:17207"
	testOrigin  = "http://" + testAddress
	withYear    = `{"version":1,"years":{"2027":{"days":{},"notes":[],"reviews":{}}},"todos":[],"ideas":[]}`
)

func newApp(t *testing.T) *app {
	t.Helper()
	a := &app{host: testAddress, dir: filepath.Join(t.TempDir(), "data")}
	lock, err := openStore(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	return a
}

func request(method, data, etag string) *http.Request {
	r := httptest.NewRequest(method, testOrigin+"/journal", strings.NewReader(data))
	r.Header.Set("X-Shiguang", "1")
	if method == "PUT" {
		r.Header.Set("Origin", testOrigin)
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
		r.Header.Set("If-Match", etag)
	}
	return r
}

func serve(a *app, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w
}

func checkStatus(t *testing.T, a *app, r *http.Request, code int) *httptest.ResponseRecorder {
	t.Helper()
	w := serve(a, r)
	if w.Code != code {
		t.Fatalf("%s %s: got status %d, want %d", r.Method, r.URL, w.Code, code)
	}
	return w
}

func checkJournal(t *testing.T, a *app, want string) string {
	t.Helper()
	w := checkStatus(t, a, request("GET", "", ""), 200)
	if w.Body.String() != want || w.Header().Get("ETag") != tag([]byte(want)) {
		t.Fatal("wrong journal or ETag")
	}
	return w.Header().Get("ETag")
}

func TestLocalOnly(t *testing.T) {
	a := newApp(t)
	w := checkStatus(t, a, httptest.NewRequest("GET", testOrigin+"/", nil), 200)
	if w.Body.String() != indexHTML || w.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("missing embedded page or security headers")
	}
	checkStatus(t, a, httptest.NewRequest("GET", testOrigin+"/data/journal.json", nil), 404)
	checkStatus(t, a, httptest.NewRequest("GET", testOrigin+"/journal", nil), 404)
	r := request("GET", "", "")
	r.Host = "untrusted.invalid"
	checkStatus(t, a, r, 403)
	r = request("GET", "", "")
	r.Header.Set("Origin", "https://untrusted.invalid")
	checkStatus(t, a, r, 403)
	checkStatus(t, a, request("POST", "", ""), 405)
	for _, origin := range []string{"", "null", "http://127.0.0.1:9000"} {
		r = request("PUT", withYear, tag([]byte(emptyJournal)))
		r.Header.Set("Origin", origin)
		checkStatus(t, a, r, 403)
	}
	r = request("PUT", withYear, tag([]byte(emptyJournal)))
	r.Header.Set("Content-Type", "text/plain")
	checkStatus(t, a, r, 403)
	checkJournal(t, a, emptyJournal)
}

func TestUpdateAndRestore(t *testing.T) {
	a := newApp(t)
	initial := checkJournal(t, a, emptyJournal)
	checkStatus(t, a, request("PUT", withYear, ""), 409)
	w := checkStatus(t, a, request("PUT", withYear, initial), 204)
	updated := checkJournal(t, a, withYear)
	if w.Header().Get("ETag") != updated || initial == updated {
		t.Fatal("update did not return new ETag")
	}
	checkStatus(t, a, request("PUT", emptyJournal, initial), 409)
	checkStatus(t, a, request("PUT", withYear, updated), 204)
	r := request("PUT", emptyJournal, updated)
	r.Header.Set("X-Restore", "1")
	checkStatus(t, a, r, 204)
	checkJournal(t, a, emptyJournal)
	files, err := filepath.Glob(filepath.Join(a.dir, "backups", "*.json"))
	if err != nil || len(files) != 2 {
		t.Fatalf("expected hourly and import backups, got %v: %v", files, err)
	}
	for _, path := range files {
		want := emptyJournal
		if strings.HasPrefix(filepath.Base(path), "before-import-") {
			want = withYear
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatalf("wrong backup: %s (%v)", path, err)
		}
	}
}

func TestConcurrentTabs(t *testing.T) {
	a := newApp(t)
	initial := checkJournal(t, a, emptyJournal)
	results := make(chan int, 2)
	for _, next := range []string{withYear, strings.Replace(withYear, "2027", "2028", 1)} {
		go func(data string) {
			results <- serve(a, request("PUT", data, initial)).Code
		}(next)
	}
	x, y := <-results, <-results
	if !(x == 204 && y == 409 || x == 409 && y == 204) {
		t.Fatalf("expected one success and one conflict, got %d, %d", x, y)
	}
}

func TestRejectBadJournal(t *testing.T) {
	a := newApp(t)
	initial := checkJournal(t, a, emptyJournal)
	for _, data := range []string{
		`{}`, `null`, `{"version":1}`, `{"days":{},"notes":[]}`, withYear + "{}",
		strings.Replace(withYear, "2027", "today", 1),
		strings.Replace(withYear, `"version":1`, `"version":2`, 1),
		strings.Replace(withYear, `"days":{}`, `"days":null`, 1),
		strings.Replace(withYear, `"notes":[]`, `"notes":{}`, 1),
		strings.Replace(withYear, `"reviews":{}`, `"reviews":[]`, 1),
		strings.Replace(withYear, `"todos":[]`, `"todos":null`, 1),
		strings.Replace(withYear, `"ideas":[]`, `"ideas":null`, 1),
	} {
		checkStatus(t, a, request("PUT", data, initial), 400)
	}
	checkJournal(t, a, emptyJournal)
}

func TestFailClosed(t *testing.T) {
	a := newApp(t)
	if another, err := openStore(a.dir); err == nil {
		another.Close()
		t.Fatal("second instance acquired the lock")
	}
	initial := checkJournal(t, a, emptyJournal)
	if err := os.WriteFile(filepath.Join(a.dir, "backups"), []byte("not a folder"), 0600); err != nil {
		t.Fatal(err)
	}
	checkStatus(t, a, request("PUT", withYear, initial), 500)
	checkJournal(t, a, emptyJournal)
	path := filepath.Join(a.dir, "journal.json")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := initialize(a.dir); err != nil {
		t.Fatal(err)
	}
	checkStatus(t, a, request("GET", "", ""), 503)
	checkStatus(t, a, request("PUT", withYear, initial), 503)
	if b, err := os.ReadFile(path); err != nil || string(b) != "broken" {
		t.Fatal("damaged journal was replaced")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if initialize(a.dir) == nil {
		t.Fatal("reinitialized a non-empty directory")
	}
}
