#!/usr/bin/env bash
# Noctis CLI installer for macOS and Linux.
# Usage:  curl -fsSL https://noctis.c0nn3ct.info/cli.sh | bash
#
# Puts noctis, noctis-broker and sing-box into one directory (noctis finds the
# other two beside itself) and that directory on your PATH. Run it again to
# update. Environment:
#   NOCTIS_VERSION=vX.Y.Z        a release other than the latest
#   NOCTIS_INSTALL_DIR=<dir>     instead of ~/.noctis/bin
#   NOCTIS_NO_MODIFY_PATH=1      leave the shell's startup files alone
#   NOCTIS_DOWNLOAD_BASE=<url>   where the release files are (for testing)
#
# Downloaded with curl, the files carry no quarantine flag, so macOS runs them
# although they are not signed yet. Nothing here needs root; `noctis service
# install` asks for it later, and only for mode 3.
set -Eeuo pipefail

REPO="c0nn3ct-info/noctis"
BASE="${NOCTIS_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download}"
DIR="${NOCTIS_INSTALL_DIR:-$HOME/.noctis/bin}"

fail() {
  echo "noctis install: $*" >&2
  echo "If this looks like our fault: https://github.com/$REPO/issues/new?template=install_failure.yml" >&2
  exit 1
}

case "$(uname -s)" in
  Darwin) OS=darwin ;;
  Linux)  OS=linux ;;
  *) fail "unsupported system $(uname -s); on Windows use cli.ps1" ;;
esac
case "$(uname -m)" in
  arm64|aarch64) ARCH=arm64 ;;
  x86_64|amd64)  ARCH=amd64 ;;
  *) fail "unsupported architecture $(uname -m)" ;;
esac

TAG="${NOCTIS_VERSION:-}"
if [[ -z "$TAG" ]]; then
  TAG="$(curl -fsSLI -o /dev/null -w '%{url_effective}\n' "https://github.com/$REPO/releases/latest" | sed 's|.*/tag/||')" ||
    fail "could not reach GitHub to find the latest release"
fi
[[ "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+ ]] || fail "'$TAG' is not a release tag (vX.Y.Z)"

NAME="noctis-${TAG}-${OS}-${ARCH}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "noctis $TAG for $OS-$ARCH"
curl -fsSL "$BASE/$TAG/$NAME.tar.gz" -o "$TMP/$NAME.tar.gz" ||
  fail "release $TAG has no $NAME.tar.gz (the CLI ships from the first release that builds it)"
curl -fsSL "$BASE/$TAG/SHA256SUMS" -o "$TMP/SHA256SUMS" || fail "release $TAG has no SHA256SUMS"

want="$(awk -v f="$NAME.tar.gz" '$2 == f || $2 == "*" f { print $1 }' "$TMP/SHA256SUMS")"
[[ -n "$want" ]] || fail "SHA256SUMS of $TAG does not list $NAME.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
  got="$(sha256sum "$TMP/$NAME.tar.gz" | cut -d' ' -f1)"
else
  got="$(shasum -a 256 "$TMP/$NAME.tar.gz" | cut -d' ' -f1)"
fi
[[ "$got" == "$want" ]] || fail "checksum mismatch for $NAME.tar.gz (got $got, want $want)"

tar -xzf "$TMP/$NAME.tar.gz" -C "$TMP"
mkdir -p "$DIR"
# Rename over the old file: a running noctis keeps its inode, where writing in
# place would fail (text file busy) or tear the binary under it.
for f in noctis noctis-broker sing-box; do
  [[ -f "$TMP/$NAME/$f" ]] || fail "the archive has no $f"
  install -m 0755 "$TMP/$NAME/$f" "$DIR/$f.new"
  mv -f "$DIR/$f.new" "$DIR/$f"
done
# NaïveProxy needs the cronet library beside sing-box. Only some archives carry
# it (not macOS), so a missing one is no reason to stop.
if [[ -f "$TMP/$NAME/libcronet.so" ]]; then
  install -m 0755 "$TMP/$NAME/libcronet.so" "$DIR/libcronet.so.new"
  mv -f "$DIR/libcronet.so.new" "$DIR/libcronet.so"
fi
echo "installed into $DIR: $("$DIR/noctis" --version)"

case ":$PATH:" in
  *":$DIR:"*) on_path=1 ;;
  *) on_path=0 ;;
esac
if [[ $on_path == 0 ]]; then
  if [[ "${NOCTIS_NO_MODIFY_PATH:-}" == 1 ]]; then
    echo "add it to your PATH:  export PATH=\"$DIR:\$PATH\""
  else
    line="export PATH=\"$DIR:\$PATH\"  # noctis"
    case "$(basename "${SHELL:-}")" in
      zsh)  rcs=("$HOME/.zshrc") ;;
      bash) if [[ $OS == darwin ]]; then rcs=("$HOME/.bash_profile"); else rcs=("$HOME/.bashrc"); fi ;;
      fish) rcs=() ; mkdir -p "$HOME/.config/fish/conf.d"
            echo "fish_add_path \"$DIR\"  # noctis" > "$HOME/.config/fish/conf.d/noctis.fish"
            echo "added $DIR to PATH in ~/.config/fish/conf.d/noctis.fish" ;;
      *)    rcs=("$HOME/.profile") ;;
    esac
    for rc in "${rcs[@]+"${rcs[@]}"}"; do
      if ! grep -qsF "$line" "$rc"; then
        printf '\n%s\n' "$line" >> "$rc"
        echo "added $DIR to PATH in $rc"
      fi
    done
    echo "open a new terminal, or run:  export PATH=\"$DIR:\$PATH\""
  fi
fi

cat <<'NEXT'

Next:
  noctis add 'vless://…'      store a server (or: noctis subs add <url>)
  noctis up                   run it as a local proxy; Ctrl+C stops it
  noctis --help               everything else
Mode 3 (the whole machine) needs the privileged component once: noctis service install
NEXT
