#!/bin/sh
# Installs Theseus on macOS or Linux from the GitHub releases of fqix/theseus.
#
#   curl -fsSL https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.sh | sh
#
# The script downloads the package for this platform, checks it against the SHA256SUMS file of
# the release and installs it:
#   macOS  Theseus.app is copied to /Applications
#   Linux  the .deb or .rpm is installed with the system package manager (this asks for sudo);
#          without apt-get, dnf, yum or zypper, the tar.gz is unpacked into ~/.local/share/theseus
#          and linked as ~/.local/bin/theseus-desktop
#
# Environment variables:
#   THESEUS_INSTALL_VERSION   release to install, e.g. v1.0.0 (default: the latest release)
#   THESEUS_INSTALL_BASE_URL  what to download from in place of https://github.com, e.g. a mirror
#   THESEUS_INSTALL_FORMAT    Linux: deb, rpm or tar (default: by the package manager found)
#   THESEUS_INSTALL_APP_DIR   macOS: directory to put Theseus.app into (default: /Applications)
#   THESEUS_INSTALL_DIR       Linux, tar only: directory to unpack into (default: ~/.local/share/theseus)
#   THESEUS_INSTALL_BIN_DIR   Linux, tar only: directory for the Theseus link (default: ~/.local/bin)
set -eu

REPO="fqix/theseus"
APP_BUNDLE="Theseus.app"
# Where the releases are: <GITHUB>/<REPO>/releases/...
GITHUB=${THESEUS_INSTALL_BASE_URL:-https://github.com}
GITHUB=${GITHUB%/}

say() {
  printf '%s\n' "$*"
}

fail() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

need() {
  command -v "$1" > /dev/null 2>&1 || fail "$1 is required but was not found"
}

# Prints the release tag to install, e.g. v1.0.0.
resolve_tag() {
  if [ -n "${THESEUS_INSTALL_VERSION:-}" ]; then
    case "$THESEUS_INSTALL_VERSION" in
      v*) say "$THESEUS_INSTALL_VERSION" ;;
      *) say "v$THESEUS_INSTALL_VERSION" ;;
    esac
    return
  fi
  # /releases/latest redirects to /releases/tag/<tag>. Reading the redirect needs no API token
  # and is not subject to the API rate limit.
  url=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$GITHUB/$REPO/releases/latest") ||
    fail "could not reach $GITHUB to find the latest release"
  tag=${url##*/}
  case "$tag" in
    v[0-9]*) say "$tag" ;;
    *) fail "could not determine the latest release (got $url); set THESEUS_INSTALL_VERSION" ;;
  esac
}

# Prints the SHA-256 checksum of a file.
sha256() {
  if command -v sha256sum > /dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum > /dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    fail "sha256sum or shasum is required to verify the download"
  fi
}

# download <file name> downloads a file of the release into $tmp.
download() {
  say "Downloading $1"
  # Some curl versions (8.14 among them) exit with 0 on an HTTP error when --retry is given, so
  # the file is checked too.
  if ! curl -fL --retry 3 --progress-bar -o "$tmp/$1" "$base_url/$1" || [ ! -s "$tmp/$1" ]; then
    fail "could not download $base_url/$1"
  fi
}

# fetch <file name> downloads a package and checks it against SHA256SUMS.
fetch() {
  download "$1"
  want=$(awk -v name="$1" '$2 == name || $2 == "*" name {print $1}' "$tmp/SHA256SUMS")
  [ -n "$want" ] || fail "SHA256SUMS of $tag does not list $1"
  got=$(sha256 "$tmp/$1")
  [ "$got" = "$want" ] || fail "checksum mismatch for $1: got $got, want $want"
  say "Checksum verified"
}

