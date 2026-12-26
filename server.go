package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/xjtuwxg/sshgui/web"
)

const forbidden = `This link is missing its token, or the token is wrong.
Run "sshgui url" on the remote machine and open the URL it prints.
`

// newHandler serves the browser client and the VNC stream. The token arrives
// once in the URL, and from then on in a cookie.
func newHandler(ctx context.Context, desk *desktop, token string, port int) http.Handler {
	// Cookies are shared between the ports of a host, so the name has the port.
	cookieName := fmt.Sprintf("sshgui_%d", port)
	valid := func(s string) bool {
		return subtle.ConstantTimeCompare([]byte(s), []byte(token)) == 1
	}

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web.NoVNC()))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web.UI(), "index.html")
	})
	mux.Handle("GET /ui/", http.StripPrefix("/ui/", http.FileServerFS(web.UI())))
	// For the client to measure the latency, and to tell a wrong token (403)
	// from a machine that is unreachable.
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /websockify", func(w http.ResponseWriter, r *http.Request) {
		serveViewer(ctx, desk, w, r)
	})

	addClipboardHandlers(mux, desk)
	// Services on other ports of this machine count as the same site, so the
	// cookie alone does not keep their pages from posting here.
	protected := http.NewCrossOriginProtection().Handler(mux)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-cache")
		if r.URL.Path == "/" && valid(r.URL.Query().Get("token")) {
			http.SetCookie(w, &http.Cookie{
				Name: cookieName, Value: token, Path: "/", MaxAge: 365 * 24 * 3600,
				HttpOnly: true, SameSite: http.SameSiteLaxMode,
			})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if c, err := r.Cookie(cookieName); err != nil || !valid(c.Value) {
			http.Error(w, forbidden, http.StatusForbidden)
			return
		}
		protected.ServeHTTP(w, r)
	})
}

// serveViewer connects one browser to the desktop, through an x11vnc process
// that lives exactly as long as the connection.
func serveViewer(ctx context.Context, desk *desktop, w http.ResponseWriter, r *http.Request) {
	maxWidth, err := parseWidth(r.URL.Query().Get("width"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	desk.viewers.Add(1)
	defer desk.viewers.Done()

	// Accept refuses requests whose Origin is another site.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		log.Printf("websocket: %v", err)
		return
	}
	defer ws.CloseNow()

	t, err := desk.current()
	if err != nil {
		log.Print(err)
		ws.Close(websocket.StatusInternalError, "no desktop to show, see: sshgui status")
		return
	}
	vnc, proc, err := startX11VNC(t, maxWidth)
	if err != nil {
		log.Print(err)
		ws.Close(websocket.StatusInternalError, "x11vnc did not start")
		return
	}
	defer proc.stop()
	defer vnc.Close()
	log.Printf("%s connected", r.RemoteAddr)
	defer log.Printf("%s disconnected", r.RemoteAddr)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws.SetReadLimit(-1)
	browser := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	go func() {
		defer cancel()
		io.Copy(vnc, browser)
	}()
	go func() {
		defer cancel()
		io.Copy(browser, vnc)
	}()

	// A laptop that goes to sleep does not close its connection, so look for
	// viewers that have silently gone away.
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, done := context.WithTimeout(ctx, 20*time.Second)
			err := ws.Ping(pingCtx)
			done()
			if err != nil {
				return
			}
		}
	}
}

// startX11VNC runs x11vnc in inetd mode, where it serves the one connection it
// is given. That leaves no VNC port open for others on this machine to find.
func startX11VNC(t target, maxWidth int) (net.Conn, *process, error) {
	ours, theirs, err := tcpPair()
	if err != nil {
		return nil, nil, err
	}
	defer theirs.Close()
	f, err := theirs.File()
	if err != nil {
		ours.Close()
		return nil, nil, err
	}
	defer f.Close()

	// -noprimary: report what is copied, not every text that is selected.
	args := []string{"-inetd", "-q", "-norc", "-nopw", "-shared", "-noprimary", "-display", t.Display}
	if size := shrink(t.Size, maxWidth); size != "" {
		args = append(args, "-scale", size)
	}
	cmd := exec.Command("x11vnc", args...)
	cmd.Env = t.env()
	cmd.Stdin, cmd.Stdout = f, f
	proc, err := startProcess(cmd)
	if err != nil {
		ours.Close()
		return nil, nil, err
	}
	return ours, proc, nil
}

// defaultWidth is for clients that do not ask for a width. A Retina laptop
// shows about this many pixels, so sending more is mostly wasted.
const defaultWidth = 2560

// parseWidth reads the widest picture a viewer wants, where 0 is no limit.
func parseWidth(s string) (int, error) {
	if s == "" {
		return defaultWidth, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n != 0 && (n < 320 || n > 16384) {
		return 0, errors.New("width must be 0, or from 320 to 16384")
	}
	return n, nil
}

// shrink returns the size that fits a desktop into maxWidth, or "" if it fits
// already.
func shrink(size string, maxWidth int) string {
	var w, h int
	if _, err := fmt.Sscanf(size, "%dx%d", &w, &h); err != nil || maxWidth == 0 || w <= maxWidth {
		return ""
	}
	return fmt.Sprintf("%dx%d", maxWidth, h*maxWidth/w)
}

// tcpPair returns two ends of a loopback connection. A Unix socket pair would
// be simpler, but x11vnc drops clients that are not TCP.
func tcpPair() (ours, theirs *net.TCPConn, err error) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, nil, err
	}
	defer ln.Close()
	ours, err = net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		return nil, nil, err
	}
	ln.SetDeadline(time.Now().Add(5 * time.Second))
	theirs, err = ln.AcceptTCP()
	if err != nil {
		ours.Close()
		return nil, nil, err
	}
	// Another local process could have connected first.
	if theirs.RemoteAddr().String() != ours.LocalAddr().String() {
		ours.Close()
		theirs.Close()
		return nil, nil, errors.New("unexpected local connection")
	}
	return ours, theirs, nil
}
