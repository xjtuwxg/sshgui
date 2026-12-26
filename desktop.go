package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// target is an X display that viewers can be connected to.
type target struct {
	Display string // ":0"
	Auth    string // Xauthority file, "" if none is needed
	Size    string // "1920x1080"
	Virtual bool
}

func (t target) String() string {
	kind := "the running desktop"
	if t.Virtual {
		kind = "a virtual desktop"
	}
	return fmt.Sprintf("%s (display %s, %s)", kind, t.Display, t.Size)
}

func (t target) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		// These would point at the SSH session's own (forwarded) display, or at
		// a session that ends with the SSH login.
		case "DISPLAY", "XAUTHORITY", "WAYLAND_DISPLAY", "XDG_SESSION_TYPE",
			"XDG_SESSION_ID", "DBUS_SESSION_BUS_ADDRESS",
			"SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY":
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "DISPLAY="+t.Display)
	if t.Auth != "" {
		env = append(env, "XAUTHORITY="+t.Auth)
	}
	return env
}

// desktop decides which display viewers see. It is asked again for every
// viewer, so it follows a desktop that logs out and comes back.
type desktop struct {
	opts     options
	dir      string
	onChange func(target)

	mu      sync.Mutex
	target  *target
	virtual *virtualDesktop

	viewers sync.WaitGroup
}

func newDesktop(opts options, dir string) *desktop {
	return &desktop{opts: opts, dir: dir}
}

// current returns a display that is up right now, creating a virtual one if
// need be.
func (d *desktop) current() (target, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.target != nil {
		if t, err := probe(d.target.Display, d.target.Auth); err == nil {
			t.Virtual = d.target.Virtual
			return d.set(t), nil
		}
		log.Printf("display %s is gone", d.target.Display)
	}

	if !d.opts.Virtual {
		t, err := findDisplay(d.opts.Display)
		if err == nil {
			return d.set(t), nil
		}
		if d.opts.Display != "" {
			return target{}, err
		}
		log.Printf("no running desktop to show: %v", err)
	}

	if d.virtual != nil {
		d.virtual.stop()
		d.virtual = nil
	}
	v, t, err := startVirtual(d.opts, d.dir)
	if err != nil {
		return target{}, err
	}
	d.virtual = v
	return d.set(t), nil
}

func (d *desktop) set(t target) target {
	if d.target == nil || *d.target != t {
		d.target = &t
		d.onChange(t)
	}
	return t
}

func (d *desktop) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.virtual != nil {
		d.virtual.stop()
	}
}

func (d *desktop) waitViewers(limit time.Duration) {
	done := make(chan struct{})
	go func() { d.viewers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

// findDisplay looks for a running X desktop that this user may connect to.
// With a display given, only that one is considered.
func findDisplay(display string) (target, error) {
	displays := []string{display}
	if display == "" {
		displays = localDisplays()
	}
	if len(displays) == 0 {
		return target{}, errors.New("no X server is running")
	}
	var errs []error
	for _, disp := range displays {
		var lastErr error
		for _, auth := range authCandidates() {
			t, err := probe(disp, auth)
			if err == nil {
				return t, nil
			}
			lastErr = err
		}
		errs = append(errs, lastErr)
	}
	return target{}, errors.Join(errs...)
}

func localDisplays() []string {
	sockets, _ := filepath.Glob("/tmp/.X11-unix/X*")
	var nums []int
	for _, s := range sockets {
		if n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(s), "X")); err == nil {
			nums = append(nums, n)
		}
	}
	sort.Ints(nums)
	displays := make([]string, len(nums))
	for i, n := range nums {
		displays[i] = ":" + strconv.Itoa(n)
	}
	return displays
}

// authCandidates lists the places where display managers and startx keep the
// cookie of a desktop session. "" means trying without one.
func authCandidates() []string {
	files := []string{fmt.Sprintf("/run/user/%d/gdm/Xauthority", os.Getuid())}
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".Xauthority"))
	}
	if os.Getuid() == 0 {
		for _, pattern := range []string{
			"/run/user/*/gdm/Xauthority", "/home/*/.Xauthority",
			"/run/lightdm/root/*", "/run/sddm/*",
		} {
			m, _ := filepath.Glob(pattern)
			files = append(files, m...)
		}
	}
	var found []string
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Size() > 0 {
			found = append(found, f)
		}
	}
	return append(found, "")
}

var dimensionsRE = regexp.MustCompile(`(?m)^\s*dimensions:\s+(\d+x\d+) pixels`)

// probe checks that a display accepts us and can be captured.
func probe(display, auth string) (target, error) {
	t := target{Display: display, Auth: auth}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "xdpyinfo")
	cmd.Env = t.env()
	if auth == "" {
		// Without this Xlib would fall back to ~/.Xauthority.
		cmd.Env = append(cmd.Env, "XAUTHORITY=/dev/null")
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return t, errors.New("xdpyinfo is not installed (sudo apt install x11-utils)")
	}
	if err != nil {
		return t, fmt.Errorf("cannot open display %s: %s", display, firstLine(stderr.String(), err))
	}
	if bytes.Contains(out, []byte("XWAYLAND")) {
		return t, fmt.Errorf("display %s belongs to a Wayland session, which cannot be captured "+
			"(choose an Xorg session at the login screen)", display)
	}
	m := dimensionsRE.FindSubmatch(out)
	if m == nil {
		return t, fmt.Errorf("display %s reports no size", display)
	}
	t.Size = string(m[1])
	return t, nil
}

