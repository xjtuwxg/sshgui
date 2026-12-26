package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The clipboard has its own channel, because the one in the VNC protocol, as
// x11vnc implements it, only carries Latin-1 text.

const maxClipboard = 4 << 20

// The keys that copy and paste depend on the program. In terminals Ctrl+C
// interrupts, and xterm only knows the PRIMARY selection.
const (
	styleApp      = "app"      // Ctrl+C, Ctrl+V
	styleTerminal = "terminal" // Ctrl+Shift+C, Ctrl+Shift+V
	styleXterm    = "xterm"    // selecting copies, Shift+Insert pastes
)

var (
	xtermRE    = regexp.MustCompile(`(?i)"(u?xterm|u?rxvt[^"]*)"`)
	terminalRE = regexp.MustCompile(`(?i)term|"(kitty|alacritty|konsole|tilix|guake|tilda|yakuake|[^"]*ghostty|warp[^"]*|foot)"`)
	windowRE   = regexp.MustCompile(`0x[0-9a-fA-F]+`)
)

// styleOf classifies a window by the output of `xprop WM_CLASS`.
func styleOf(wmClass string) string {
	switch {
	case xtermRE.MatchString(wmClass):
		return styleXterm
	case terminalRE.MatchString(wmClass):
		return styleTerminal
	}
	return styleApp
}

// run runs an X client on the target's display.
func (t target) run(ctx context.Context, stdin io.Reader, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = t.env()
	cmd.Stdin = stdin
	if stdin != nil {
		// xclip stays in the background to serve what it was given. It must
		// not inherit a pipe, or waiting for it would never end.
		return "", cmd.Run()
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// focusStyle tells how to copy and paste in the window that has the focus.
func (t target) focusStyle(ctx context.Context) string {
	out, err := t.run(ctx, nil, "xprop", "-root", "_NET_ACTIVE_WINDOW")
	id := windowRE.FindString(out)
	if err != nil || id == "" {
		return styleApp
	}
	out, _ = t.run(ctx, nil, "xprop", "-id", id, "WM_CLASS")
	_, class, _ := strings.Cut(out, "=")
	return styleOf(class)
}

func (t target) readSelection(ctx context.Context, selection string) (string, error) {
	return t.run(ctx, nil, "xclip", "-out", "-selection", selection, "-target", "UTF8_STRING")
}

// stamp identifies the latest copy: the time at which a program took over the
// clipboard. It is "" for programs that do not tell.
func (t target) stamp(ctx context.Context) string {
	out, err := t.run(ctx, nil, "xclip", "-out", "-selection", "clipboard", "-target", "TIMESTAMP")
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", out)
}

func (t target) writeSelection(ctx context.Context, selection, text string) error {
	_, err := t.run(ctx, strings.NewReader(text), "xclip", "-in", "-selection", selection)
	return err
}

func addClipboardHandlers(mux *http.ServeMux, desk *desktop) {
	handle := func(pattern string, f func(r *http.Request, t target) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			t, err := desk.current()
			var reply any
			if err == nil {
				reply, err = f(r, t)
			}
			if err != nil {
				log.Printf("%s: %v", pattern, err)
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(reply)
		})
	}

	type styleReply struct {
		Style string `json:"style"`
	}
	handle("GET /focus", func(r *http.Request, t target) (any, error) {
		return struct {
			Style string `json:"style"`
			Stamp string `json:"stamp"`
		}{t.focusStyle(r.Context()), t.stamp(r.Context())}, nil
	})

	handle("GET /clipboard", func(r *http.Request, t target) (any, error) {
		selection := "clipboard"
		if r.URL.Query().Get("style") == styleXterm {
			selection = "primary"
		}
		text, err := t.readSelection(r.Context(), selection)
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("xclip is not installed (sudo apt install xclip)")
		}
		// Other errors mean that it is empty or holds something else than text.
		return struct {
			Text  string `json:"text"`
			Stamp string `json:"stamp"`
		}{text, t.stamp(r.Context())}, nil
	})

	// Sets the clipboard, and says which keys paste it.
	handle("POST /clipboard", func(r *http.Request, t target) (any, error) {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxClipboard+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxClipboard || !utf8.Valid(b) {
			return nil, fmt.Errorf("the clipboard takes up to %d MB of text", maxClipboard>>20)
		}
		if err := t.writeSelection(r.Context(), "clipboard", string(b)); err != nil {
			return nil, fmt.Errorf("xclip: %w", err)
		}
		style := t.focusStyle(r.Context())
		if style == styleXterm {
			// Only here: taking PRIMARY from another program would drop the
			// text selected in it, which pasting is meant to replace.
			if err := t.writeSelection(r.Context(), "primary", string(b)); err != nil {
				return nil, fmt.Errorf("xclip: %w", err)
			}
		}
		return styleReply{style}, nil
	})
}
