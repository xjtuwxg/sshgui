package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

	for _, target := range []string{"/", "/vnc.html", "/ui/app.js", "/ping", "/clipboard", "/focus", "/websockify", "/?token=", "/?token=wrong", "/vnc.html?token=secret"} {
		if got := get(target).StatusCode; got != http.StatusForbidden {
			t.Errorf("GET %s without a cookie: got %d, want 403", target, got)
		}
	}
	if got := get("/vnc.html", &http.Cookie{Name: "sshgui_6080", Value: "wrong"}).StatusCode; got != http.StatusForbidden {
		t.Errorf("wrong cookie: got %d, want 403", got)
	}

	login := get("/?token=secret")
	if login.StatusCode != http.StatusFound || login.Header.Get("Location") != "/" {
		t.Fatalf("login: got %d to %q", login.StatusCode, login.Header.Get("Location"))
	}
	cookies := login.Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly {
		t.Fatalf("login cookies: %v", cookies)
	}
	for _, target := range []string{"/", "/ui/app.js", "/ui/app.css", "/vnc.html", "/app/ui.js", "/core/rfb.js", "/defaults.json"} {
		if got := get(target, cookies[0]).StatusCode; got != http.StatusOK {
			t.Errorf("GET %s with the cookie: got %d, want 200", target, got)
		}
	}
}

func TestClipboardRefusesOtherOrigins(t *testing.T) {
	h := newHandler(context.Background(), nil, "secret", 6080)
	r := httptest.NewRequest("POST", "http://100.64.0.1:6080/clipboard", strings.NewReader("x"))
	r.AddCookie(&http.Cookie{Name: "sshgui_6080", Value: "secret"})
	r.Header.Set("Origin", "http://100.64.0.1:8000")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("got %d, want 403", w.Code)
	}
}

func TestStyleOf(t *testing.T) {
	for class, want := range map[string]string{
		`"gnome-terminal-server", "Gnome-terminal"`: styleTerminal,
		`"kitty", "kitty"`:                          styleTerminal,
		`"xterm", "XTerm"`:                          styleXterm,
		`"xterm", "UXTerm"`:                         styleXterm,
		`"google-chrome", "Google-chrome"`:          styleApp,
		`"code", "Code"`:                            styleApp,
		``:                                          styleApp,
	} {
		if got := styleOf(class); got != want {
			t.Errorf("styleOf(%s) = %s, want %s", class, got, want)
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

func TestParseWidth(t *testing.T) {
	for in, want := range map[string]int{"": defaultWidth, "0": 0, "1600": 1600} {
		if got, err := parseWidth(in); err != nil || got != want {
			t.Errorf("parseWidth(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"-1", "10", "99999", "1600x900", "-display"} {
		if _, err := parseWidth(in); err == nil {
			t.Errorf("parseWidth(%q) was accepted", in)
		}
	}
}

func TestShrink(t *testing.T) {
	for _, c := range []struct {
		size string
		max  int
		want string
	}{
		{"5120x2880", 2560, "2560x1440"}, {"3840x2160", 2560, "2560x1440"},
		{"2560x1440", 2560, ""}, {"1600x900", 2560, ""}, {"5120x2880", 0, ""},
	} {
		if got := shrink(c.size, c.max); got != c.want {
			t.Errorf("shrink(%s, %d) = %q, want %q", c.size, c.max, got, c.want)
		}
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