install_macos() {
  need hdiutil
  need ditto
  # Check the destination before downloading anything.
  dest_dir=${THESEUS_INSTALL_APP_DIR:-/Applications}
  if [ ! -d "$dest_dir" ]; then
    mkdir -p "$dest_dir" || fail "could not create $dest_dir"
  fi
  [ -w "$dest_dir" ] || fail "$dest_dir is not writable; set THESEUS_INSTALL_APP_DIR, for example to \$HOME/Applications"
  dest="$dest_dir/$APP_BUNDLE"

  package="theseus-$version-macos-$arch.dmg"
  # The first release has one package for both architectures.
  if [ "$version" = 0.1.0 ]; then
    package="theseus-$version-macos-universal.dmg"
  fi
  fetch "$package"

  mount_point="$tmp/mnt"
  mkdir "$mount_point"
  hdiutil attach -nobrowse -readonly -mountpoint "$mount_point" "$tmp/$package" > /dev/null 2>&1 ||
    fail "could not open $package"
  mounted=1
  [ -d "$mount_point/$APP_BUNDLE" ] || fail "$package does not contain $APP_BUNDLE"

  # Copy next to the destination first and swap at the end, so that a failed copy does not
  # leave a half-installed app behind.
  staging="$dest_dir/.$APP_BUNDLE.installing"
  rm -rf "$staging"
  ditto "$mount_point/$APP_BUNDLE" "$staging" || fail "could not copy the app to $dest_dir"
  # Builds without a Developer ID signature are blocked on first launch when quarantined. curl
  # does not set the attribute; clear it in case something did.
  xattr -dr com.apple.quarantine "$staging" 2> /dev/null || true
  # Move the old app aside rather than deleting it first: if the script is interrupted, either
  # the old or the new app is in place, and the old one is put back if the swap fails.
  old="$dest_dir/.$APP_BUNDLE.old"
  rm -rf "$old"
  if [ -e "$dest" ]; then
    say "Replacing the existing $dest"
    mv "$dest" "$old"
  fi
  if ! mv "$staging" "$dest"; then
    if [ -e "$old" ]; then
      mv "$old" "$dest"
    fi
    fail "could not move the app to $dest"
  fi
  rm -rf "$old"

  say ""
  say "Theseus $version is installed in $dest"
  if pgrep -x theseus > /dev/null 2>&1; then
    say "It is currently running: quit and reopen it to use the new version."
  fi
  say "Open it from Launchpad, or run: open \"$dest\""
}

# as_root runs a command as root. When the script is piped into sh, sudo still asks for the
# password on the terminal.
as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  else
    sudo "$@"
  fi
}

# Prints the package format to install on this Linux system.
linux_format() {
  if [ -n "${THESEUS_INSTALL_FORMAT:-}" ]; then
    case "$THESEUS_INSTALL_FORMAT" in
      deb | rpm | tar) say "$THESEUS_INSTALL_FORMAT" ;;
      *) fail "THESEUS_INSTALL_FORMAT must be deb, rpm or tar, not '$THESEUS_INSTALL_FORMAT'" ;;
    esac
  elif command -v apt-get > /dev/null 2>&1; then
    say deb
  elif command -v dnf > /dev/null 2>&1 || command -v yum > /dev/null 2>&1 || command -v zypper > /dev/null 2>&1; then
    say rpm
  else
    say tar
  fi
}

# The tar.gz is unpacked where the user can write, so that Theseus can update itself.
install_tar() {
  need tar
  package="theseus-$version-linux-$arch.tar.gz"
  fetch "$package"
  dir=${THESEUS_INSTALL_DIR:-$HOME/.local/share/theseus}
  dir=${dir%/}
  bin_dir=${THESEUS_INSTALL_BIN_DIR:-$HOME/.local/bin}
  # The archive holds one directory, theseus-<version>-linux-<arch>, with Theseus and theseus-mcp.
  tar -xzf "$tmp/$package" -C "$tmp" || fail "could not unpack $package"
  src="$tmp/theseus-$version-linux-$arch"
  [ -x "$src/theseus" ] || fail "$package does not contain Theseus"

  # Unpack next to the destination and swap, as on macOS.
  mkdir -p "$(dirname "$dir")" "$bin_dir" || fail "could not create $(dirname "$dir") or $bin_dir"
  staging="$dir.installing"
  old="$dir.old"
  rm -rf "$staging" "$old"
  cp -R "$src" "$staging" || fail "could not copy Theseus to $staging"
  if [ -e "$dir" ]; then
    say "Replacing the existing $dir"
    mv "$dir" "$old"
  fi
  if ! mv "$staging" "$dir"; then
    if [ -e "$old" ]; then
      mv "$old" "$dir"
    fi
    fail "could not move Theseus to $dir"
  fi
  rm -rf "$old"
  ln -sf "$dir/theseus" "$bin_dir/theseus-desktop" || fail "could not link $bin_dir/theseus-desktop"

  say ""
  say "Theseus $version is installed in $dir and linked as $bin_dir/theseus-desktop"
  case ":$PATH:" in
    *":$bin_dir:"*) ;;
    *) say "$bin_dir is not in your PATH; run it with its full path or add the directory to PATH." ;;
  esac
  # The package managers install these for the .deb and .rpm; here they are only checked.
  if command -v ldconfig > /dev/null 2>&1 && ! ldconfig -p 2> /dev/null | grep -q 'libwebkitgtk-6\.0'; then
    say "Theseus needs GTK 4 and WebKitGTK 6.0, which were not found: install them with your package manager."
  fi
  # Ubuntu 24.04 and later: only the .deb brings the AppArmor profile that Theseus needs to start.
  if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2> /dev/null)" = 1 ]; then
    say "This system lets Theseus start only with an AppArmor profile: run $bin_dir/theseus-desktop in a terminal, it says how to add one. The .deb package brings it."
  fi
}