func firstLine(s string, fallback error) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return fallback.Error()
}

// virtualDesktop is an Xvfb server and the desktop session running in it.
type virtualDesktop struct {
	xvfb, session *process
}

// firstVirtualDisplay is high, to stay clear of the numbers that display
// managers hand out.
const firstVirtualDisplay = 90

func startVirtual(opts options, dir string) (*virtualDesktop, target, error) {
	var none target
	if _, err := exec.LookPath("Xvfb"); err != nil {
		return nil, none, errors.New("no running desktop was found, and Xvfb is not installed " +
			"to create a virtual one (sudo apt install xvfb)")
	}
	session, err := sessionCommand(opts.Session)
	if err != nil {
		return nil, none, err
	}

	num := firstVirtualDisplay
	for ; ; num++ {
		_, errSocket := os.Lstat(fmt.Sprintf("/tmp/.X11-unix/X%d", num))
		_, errLock := os.Lstat(fmt.Sprintf("/tmp/.X%d-lock", num))
		if os.IsNotExist(errSocket) && os.IsNotExist(errLock) {
			break
		}
	}
	t := target{Display: ":" + strconv.Itoa(num), Auth: filepath.Join(dir, "Xauthority"), Virtual: true}
	if err := writeXauthority(t.Auth); err != nil {
		return nil, none, err
	}

	v := &virtualDesktop{}
	cmd := exec.Command("Xvfb", t.Display, "-screen", "0", opts.Size+"x24",
		"-auth", t.Auth, "-nolisten", "tcp", "-noreset")
	if v.xvfb, err = startProcess(cmd); err != nil {
		return nil, none, err
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		up, err := probe(t.Display, t.Auth)
		if err == nil {
			t.Size = up.Size
			break
		}
		if v.xvfb.exited() || time.Now().After(deadline) {
			v.stop()
			return nil, none, fmt.Errorf("the virtual desktop did not start: %w", err)
		}
	}

	log.Printf("starting session %q on %s", session, t.Display)
	cmd = exec.Command(session[0], session[1:]...)
	cmd.Env = append(t.env(), "XDG_SESSION_TYPE=x11")
	if cmd.Dir, err = os.UserHomeDir(); err != nil {
		cmd.Dir = "/"
	}
	if v.session, err = startProcess(cmd); err != nil {
		v.stop()
		return nil, none, err
	}
	// Logging out of the virtual desktop ends its X server too; the next
	// viewer gets a new one.
	go func() {
		<-v.session.done
		log.Print("the virtual desktop's session ended")
		v.xvfb.stop()
	}()
	return v, t, nil
}

func (v *virtualDesktop) stop() {
	if v.session != nil {
		v.session.stop()
	}
	v.xvfb.stop()
}

// sessionCommand picks what runs in the virtual desktop. GNOME and Unity are
// not in the list: without a GPU they are too slow to be a sensible default.
func sessionCommand(custom string) ([]string, error) {
	var inner []string
	if custom != "" {
		inner = []string{"sh", "-c", custom}
	} else {
		for _, name := range []string{
			"startxfce4", "startlxde", "startlxqt", "mate-session", "openbox-session",
		} {
			if _, err := exec.LookPath(name); err == nil {
				inner = []string{name}
				break
			}
		}
		if inner == nil {
			return nil, errors.New("no running desktop was found, and no lightweight desktop is " +
				"installed for a virtual one (sudo apt install openbox xterm, or xfce4)")
		}
		if inner[0] == "openbox-session" {
			// Bare openbox is an empty screen; give it something to start from.
			inner = []string{"sh", "-c", "(x-terminal-emulator || xterm) & exec openbox-session"}
		}
	}
	if _, err := exec.LookPath("dbus-run-session"); err == nil {
		inner = append([]string{"dbus-run-session", "--"}, inner...)
	}
	return inner, nil
}

// writeXauthority creates an Xauthority file with one new cookie, valid for
// any display. The format is a sequence of big-endian, length-prefixed fields.
func writeXauthority(path string) error {
	const familyWild = 0xffff
	cookie := make([]byte, 16)
	rand.Read(cookie)
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint16(familyWild))
	for _, field := range [][]byte{nil, nil, []byte("MIT-MAGIC-COOKIE-1"), cookie} {
		binary.Write(&b, binary.BigEndian, uint16(len(field)))
		b.Write(field)
	}
	return os.WriteFile(path, b.Bytes(), 0o600)
}

// process is a child in its own process group, so that stopping it also stops
// whatever it started.
type process struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func startProcess(cmd *exec.Cmd) (*process, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if cmd.Stdout == nil {
		cmd.Stdout = os.Stdout
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, done: make(chan struct{})}
	go func() {
		cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// stop ends the process group: politely first, as x11vnc has keyboard settings
// to restore and X servers have lock files to remove.
func (p *process) stop() {
	if p.exited() {
		return
	}
	syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-p.done
	}
}
