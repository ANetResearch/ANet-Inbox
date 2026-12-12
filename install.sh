#!/bin/sh
# Install ANet Inbox for the current user, without sudo.
#
# The script downloads one release asset of ANet Inbox (the binary for this
# system) and the checksum file of the same release, verifies the binary's
# SHA-256 against that file, and installs it to ~/.local/bin. On Linux it
# also writes a systemd user unit, which it does not enable or start. It
# prints what it will do and asks before doing it; --yes answers for
# non-interactive use. It runs nothing it downloads.
#
# Usage: sh install.sh [--yes] [--version V] [--prefix DIR] [--no-service]
#                      [--base-url URL]
#
# Read it before running it. It is meant to be downloaded, read and run,
# not piped into a shell.

set -eu

VERSION=0.3.0
REPO_URL=https://github.com/ANetResearch/ANet-Inbox

usage() {
	cat <<'EOF'
Usage: sh install.sh [options]

Installs ANet Inbox for the current user: the binary to PREFIX/bin and, on
Linux, a systemd user unit. Nothing is installed outside the home directory
and sudo is never used.

Options:
  --yes            do not ask for confirmation (non-interactive use)
  --version V      the release to install (default: the script's own, 0.3.0)
  --prefix DIR     install the binary to DIR/bin (default: ~/.local)
  --no-service     do not write the systemd user unit
  --base-url URL   where the release's files are (default: the GitHub release
                   of the version); https:// or, for testing, file://
  --help           show this text
EOF
}

die() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

yes=0
service=1
prefix=
base_url=
while [ $# -gt 0 ]; do
	case $1 in
	--yes | -y) yes=1 ;;
	--no-service) service=0 ;;
	--version)
		[ $# -ge 2 ] || die "--version needs a value"
		VERSION=$2
		shift
		;;
	--prefix)
		[ $# -ge 2 ] || die "--prefix needs a value"
		prefix=$2
		shift
		;;
	--base-url)
		[ $# -ge 2 ] || die "--base-url needs a value"
		base_url=$2
		shift
		;;
	--help | -h)
		usage
		exit 0
		;;
	*) die "unknown option: $1 (see --help)" ;;
	esac
	shift
done

# The version is a release number, nothing else: it becomes part of a URL.
case $VERSION in
'' | *[!0-9A-Za-z.-]* | .* | *..*) die "not a release version: $VERSION" ;;
esac

[ "$(id -u)" -ne 0 ] || die "run this as the user who will run the Inbox, not as root; it installs to that user's home and never uses sudo"
[ -n "${HOME:-}" ] && [ -d "$HOME" ] || die "HOME is not set to a directory"

# The system, and the release asset that matches it.
case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) die "unsupported system $(uname -s); releases exist for Linux (amd64, arm64) and macOS (arm64)" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "unsupported processor $(uname -m); releases exist for amd64 and arm64" ;;
esac
[ "$os/$arch" != darwin/amd64 ] || die "no release for macOS on Intel processors; build from source (see the documentation)"
asset=anet-inbox-$os-$arch
sums=SHA256SUMS

