# kbx remote bootstrap script, run by the local side as sh -c '<script>' kbx-bootstrap <args...>.
# Args: version sha256-amd64 sha256-arm64 download-url-prefix agent-subcommand...
# Only stdout lines starting with KBX_ matter; stdin is reserved for the upload and the agent.
# The script passes through the remote login shell before sh: no single quotes or backslashes in the body (fish treats backslashes in single quotes specially);
# lines starting with # are stripped before sending.
set -u
V="$1"; SHA_AMD64="$2"; SHA_ARM64="$3"; URL_BASE="$4"; shift 4
say() { echo "KBX_$*"; }

case "$(uname -s)" in
  Linux) ;;
  *) say "UNSUPPORTED $(uname -sm)"; exit 3 ;;
esac
case "$(uname -m)" in
  x86_64|amd64) A=amd64; SHA="$SHA_AMD64" ;;
  aarch64|arm64) A=arm64; SHA="$SHA_ARM64" ;;
  *) say "UNSUPPORTED $(uname -sm)"; exit 3 ;;
esac
for t in gzip head; do
  command -v "$t" >/dev/null 2>&1 || { say "MISSING_TOOL $t"; exit 3; }
done
if command -v sha256sum >/dev/null 2>&1; then
  sha() { sha256sum "$1" | cut -d " " -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha() { shasum -a 256 "$1" | cut -d " " -f1; }
else
  say "MISSING_TOOL sha256sum"; exit 3
fi
say "PLATFORM linux/$A"

D="$HOME/.kbx-agent/$V"
B="$D/kbx-agent"
if [ -x "$B" ] && [ "$(sha "$B")" = "$SHA" ]; then
  say "PRESENT"
else
  mkdir -p "$D" || { say "INSTALL_FAILED mkdir"; exit 4; }
  T="$D/kbx-agent.tmp.$$"
  ok=0
  if [ -n "$URL_BASE" ]; then
    U="$URL_BASE/kbx-agent-$V-linux-$A.gz"
    say "DOWNLOADING $U"
    if command -v curl >/dev/null 2>&1; then
      curl -fsSL --max-time 120 "$U" 2>/dev/null | gzip -dc > "$T" 2>/dev/null && ok=1
    elif command -v wget >/dev/null 2>&1; then
      wget -qO- -T 120 "$U" 2>/dev/null | gzip -dc > "$T" 2>/dev/null && ok=1
    fi
    if [ "$ok" = 1 ] && [ "$(sha "$T")" != "$SHA" ]; then ok=0; fi
  fi
  if [ "$ok" != 1 ]; then
    say "NEED_UPLOAD $A"
    IFS= read -r N || { say "INSTALL_FAILED read-size"; exit 5; }
    head -c "$N" > "$T.gz" || { say "INSTALL_FAILED upload"; exit 5; }
    gzip -dc "$T.gz" > "$T" 2>/dev/null || { rm -f "$T" "$T.gz"; say "INSTALL_FAILED gunzip"; exit 5; }
    rm -f "$T.gz"
    if [ "$(sha "$T")" != "$SHA" ]; then rm -f "$T"; say "CHECKSUM_MISMATCH"; exit 6; fi
  fi
  chmod +x "$T" && mv -f "$T" "$B" || { say "INSTALL_FAILED mv"; exit 4; }
  say "INSTALLED"
  # Remove old versions, keeping the 2 most recent.
  ls -1t "$HOME/.kbx-agent" 2>/dev/null | tail -n +3 | while IFS= read -r old; do
    [ "$old" = "$V" ] || rm -rf "$HOME/.kbx-agent/$old"
  done
fi
exec "$B" "$@"
