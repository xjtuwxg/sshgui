package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestAccessNeedsToken(t *testing.T) {
	h := newHandler(context.Background(), nil, "secret", 6080)
	get := func(target string, cookies ...*http.Cookie) *http.Response {
		r := httptest.NewRequest("GET", target, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result()
	}

	for _, target := range []string{"/", "/vnc.html", "/websockify", "/?token=", "/?token=wrong", "/vnc.html?token=secret"} {
		if got := get(target).StatusCode; got != http.StatusForbidden {
			t.Errorf("GET %s without a cookie: got %d, want 403", target, got)
		}
	}
	if got := get("/vnc.html", &http.Cookie{Name: "sshgui_6080", Value: "wrong"}).StatusCode; got != http.StatusForbidden {
		t.Errorf("wrong cookie: got %d, want 403", got)
	}

	login := get("/?token=secret")
	if login.StatusCode != http.StatusFound || login.Header.Get("Location") != "/vnc.html" {
		t.Fatalf("login: got %d to %q", login.StatusCode, login.Header.Get("Location"))
	}
	cookies := login.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly {
		t.Fatalf("login cookies: %v", cookies)
	}
	for _, target := range []string{"/vnc.html", "/app/ui.js", "/core/rfb.js", "/defaults.json"} {
		if got := get(target, cookies[0]).StatusCode; got != http.StatusOK {
			t.Errorf("GET %s with the cookie: got %d, want 200", target, got)
		}
	}
}

func TestParseOptions(t *testing.T) {
	for _, args := range [][]string{
		{"--virtual", "--display", ":0"}, {"--display", "host:0"}, {"--size", "big"}, {"--port", "70000"}, {"extra"},
	} {
		if _, err := parseOptions(args); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	o, err := parseOptions([]string{"--display", ":1", "--port", "7000"})
	if err != nil || o.Display != ":1" || o.Port != 7000 || o.Size != "1600x900" {
		t.Errorf("got %+v, %v", o, err)
	}
}

func TestLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	first, err := lock(dir)
	if err != nil || first == nil {
		t.Fatal("cannot take a free lock:", err)
	}
	if second, err := lock(dir); second != nil || err != nil {
		t.Errorf("second lock: got %v, %v", second, err)
	}
	first.Close()
	if again, _ := lock(dir); again == nil {
		t.Error("lock was not released")
	}
}

func TestWriteXauthority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Xauthority")
	if err := writeXauthority(path); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// family, empty address, empty number, name, 16-byte cookie
	const prefix = "\xff\xff\x00\x00\x00\x00\x00\x12MIT-MAGIC-COOKIE-1\x00\x10"
	if len(b) != len(prefix)+16 || string(b[:len(prefix)]) != prefix {
		t.Errorf("unexpected contents: %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode())
	}
}
