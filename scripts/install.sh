#!/bin/sh
set -eu

usage() {
    printf '%s\n' 'Usage: scripts/install.sh [--prefix DIR] [--revision GITREF] [--repository PATH_OR_URL]'
}

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository=$(CDPATH= cd -- "$script_dir/.." && pwd)
prefix="$HOME/.local"
revision=HEAD

while [ "$#" -gt 0 ]; do
    case "$1" in
        --prefix|--revision|--repository)
            flag=$1
            shift
            if [ "$#" -eq 0 ] || [ -z "$1" ]; then
                usage >&2
                exit 2
            fi
            case "$flag" in
                --prefix) prefix=$1 ;;
                --revision) revision=$1 ;;
                --repository) repository=$1 ;;
            esac
            ;;
        -h|--help) usage; exit 0 ;;
        *) usage >&2; exit 2 ;;
    esac
    shift
done

for tool in git go node npm tar; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        printf 'Installation requires %s.\n' "$tool" >&2
        exit 1
    fi
done
if ! node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a<22 || a===22 && b<19 ? 1 : 0)'; then
    printf '%s\n' 'Installation requires Node.js 22.19 or newer.' >&2
    exit 1
fi

mkdir -p "$prefix"
prefix=$(CDPATH= cd -- "$prefix" && pwd -P)
for directory in "$prefix/bin" "$prefix/lib" "$prefix/lib/groot"; do
    if [ -L "$directory" ]; then
        printf 'Installation path is a symbolic link: %s\n' "$directory" >&2
        exit 1
    fi
done
mkdir -p "$prefix/bin" "$prefix/lib/groot"
registry="$prefix/lib/groot"
lock="$registry/.install-lock"
if ! mkdir "$lock"; then
    printf '%s\n' 'Another Groot installation is using this prefix.' >&2
    exit 1
fi
# Coordinate with both the standalone installer and the running CLI.
bin_lock="$prefix/bin/.groot-install-lock"
receipt="$prefix/bin/.groot-binary.sha256"
if ! mkdir -m 700 "$bin_lock"; then
    rmdir "$lock"
    exit 1