# $format is set by main, before anything is downloaded.
install_linux() {
  if [ "$format" = tar ]; then
    install_tar
    return
  fi

  # The package managers need root.
  if [ "$(id -u)" -ne 0 ]; then
    need sudo
  fi

  case "$format" in
    deb)
      need apt-get
      package="theseus-$version-linux-$arch.deb"
      fetch "$package"
      # apt-get (unlike dpkg -i) also installs the dependencies: GTK 4 and WebKitGTK 6.0. With
      # empty or stale package lists it would not find them.
      as_root apt-get update || say "apt-get update failed; trying with the package lists there are"
      # The file has to be readable by the _apt user, which the private temporary directory is not.
      chmod 755 "$tmp"
      as_root apt-get install -y "$tmp/$package" || fail "apt-get could not install $package"
      ;;
    rpm)
      package="theseus-$version-linux-$arch.rpm"
      fetch "$package"
      if command -v dnf > /dev/null 2>&1; then
        as_root dnf install -y "$tmp/$package" || fail "dnf could not install $package"
      elif command -v yum > /dev/null 2>&1; then
        as_root yum install -y "$tmp/$package" || fail "yum could not install $package"
      elif command -v zypper > /dev/null 2>&1; then
        # The package is not signed.
        as_root zypper --non-interactive install --allow-unsigned-rpm "$tmp/$package" ||
          fail "zypper could not install $package"
      else
        fail "no dnf, yum or zypper found to install $package"
      fi
      ;;
  esac

  say ""
  say "Theseus $version is installed. Start it from the application menu, or run: theseus-desktop"
  say "Upgrade it with your package manager, or run this script again."
}

cleanup() {
  if [ "${mounted:-0}" = 1 ]; then
    hdiutil detach "$tmp/mnt" > /dev/null 2>&1 || true
  fi
  if [ -n "${tmp:-}" ]; then
    rm -rf "$tmp"
  fi
}

# Everything runs from a function that is called on the last line, so that a download of this
# script that was cut short does nothing instead of running half of it.
main() {
  need curl
  need awk

  os=$(uname -s)
  machine=$(uname -m)
  case "$machine" in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) fail "unsupported architecture: $machine" ;;
  esac
  # A shell running under Rosetta reports x86_64 on Apple silicon.
  if [ "$os" = Darwin ] && [ "$(sysctl -n sysctl.proc_translated 2> /dev/null || true)" = 1 ]; then
    arch=arm64
  fi

  tag=$(resolve_tag)
  version=${tag#v}
  base_url="$GITHUB/$REPO/releases/download/$tag"

  tmp=$(mktemp -d)
  mounted=0
  trap cleanup EXIT
  trap 'exit 1' INT TERM

  case "$os" in
    Darwin) say "Installing Theseus $version (macOS, $arch)" ;;
    Linux)
      format=$(linux_format)
      say "Installing Theseus $version (Linux, $arch, $format)"
      ;;
    *) fail "unsupported operating system: $os (on Windows, use install.ps1)" ;;
  esac
  download SHA256SUMS

  case "$os" in
    Darwin) install_macos ;;
    Linux) install_linux ;;
  esac
}

main "$@"
