#!/bin/sh
set -eu

main() {
version=v0.5.0
case "$(uname -s):$(uname -m)" in
    Darwin:arm64|Darwin:aarch64) platform=darwin-arm64; expected='29c53f57d33dcd632cf73cfb78f5107a49b49d2d1855c90ff0b1e825f933b4e2' ;;
    Darwin:x86_64|Darwin:amd64) platform=darwin-amd64; expected='69f5d6984ec981565917db81a7eb0ae7fec7f0f022fddc4a3763fde088f5fb01' ;;
    Linux:aarch64|Linux:arm64) platform=linux-arm64; expected='98b7cf8a7734acd409011cca477462218103ce06f89c883b2b5bc3b8736819b4' ;;
    Linux:x86_64|Linux:amd64) platform=linux-amd64; expected='6902a5a7e18e573d94a5bf558b22b8db84c90b7ab596c31600628efd69a03030' ;;
    *) printf '%s\n' 'Unsupported operating system or architecture.' >&2; exit 1 ;;
esac
case "$expected" in *[!0-9a-f]*|'') printf '%s\n' 'Installer checksum is unavailable.' >&2; exit 1 ;; esac
if [ "${#expected}" -ne 64 ]; then printf '%s\n' 'Installer checksum is invalid.' >&2; exit 1; fi
if command -v sha256sum >/dev/null 2>&1; then
    digest() { sha256sum "$1" | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
    digest() { shasum -a 256 "$1" | awk '{print $1}'; }
else
    printf '%s\n' 'Install requires sha256sum or shasum.' >&2; exit 1
fi
on_path() { case ":$PATH:" in *":$1:"*) return 0 ;; *) return 1 ;; esac; }
if [ -n "${GROOT_INSTALL_DIR:-}" ]; then
    target=$GROOT_INSTALL_DIR
else
    target=
    for candidate in "$HOME/.local/bin" "$HOME/go/bin" /usr/local/bin; do
        if [ -d "$candidate" ] && [ -w "$candidate" ] && on_path "$candidate"; then target=$candidate; break; fi
    done
    [ -n "$target" ] || target=$HOME/.local/bin
fi
requested=$target
mkdir -p -- "$target"
target=$(CDPATH= cd -- "$target" && pwd -P)
binary=$target/groot
receipt=$target/.groot-binary.sha256
lock=$target/.groot-install-lock
if ! problem=$(mkdir "$lock" 2>&1); then
    if [ -d "$lock" ]; then
        printf 'Another installer is using %s.\n' "$target" >&2
    else
        printf '%s\n' "$problem" >&2
    fi
    exit 1
fi
stage=
cleanup() { [ -z "$stage" ] || rm -f -- "$stage"; rm -f -- "$lock/receipt" "$lock/previous"; rmdir "$lock"; }
trap cleanup 0
trap 'exit 1' HUP INT TERM
if [ -e "$receipt" ] || [ -L "$receipt" ]; then
    if [ ! -f "$receipt" ] || [ -L "$receipt" ]; then printf 'Unsafe installation receipt: %s\n' "$receipt" >&2; exit 1; fi
    recorded=$(cat "$receipt")
    case "$recorded" in *[!0-9a-f]*|'') printf 'Unsafe installation receipt: %s\n' "$receipt" >&2; exit 1 ;; esac
    if [ "${#recorded}" -ne 64 ]; then printf 'Unsafe installation receipt: %s\n' "$receipt" >&2; exit 1; fi
fi
if [ -e "$binary" ] || [ -L "$binary" ]; then
    if [ ! -f "$binary" ] || [ -L "$binary" ]; then printf 'Refusing to replace an unrelated file: %s\n' "$binary" >&2; exit 1; fi
    managed=false
    if [ -f "$receipt" ] && [ "$(cat "$receipt")" = "$(digest "$binary")" ]; then managed=true; fi
    # Original v0.1.0 standalone release assets predate installer receipts.
    # These historical hashes are intentionally independent of the current release pins.
    if [ ! -e "$receipt" ]; then
        case "$(digest "$binary")" in
            28998d2c09f3bc3c5f34984511e0dd14f4a5bff982212fa138b57543e89810a0|79a82ca555c298bb7a095abad9f4a5bbff2682d1d96737a93fedcf72955ccc8b|338921d4d14595f6d0b9fadb09da1f5e0dd2d5062983dc15c46107be62d4da74|aae6a9e2456256e8b9e1ef217b65ecdd64d36346a3821298ce7380b2fab565a2) managed=true ;;
        esac
    fi
    marker=$target/../lib/groot/INSTALLATION
    if [ ! -e "$receipt" ] && [ -f "$marker" ] && [ ! -L "$marker" ] && [ "$(cat "$marker")" = 'Groot toolkit installation v1' ]; then managed=true; fi
    if [ "$managed" != true ]; then printf 'Refusing to replace an unrelated file: %s\n' "$binary" >&2; exit 1; fi
fi
stage=$(mktemp "$target/.groot-download.XXXXXX")
curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 3 --retry-delay 1 "https://github.com/techsavvyash/groot/releases/download/$version/groot-$platform" -o "$stage" </dev/null
if [ "$(digest "$stage")" != "$expected" ]; then printf '%s\n' 'Downloaded Groot checksum does not match.' >&2; exit 1; fi
chmod 755 "$stage"
# Some shells check mode bits alone for -x, even on a noexec mount.
# The version command needs neither a language toolchain nor a writable cache.
if ! probe=$("$stage" version 2>&1); then
    printf 'Cannot run Groot in %s. Check your platform and GROOT_INSTALL_DIR.\n%s\n' "$target" "$probe" >&2
    exit 1
fi
# Write the receipt before replacement. If interrupted, a mismatched receipt fails closed.
if [ -f "$receipt" ]; then cp "$receipt" "$lock/previous"; fi
printf '%s\n' "$expected" > "$lock/receipt"
mv -f "$lock/receipt" "$receipt"
if ! mv -f "$stage" "$binary"; then
    if [ -f "$lock/previous" ]; then mv -f "$lock/previous" "$receipt"; else rm -f "$receipt"; fi
    printf '%s\n' 'Could not replace the Groot binary.' >&2
    exit 1
fi
stage=
printf 'Installed Groot %s to %s\n' "$version" "$binary"
if ! on_path "$requested" && ! on_path "$target"; then
    printf 'Add %s to your PATH to run groot.\n' "$target"
    if [ "$requested" = "$HOME/.local/bin" ]; then
        printf '%s\n' 'For this shell, run: export PATH="$HOME/.local/bin:$PATH"'
    fi
fi
found=$(command -v groot 2>/dev/null || :)
if [ -n "$found" ] && [ "$found" != "$binary" ] && [ "$found" != "$requested/groot" ]; then printf 'Warning: %s may shadow %s on PATH.\n' "$found" "$binary" >&2; fi
}

main "$@"
