#!/bin/sh
# Installs or updates sshgui on Debian, Ubuntu and JetPack:
#   curl -fsSL https://github.com/xjtuwxg/sshgui/releases/latest/download/install.sh | sh
set -eu

base=${SSHGUI_BASE_URL:-https://github.com/xjtuwxg/sshgui/releases/latest/download}

fail() { echo "sshgui install: $*" >&2; exit 1; }

main() {
	command -v apt-get >/dev/null || fail "this installer needs apt (Debian, Ubuntu, JetPack)"
	arch=$(dpkg --print-architecture)
	case $arch in
		arm64 | amd64) ;;
		*) fail "no package for $arch (only arm64 and amd64)" ;;
	esac
	sudo=
	[ "$(id -u)" = 0 ] || sudo=sudo

	deb=sshgui_$arch.deb
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	chmod 755 "$tmp" # apt reads the package as another user
	cd "$tmp"
	curl -fsSLO "$base/$deb" || fail "could not download $base/$deb"
	curl -fsSLO "$base/SHA256SUMS" || fail "could not download $base/SHA256SUMS"
	grep " $deb\$" SHA256SUMS | sha256sum -c - >/dev/null || fail "checksum mismatch"

	$sudo apt-get update
	$sudo apt-get install -y "./$deb" </dev/null
	echo
	echo "Installed. Run: sshgui"
}

# In a function, so that a download cut short runs nothing.
main