fi
stage=''
added=''
markerAdded=''
committed=''
cleanup() {
    if [ -f "$bin_lock/previous" ]; then
        if [ -n "$committed" ]; then
            rm -f -- "$bin_lock/previous"
        else
            mv -f "$bin_lock/previous" "$receipt"
        fi
    fi
    if [ -z "$committed" ]; then
        if [ -n "$added" ]; then rm -rf -- "$added"; fi
        if [ -n "$markerAdded" ]; then rm -- "$markerAdded"; fi
    fi
    if [ -n "$stage" ]; then rm -rf -- "$stage"; fi
    rmdir "$bin_lock"
    rmdir "$lock"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

install_marker="$registry/INSTALLATION"
binary="$prefix/bin/groot"
if [ -e "$install_marker" ] || [ -L "$install_marker" ]; then
    if [ -L "$install_marker" ] || [ ! -f "$install_marker" ] ||
        [ "$(cat "$install_marker")" != 'Groot toolkit installation v1' ]; then
        printf 'Invalid source installation marker: %s\n' "$install_marker" >&2
        exit 1
    fi
fi
if [ -e "$receipt" ] || [ -L "$receipt" ]; then
    if [ ! -f "$receipt" ] || [ -L "$receipt" ] || [ ! -f "$binary" ] || [ -L "$binary" ] ||
        ! node -e '
            const fs = require("node:fs")
            const sum = require("node:crypto").createHash("sha256").update(fs.readFileSync(process.argv[1])).digest("hex")
            const record = fs.readFileSync(process.argv[2], "utf8")
            if (record !== sum && record !== sum + "\n") process.exit(1)
        ' "$binary" "$receipt"; then
        printf 'Invalid standalone installation receipt for %s\n' "$binary" >&2
        exit 1
    fi
elif [ -e "$binary" ] || [ -L "$binary" ]; then
    if [ ! -f "$install_marker" ] || [ ! -f "$binary" ] || [ -L "$binary" ]; then
        printf 'Refusing to replace an unrelated file: %s\n' "$binary" >&2
        exit 1
    fi
fi
stage=$(mktemp -d "$prefix/.groot-install.XXXXXX")
if [ ! -d "$repository" ]; then
    git clone --quiet --no-checkout -- "$repository" "$stage/git"
    repository="$stage/git"
fi
commit=$(git -C "$repository" rev-parse --verify --end-of-options "$revision^{commit}")
git -C "$repository" archive --format=tar "$commit" > "$stage/source.tar"
mkdir "$stage/source"
tar -xf "$stage/source.tar" -C "$stage/source"

(
    cd "$stage/source"
    GOWORK=off go build -mod=readonly -trimpath -buildvcs=false \
        -ldflags="-X github.com/techsavvyash/groot/internal/toolkit.Revision=$commit" \
        -o "$stage/groot" ./cmd/groot
    # Install the compiler and runtime workspaces. The root's test-only
    # Heimdall SDK is optional for applications and needs a newer Node.js.
    npm ci --workspaces --include-workspace-root=false --ignore-scripts --no-audit --no-fund
    npm run build --workspace @groot/typescript-runtime
    if [ -d runtimes/typescript-storage ]; then
        npm run build --workspace @groot/typescript-storage
    fi
)
"$stage/groot" version --json > /dev/null

mkdir -p "$stage/toolkit/backends" "$stage/toolkit/runtimes"
cp "$stage/source/package.json" "$stage/source/package-lock.json" "$stage/toolkit/"
cp -R "$stage/source/backends/typescript" "$stage/toolkit/backends/"
cp -R "$stage/source/runtimes/go" "$stage/source/runtimes/typescript" "$stage/toolkit/runtimes/"
if [ -d "$stage/source/runtimes/typescript-storage" ]; then
    cp -R "$stage/source/runtimes/typescript-storage" "$stage/toolkit/runtimes/"
fi
if [ -d "$stage/source/internal/starter/cmd/package" ]; then
    (cd "$stage/source" && GOWORK=off go run -mod=readonly ./internal/starter/cmd/package "$stage/toolkit")
fi
mv "$stage/source/node_modules" "$stage/toolkit/node_modules"
printf '%s\n' "$commit" > "$stage/toolkit/TOOLKIT_VERSION"

target="$registry/$commit"
if [ -e "$target" ] || [ -L "$target" ]; then
    if [ ! -d "$target" ] || [ -L "$target" ] ||
        [ ! -f "$target/TOOLKIT_VERSION" ] ||
        [ "$(cat "$target/TOOLKIT_VERSION")" != "$commit" ]; then
        printf 'Refusing to replace an unrelated toolkit: %s\n' "$target" >&2
        exit 1
    fi
    if ! node - "$stage/toolkit" "$target" <<'JS'
const fs = require("node:fs")
const path = require("node:path")
const crypto = require("node:crypto")
function fingerprint(root) {
  const digest = crypto.createHash("sha256")
  function visit(dir, relative) {
    for (const name of fs.readdirSync(dir).sort()) {
      const file = path.join(dir, name)
      const key = path.join(relative, name)
      const info = fs.lstatSync(file)
      if (info.isDirectory()) {
        digest.update(JSON.stringify([key, "directory"]))
        visit(file, key)
      } else if (info.isSymbolicLink()) {
        digest.update(JSON.stringify([key, "link", fs.readlinkSync(file)]))
      } else if (info.isFile()) {
        digest.update(JSON.stringify([key, "file", crypto.createHash("sha256").update(fs.readFileSync(file)).digest("hex")]))
      } else {
        throw Error("unsupported toolkit file")
      }
    }
  }
  visit(root, "")
  return digest.digest("hex")
}
process.exitCode = fingerprint(process.argv[2]) === fingerprint(process.argv[3]) ? 0 : 1
JS
    then
        printf 'Installed toolkit does not match revision %s. Use a clean installation prefix.\n' "$commit" >&2
        exit 1
    fi
else
    mv "$stage/toolkit" "$target"
    added=$target
fi

if [ ! -e "$install_marker" ]; then
    printf '%s\n' 'Groot toolkit installation v1' > "$install_marker"
    markerAdded=$install_marker
fi
# This source build will use the installation marker and its versioned
# lib/groot directory. Retire any standalone receipt only on success.
if [ -f "$receipt" ]; then mv "$receipt" "$bin_lock/previous"; fi
mv -f "$stage/groot" "$binary"
committed=true
printf 'Installed Groot %s in %s\n' "$commit" "$prefix/bin"
