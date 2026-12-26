// sshgui: start it over SSH, get a URL, open this machine's desktop in a browser.
package main

import (
	"flag"
	"fmt"
	"os"
	"regexp"
)

var version = "dev"

const usage = `sshgui - open this machine's desktop in a browser

Usage:
  sshgui [start] [options]   start in the background and print the URL
  sshgui url                 print the URL again
  sshgui status              show what is running
  sshgui stop                stop it
  sshgui version

Options for start:
  --virtual          use a new virtual desktop, even if a real one is running
  --display :N       use this X display (default: find the running desktop,
                     else create a virtual one)
  --size WxH         size of the virtual desktop (default 1600x900)
  --session CMD      command that starts the virtual desktop's session
  --listen IP        address to listen on (default: this machine's Tailscale IP)
  --port N           port (default: the last one used, else 6080)
`

// options is what `start` passes on to the background process.
type options struct {
	Virtual bool   `json:"virtual"`
	Display string `json:"display"`
	Size    string `json:"size"`
	Session string `json:"session"`
	Listen  string `json:"listen"`
	Port    int    `json:"port"`
}

func main() {
	args := os.Args[1:]
	cmd := "start"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}

	var err error
	switch cmd {
	case "start":
		err = cmdStart(args)
	case "url":
		err = cmdURL()
	case "status":
		err = cmdStatus()
	case "stop":
		err = cmdStop()
	case "version":
		fmt.Println("sshgui", version)
	case "help":
		fmt.Print(usage)
	case daemonCommand:
		err = runDaemon(args)
	default:
		err = fmt.Errorf("unknown command %q (see: sshgui help)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sshgui:", err)
		os.Exit(1)
	}
}

var (
	sizeRE    = regexp.MustCompile(`^[1-9][0-9]{2,4}x[1-9][0-9]{2,4}$`)
	displayRE = regexp.MustCompile(`^:[0-9]+(\.[0-9]+)?$`)
)

func parseOptions(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.BoolVar(&o.Virtual, "virtual", false, "")
	fs.StringVar(&o.Display, "display", "", "")
	fs.StringVar(&o.Size, "size", "1600x900", "")
	fs.StringVar(&o.Session, "session", "", "")
	fs.StringVar(&o.Listen, "listen", "", "")
	fs.IntVar(&o.Port, "port", 0, "")
	showVersion := fs.Bool("version", false, "")
	fs.Parse(args)
	if *showVersion {
		fmt.Println("sshgui", version)
		os.Exit(0)
	}

	switch {
	case fs.NArg() > 0:
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case o.Virtual && o.Display != "":
		return o, fmt.Errorf("--virtual and --display cannot be used together")
	case o.Display != "" && !displayRE.MatchString(o.Display):
		return o, fmt.Errorf("--display must look like :0")
	case !sizeRE.MatchString(o.Size):
		return o, fmt.Errorf("--size must look like 1600x900")
	case o.Port < 0 || o.Port > 65535:
		return o, fmt.Errorf("--port must be between 1 and 65535")
	}
	return o, nil
}
