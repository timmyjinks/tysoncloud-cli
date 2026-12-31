#!/bin/sh
# Installs the tysoncloud CLI, or updates it:
#
#   curl -fsSL https://raw.githubusercontent.com/timmyjinks/tysoncloud-cli/main/install.sh | sh
#
# TYSONCLOUD_INSTALL_DIR  where to put it, default /usr/local/bin
# TYSONCLOUD_VERSION      a release such as v0.8.0, default the latest

set -eu

releases=https://github.com/timmyjinks/tysoncloud-cli/releases

fail() {
	echo "error: $*" >&2
	exit 1
}

download() {
	curl -fsSL --proto '=https' --retry 3 -o "$2" "$1" || fail "couldn't download $1"
}

sha256() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$1"
	else
		shasum -a 256 "$1"
	fi | cut -d ' ' -f 1
}

# Everything is in a function so that a download cut short runs nothing.
main() {
	dir=${TYSONCLOUD_INSTALL_DIR:-/usr/local/bin}
	version=${TYSONCLOUD_VERSION:-latest}

	case $dir in
	/*) ;;
	*) fail "TYSONCLOUD_INSTALL_DIR must be an absolute path, not $dir" ;;
	esac

	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "this script is for Linux and macOS. Other builds are at $releases/latest" ;;
	esac

	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "there is no build for $(uname -m)" ;;
	esac

	if [ "$version" = latest ]; then
		url=$releases/latest/download
	else
		url=$releases/download/v${version#v}
	fi

	command -v sha256sum >/dev/null || command -v shasum >/dev/null ||
		fail "sha256sum or shasum is needed to check the download"

	name=tysoncloud-$os-$arch
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	echo "Downloading $name ($version)..."
	download "$url/$name" "$tmp/$name"
	download "$url/checksums.txt" "$tmp/checksums.txt"

	want=$(awk -v name="$name" '$2 == name { print $1 }' "$tmp/checksums.txt")
	got=$(sha256 "$tmp/$name")
	[ -n "$want" ] || fail "checksums.txt has no entry for $name"
	[ "$got" = "$want" ] || fail "the checksum of $name doesn't match, so it wasn't installed. Try again"

	# Use sudo only if the directory, or creating it, needs it.
	sudo=
	if ! mkdir -p "$dir" 2>/dev/null || ! [ -w "$dir" ]; then
		command -v sudo >/dev/null ||
			fail "can't write to $dir. Set TYSONCLOUD_INSTALL_DIR to a directory you can write to"
		echo "Installing to $dir needs sudo."
		sudo=sudo
	fi
	$sudo mkdir -p "$dir"
	$sudo install -m 755 "$tmp/$name" "$dir/tysoncloud"

	echo "Installed $("$dir/tysoncloud" --version) to $dir/tysoncloud"

	found=$(command -v tysoncloud || true)
	if [ -z "$found" ]; then
		echo "$dir isn't on your PATH. Add it to run tysoncloud by name."
	elif [ "$found" != "$dir/tysoncloud" ]; then
		echo "Another copy comes first on your PATH: $found"
	fi
	echo "Next, log in with: tysoncloud auth login"
}

main
