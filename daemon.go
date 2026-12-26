package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// daemonCommand is the hidden subcommand the background process runs as.
const daemonCommand = "__daemon"

const defaultPort = 6080

// settings outlive the process, so that the URL stays the same (and
// bookmarkable) from one start to the next.
type settings struct {
	Token string `json:"token"`
	Port  int    `json:"port"`
}

// status describes the running daemon. It is what the daemon reports back once
// it is up, and what `url`, `status` and `stop` read.
type status struct {
	PID     int    `json:"pid"`
	URL     string `json:"url"`
	IP      string `json:"ip"`
	Port    int    `json:"port"`
	Display string `json:"display"`
	Error   string `json:"error,omitempty"`
}

// stateDir is deliberately not under $XDG_RUNTIME_DIR: systemd deletes that
// when the user's last SSH session ends.
func stateDir() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	dir := filepath.Join(base, "sshgui")
	return dir, os.MkdirAll(dir, 0o700)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// lock takes the lock the daemon holds for as long as it lives. A nil file
// means that a daemon is running.
func lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		f.Close()
		return nil, nil
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// running returns the running daemon's status, or nil if there is none.
func running() (*status, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	f, err := lock(dir)
	if err != nil {
		return nil, err
	}
	if f != nil {
		f.Close()
		return nil, nil
	}
	var st status
	if err := readJSON(filepath.Join(dir, "status.json"), &st); err != nil {
		return nil, fmt.Errorf("sshgui is starting or stopping, try again in a moment (%v)", err)
	}
	return &st, nil
}