[ -n "$prefix" ] || prefix=$HOME/.local
case $prefix in
/*) ;;
*) die "--prefix must be an absolute path" ;;
esac
bin_dir=$prefix/bin
target=$bin_dir/anet-inbox
inbox_dir=${ANET_INBOX_DIR:-$HOME/.anet-inbox}
unit_dir=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
unit=$unit_dir/anet-inbox.service

[ -n "$base_url" ] || base_url=$REPO_URL/releases/download/v$VERSION
base_url=${base_url%/}
case $base_url in
https://* | file:///*) ;;
*) die "--base-url must start with https:// (or file:// for a local copy)" ;;
esac

# A systemd unit takes paths as they are only when they need no quoting.
[ "$os" = linux ] || service=0
if [ "$service" -eq 1 ]; then
	for p in "$target" "$inbox_dir" "$HOME"; do
		case $p in
		*[!A-Za-z0-9._/@+-]*)
			printf 'install.sh: the path %s needs quoting in a systemd unit; the unit is not written.\n' "$p" >&2
			service=0
			;;
		esac
	done
fi

# Tools.
if [ "${base_url#file://}" = "$base_url" ]; then
	if command -v curl >/dev/null 2>&1; then
		fetcher=curl
	elif command -v wget >/dev/null 2>&1; then
		fetcher=wget
	else
		die "neither curl nor wget is installed"
	fi
else
	fetcher=copy
fi
if command -v sha256sum >/dev/null 2>&1; then
	hasher=sha256sum
elif command -v shasum >/dev/null 2>&1; then
	hasher=shasum
elif command -v openssl >/dev/null 2>&1; then
	hasher=openssl
else
	die "no SHA-256 tool (sha256sum, shasum or openssl) is installed"
fi

# The plan.
echo "ANet Inbox $VERSION for $os/$arch will be installed for the user $(id -un)."
echo
echo "This script will:"
echo "  1. download $base_url/$sums"
echo "  2. download $base_url/$asset"
echo "  3. check that the SHA-256 of $asset is the one $sums gives for it,"
echo "     and stop without installing anything if it is not"
if [ -e "$target" ]; then
	echo "  4. replace $target (mode 0755)"
else
	echo "  4. install $target (mode 0755)"
fi
if [ "$service" -eq 1 ]; then
	if [ -e "$unit" ]; then
		echo "  5. write $unit (mode 0644); the current one is kept as anet-inbox.service.prev"
	else
		echo "  5. write $unit (mode 0644)"
	fi
	echo "     It is not enabled or started; the next steps below do that."
fi
echo
echo "It downloads nothing else, runs nothing it downloads, writes nothing else"
echo "(temporary files are removed), does not use sudo, and does not change the"
echo "anet node, Claude Code or any other program."
echo

if [ "$yes" -ne 1 ]; then
	if [ ! -t 0 ]; then
		die "no terminal to ask on; run it again with --yes to proceed without asking"
	fi
	printf 'Proceed? [y/N] '
	read -r answer || answer=
	case $answer in
	y | Y | yes | YES | Yes) ;;
	*)
		echo "Nothing was installed."
		exit 1
		;;
	esac
fi

umask 022
tmp=$(mktemp -d "${TMPDIR:-/tmp}/anet-inbox-install.XXXXXX") || die "cannot create a temporary directory"
trap 'rm -rf "$tmp"; rm -f "$bin_dir/.anet-inbox.new" "$unit.new"' EXIT
trap 'exit 130' INT TERM

fetch() {
	# fetch NAME: the release file NAME into $tmp/NAME.
	case $fetcher in
	copy) cp "${base_url#file://}/$1" "$tmp/$1" ;;
	curl) curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 \
		--output "$tmp/$1" "$base_url/$1" ;;
	wget) wget --quiet --https-only --output-document="$tmp/$1" "$base_url/$1" ;;
	esac || die "could not download $base_url/$1"
}

sha256() {
	case $hasher in
	sha256sum) sha256sum "$1" ;;
	shasum) shasum -a 256 "$1" ;;
	openssl) openssl dgst -sha256 -r "$1" ;;
	esac | cut -d ' ' -f 1
}

echo "Downloading $sums"
fetch "$sums"
echo "Downloading $asset"
fetch "$asset"

# The checksum file lists "<sha256>  <name>"; exactly one line names the
# asset.
want=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$tmp/$sums")
case $want in
'' | *[!0-9a-f]*) die "$sums gives no SHA-256 for $asset" ;;
esac
[ ${#want} -eq 64 ] || die "$sums gives no single SHA-256 for $asset"
got=$(sha256 "$tmp/$asset")
if [ "$got" != "$want" ]; then
	die "the SHA-256 of $asset is $got, but $sums gives $want; nothing was installed"
fi
echo "SHA-256 verified: $got"

mkdir -p "$bin_dir"
cp "$tmp/$asset" "$bin_dir/.anet-inbox.new"
chmod 0755 "$bin_dir/.anet-inbox.new"
mv -f "$bin_dir/.anet-inbox.new" "$target"
echo "Installed $target"

if [ "$service" -eq 1 ]; then
	mkdir -p "$unit_dir"
	# The same unit as "anet-inbox install --service" writes: the scheduler
	# finds claude, and the hooks find the Inbox, on this path.
	unit_path=$HOME/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin
	[ "$bin_dir" = "$HOME/.local/bin" ] || unit_path=$bin_dir:$unit_path
	cat >"$tmp/unit" <<EOF
[Unit]
Description=ANet Inbox
After=network-online.target

[Service]
Environment=ANET_INBOX_DIR=$inbox_dir
Environment=PATH=$unit_path
ExecStart=$target serve
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
EOF
	if [ -e "$unit" ] && ! cmp -s "$tmp/unit" "$unit"; then
		cp "$unit" "$unit.prev"
		echo "Kept the previous unit as $unit.prev"
	fi
	cp "$tmp/unit" "$unit.new"
	chmod 0644 "$unit.new"
	mv -f "$unit.new" "$unit"
	echo "Wrote $unit"
fi

echo
case :${PATH:-}: in
*:"$bin_dir":*) ;;
*) echo "Note: $bin_dir is not on PATH; add it, or call $target by its full path." ;;
esac
echo "Next steps (the anet node must be initialised and running: anet init, anet up):"
echo "  $target install                  declare the Inbox's capabilities on the node"
if [ "$service" -eq 1 ]; then
	echo "  systemctl --user daemon-reload && systemctl --user enable --now anet-inbox"
	echo "  loginctl enable-linger \"\$USER\"    keep it running without a login session"
else
	echo "  $target serve                    keep it running (or: $target install --service)"
fi
echo "  $target hooks install claude     route Claude Code's decisions and progress"
echo "  $target mcp install claude       give Claude Code the Inbox's MCP tools"
echo "  $target pair                     pair a device, or join this Inbox from another computer"
