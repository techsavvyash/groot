#!/usr/bin/env python3
"""Build the four standalone CLI assets and verify or refresh the curl installer."""
import argparse
from hashlib import sha256
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[1]
INSTALLER = ROOT / "scripts/install-binary.sh"
TARGETS = ("darwin-arm64", "darwin-amd64", "linux-arm64", "linux-amd64")


def replace_once(pattern, replacement, script):
    result, count = re.subn(pattern, replacement, script, flags=re.MULTILINE)
    if count != 1:
        raise SystemExit(f"Expected one installer entry matching {pattern}")
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", help="release tag, e.g. v0.2.1")
    parser.add_argument("output", type=Path, help="new directory for GitHub release assets")
    parser.add_argument("--update-installer", action="store_true", help="write release pins after all builds succeed")
    args = parser.parse_args()
    if not re.fullmatch(r"v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)", args.version):
        parser.error("expected a stable vMAJOR.MINOR.PATCH tag")
    output = args.output.resolve()
    env = dict(os.environ, GOWORK="off", GOFLAGS="", CGO_ENABLED="0")
    subprocess.run(["go", "version"], cwd=ROOT, env=env, check=True)
    subprocess.run(["go", "test", "-mod=readonly", "-count=1", "./internal/toolkit/...", "./internal/upgrade"],
                   cwd=ROOT, env=env, check=True)
    before = INSTALLER.read_text()
    script = replace_once(r"^version=\S+$", "version=" + args.version, before)
    output.mkdir(parents=True, exist_ok=False)
    sums = []
    for platform in TARGETS:
        target = output / f"groot-{platform}"
        system, arch = platform.split("-")
        print(f"Building {target.name}", flush=True)
        # Keep only one platform's cross-build cache at a time.
        with TemporaryDirectory(prefix="groot-release-") as cache:
            subprocess.run([
                "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                "-ldflags", f"-s -w -X github.com/techsavvyash/groot/internal/toolkit.ReleaseVersion={args.version}",
                "-o", str(target), "./cmd/groot",
            ], cwd=ROOT, env=dict(env, GOOS=system, GOARCH=arch, GOCACHE=cache), check=True)
        checksum = sha256(target.read_bytes()).hexdigest()
        sums.append(f"{checksum}  {target.name}\n")
        script = replace_once(f"platform={platform}; expected='[^']+'",
                              f"platform={platform}; expected='{checksum}'", script)
    (output / "SHA256SUMS").write_text("".join(sums))
    if args.update_installer:
        INSTALLER.write_text(script)
    elif script != before:
        raise SystemExit("Installer pins differ. Check your Go toolchain or rebuild with --update-installer.")


if __name__ == "__main__":
    main()