func cmdStart(args []string) error {
	opts, err := parseOptions(args)
	if err != nil {
		return err
	}
	st, err := running()
	if err != nil {
		return err
	}
	if st != nil {
		printReady(st)
		if len(args) > 0 {
			fmt.Println("\nIt was already running, so your options were not applied. Run `sshgui stop` first.")
		}
		return nil
	}

	dir, err := stateDir()
	if err != nil {
		return err
	}
	logPath := filepath.Join(dir, "sshgui.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	ready, readyW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer ready.Close()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(opts)
	if err != nil {
		return err
	}
	// Setsid detaches the daemon from this terminal, so it gets no SIGHUP when
	// the SSH connection goes away.
	cmd := exec.Command(exe, daemonCommand, string(encoded))
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.ExtraFiles = []*os.File{readyW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	readyW.Close()

	line, err := bufio.NewReader(ready).ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("the background process stopped unexpectedly, see %s", logPath)
	}
	st = &status{}
	if err := json.Unmarshal(line, st); err != nil {
		return err
	}
	if st.Error != "" {
		return errors.New(st.Error)
	}
	printReady(st)
	return nil
}

func printReady(st *status) {
	fmt.Printf("Desktop ready. Open this in your browser:\n\n  %s\n\n", st.URL)
	if ip := net.ParseIP(st.IP); ip != nil && ip.IsLoopback() {
		fmt.Printf("No Tailscale address was found, so it only listens on this machine.\n"+
			"Run this on your computer first:\n\n  ssh -N -L %d:%s <this machine>\n\n",
			st.Port, net.JoinHostPort(st.IP, strconv.Itoa(st.Port)))
	}
	fmt.Printf("Showing %s\n", st.Display)
	fmt.Println("It keeps running after you log out. To stop it: sshgui stop")
}

func cmdURL() error {
	st, err := running()
	if err != nil {
		return err
	}
	if st == nil {
		return errors.New("not running (start it with: sshgui)")
	}
	fmt.Println(st.URL)
	return nil
}

func cmdStatus() error {
	st, err := running()
	if err != nil {
		return err
	}
	if st == nil {
		fmt.Println("not running")
		return nil
	}
	fmt.Printf("running (pid %d)\nurl:     %s\ndesktop: %s\n", st.PID, st.URL, st.Display)
	return nil
}

func cmdStop() error {
	st, err := running()
	if err != nil {
		return err
	}
	if st == nil {
		fmt.Println("not running")
		return nil
	}
	if err := syscall.Kill(st.PID, syscall.SIGTERM); err != nil {
		return err
	}
	for range 100 {
		time.Sleep(100 * time.Millisecond)
		if st, err := running(); err == nil && st == nil {
			fmt.Println("stopped")
			return nil
		}
	}
	return fmt.Errorf("pid %d is still shutting down", st.PID)
}

// runDaemon is the background process. It reports to its parent on fd 3.
func runDaemon(args []string) error {
	ready := os.NewFile(3, "ready")
	syscall.CloseOnExec(3)
	report := func(st status) {
		json.NewEncoder(ready).Encode(st)
		ready.Close()
	}
	fail := func(err error) error {
		report(status{Error: err.Error()})
		return err
	}

	var opts options
	if len(args) != 1 {
		return errors.New("internal command")
	}
	if err := json.Unmarshal([]byte(args[0]), &opts); err != nil {
		return fail(err)
	}
	dir, err := stateDir()
	if err != nil {
		return fail(err)
	}
	held, err := lock(dir)
	if err != nil {
		return fail(err)
	}
	if held == nil {
		return fail(errors.New("another start is in progress"))
	}
	defer held.Close()
	statusPath := filepath.Join(dir, "status.json")
	os.Remove(statusPath)

	if _, err := exec.LookPath("x11vnc"); err != nil {
		return fail(errors.New("x11vnc is not installed (sudo apt install x11vnc)"))
	}

	settingsPath := filepath.Join(dir, "settings.json")
	var set settings
	if err := readJSON(settingsPath, &set); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("%s: %w", settingsPath, err))
	}
	if set.Token == "" {
		b := make([]byte, 16)
		rand.Read(b)
		set.Token = hex.EncodeToString(b)
	}

	ln, err := listen(opts, set.Port)
	if err != nil {
		return fail(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	set.Port = addr.Port
	if err := writeJSON(settingsPath, set); err != nil {
		return fail(err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	signal.Ignore(syscall.SIGHUP)

	desk := newDesktop(opts, dir)
	defer desk.close()

	st := status{PID: os.Getpid(), IP: addr.IP.String(), Port: addr.Port}
	host := net.JoinHostPort(st.IP, strconv.Itoa(st.Port))
	if addr.IP.IsUnspecified() {
		name, _ := os.Hostname()
		host = net.JoinHostPort(name, strconv.Itoa(st.Port))
	}
	st.URL = (&url.URL{Scheme: "http", Host: host, Path: "/", RawQuery: "token=" + set.Token}).String()

	// The desktop can change later (a logout, say), which updates the status.
	desk.onChange = func(t target) {
		st.Display = t.String()
		if err := writeJSON(statusPath, st); err != nil {
			log.Print(err)
		}
	}
	if _, err := desk.current(); err != nil {
		return fail(err)
	}

	srv := &http.Server{
		Handler:           newHandler(ctx, desk, set.Token, addr.Port),
		ReadHeaderTimeout: 10 * time.Second,
	}
	defer os.Remove(statusPath)
	report(st)
	log.Printf("listening on %s, showing %s", ln.Addr(), st.Display)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		log.Print("stopping")
		srv.Close()
		desk.waitViewers(5 * time.Second)
		return nil
	}
}

// listen opens the port: exactly the one asked for, else the previous one or
// the first free one after it.
func listen(opts options, previous int) (net.Listener, error) {
	ip := opts.Listen
	if ip == "" {
		ip = tailscaleIP()
	}
	if ip == "" {
		ip = "127.0.0.1"
	}
	if net.ParseIP(ip) == nil {
		return nil, fmt.Errorf("--listen needs an IP address, not %q", ip)
	}
	if opts.Port != 0 {
		return net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(opts.Port)))
	}
	first := previous
	if first == 0 {
		first = defaultPort
	}
	var err error
	for port := first; port < first+20 && port <= 65535; port++ {
		var ln net.Listener
		if ln, err = net.Listen("tcp", net.JoinHostPort(ip, strconv.Itoa(port))); err == nil {
			return ln, nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			break
		}
	}
	return nil, err
}

// tailscaleIP returns the IPv4 address of the Tailscale interface, or "".
func tailscaleIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if !strings.HasPrefix(iface.Name, "tailscale") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return n.IP.String()
			}
		}
	}
	return ""
}
