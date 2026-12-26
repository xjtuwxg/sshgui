# sshgui

Start it over SSH, get a URL, open the machine's desktop in your browser.

```console
jetson$ sshgui
Desktop ready. Open this in your browser:

  http://100.101.102.103:6080/?token=…

Showing the running desktop (display :0, 1920x1080)
It keeps running after you log out. To stop it: sshgui stop
```

Made for boards such as the Jetson Nano that are only reachable over Tailscale.
Nothing needs installing on the computer you view from.

## Install

On the remote machine (Debian, Ubuntu or JetPack; arm64 or amd64):

```sh
curl -fsSL https://github.com/xjtuwxg/sshgui/releases/latest/download/install.sh | sh
```

Run it again to update. To remove it: `sudo apt remove sshgui`.

## Use

| Command | |
| :-- | :-- |
| `sshgui` | start in the background and print the URL |
| `sshgui url` | print the URL again |
| `sshgui status` | show what is running |
| `sshgui stop` | stop it |
| `sshgui --virtual --size 1920x1080` | use a separate virtual desktop |

`sshgui help` lists every option. The URL stays the same between starts, so you
can bookmark it. sshgui does not start by itself after a reboot.

**Which desktop you see.** If you are logged in to an Xorg desktop on the
machine, you see that one, GPU included. Otherwise sshgui creates a virtual
desktop with the first of Xfce, LXDE, LXQt, MATE or Openbox that is installed.
Openbox comes with the package and is bare: a terminal and a right-click menu.
For a full desktop, `sudo apt install xfce4`.

A virtual desktop renders OpenGL on the CPU. For GPU rendering without a
monitor, turn on automatic login so that the real desktop is running, or plug in
an HDMI dummy plug.

**The toolbar** hides itself. Move the pointer to the small grip at the top of
the page to bring it back, or pin it to keep it there.

- **Mode.** *Sharp* sends a picture up to 2560 pixels wide. *Data Saver* sends up
  to 1600 pixels with stronger compression, about a quarter of the data; use it
  on a slow connection. Under *Advanced* you can change the width and the quality
  of each mode. The browser remembers your choice.
- **Statistics** shows the picture size, data rate and latency.
- **Clipboard** shows the shared text, for when the shortcuts below do not fit.

**Copy and paste** work between the two machines, in any language. On a Mac use
⌘C, ⌘X and ⌘V; sshgui sends what the focused program expects, such as
Ctrl+Shift+C in a terminal. Ctrl+C and the programs' own menus copy to your
computer too. Only text is shared, up to 4 MB.

**Switching windows.** Browsers on macOS cannot see ⌘Tab, so on a Mac use ⌥Tab,
and ⇧⌥Tab to go back. It can be turned off in the toolbar's mode panel.

There is no sound. noVNC's own page, with an on-screen keyboard for touch
devices, is still at `/vnc.html`.

## Security

- It listens only on the Tailscale address, so traffic is encrypted by
  Tailscale. If there is no Tailscale interface it listens on `127.0.0.1` and
  prints the `ssh -L` command to use. Avoid `--listen` with a public address:
  the page itself is plain HTTP.
- Anyone who has the URL and can reach the address controls the desktop. For a
  new token, run `sshgui stop`, delete `~/.local/state/sshgui/settings.json`,
  and start it again.
- No VNC port is opened.

## Troubleshooting

- The log is `~/.local/state/sshgui/sshgui.log`.
- Wayland sessions cannot be captured; pick an Xorg session at the login screen.
- If it stops when you log out, the machine has `KillUserProcesses=yes` in
  `logind.conf` (not the default on Ubuntu). Set it to `no`.

## How it works

One static Go binary contains the web server and [noVNC](https://github.com/novnc/noVNC).
For each browser that connects it runs one `x11vnc`, which exits when the browser
leaves. Virtual desktops run in `Xvfb`.

## Release

```sh
make test
make dist VERSION=0.1.0   # packages in dist/
```

Pushing a tag such as `v0.1.0` builds the packages and publishes them on GitHub.

## License

MIT. The bundled noVNC 1.7.0 in `web/novnc` is under MPL-2.0 and other licenses,
see [its license file](web/novnc/LICENSE.txt).
