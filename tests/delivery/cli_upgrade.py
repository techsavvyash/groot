"""Upgrade a disposable copy through the live release channel, without any toolchains."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
from tempfile import TemporaryDirectory

from standalone import call, executable


def snapshot(path):
    info = path.stat()
    return info.st_ino, info.st_mtime_ns, hashlib.sha256(path.read_bytes()).hexdigest()


def exercise(work, previous, release):
    home = work / "home"
    destination = work / "installed toolkit" / "bin"
    other = work / "other installation"
    project = work / "service"
    pin = project / ".groot/runtime/manifest.json"
    for folder in (home, destination, other, pin.parent):
        folder.mkdir(parents=True)
    pin.write_text('{"toolkitRevision":"preserve this service"}\n')
    pinned = snapshot(pin)
    shadow = other / "groot"
    shadow.write_text("#!/bin/sh\nexit 99\n")
    shadow.chmod(0o755)
    other_install = snapshot(shadow)
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "GROOT_", "XDG_"))}
    env.update(HOME=str(home), PATH=str(other), GROOT_INSTALL_DIR=str(other), GOBIN=str(other))

    binary = destination / "groot"
    entry = work / "start groot"
    entry.symlink_to(binary)
    shutil.copy2(previous, binary)
    receipt = destination / ".groot-binary.sha256"
    prior = previous.with_name(receipt.name)
    if prior.is_file() and previous.name == "groot":
        shutil.copy2(prior, receipt)
    before = snapshot(binary)
    recorded = snapshot(receipt) if receipt.exists() else None

    def run(*args):
        return json.loads(call(project, env, entry, *args, "--json"))

    expected = json.loads(call(project, env, release, "version", "--json"))
    original = run("version")["cliVersion"]
    for flag in ("--check", "--dry-run"):
        check = run("upgrade", flag)
        assert check["status"] == "available", check
        assert check["currentVersion"] == original and check["latestVersion"] == expected["cliVersion"], check
        assert check["path"] == str(binary), check
        assert snapshot(binary) == before
        assert (snapshot(receipt) if receipt.exists() else None) == recorded

    result = run("upgrade")
    assert result == dict(check, status="upgraded", previousVersion=original,
                          currentVersion=expected["cliVersion"]), result
    after = snapshot(binary)
    assert after[0] != before[0] and after[2] == snapshot(release)[2]
    assert receipt.read_text() == after[2] + "\n"
    final_receipt = snapshot(receipt)
    assert run("version") == expected
    assert any(item["name"] == "books" for item in run("templates"))
    again = run("upgrade")
    assert again == dict(check, status="current", currentVersion=expected["cliVersion"]), again
    assert snapshot(binary) == after and snapshot(receipt) == final_receipt
    assert entry.is_symlink() and entry.resolve() == binary
    assert list(other.iterdir()) == [shadow] and snapshot(shadow) == other_install
    assert {file.name for file in destination.iterdir()} == {binary.name, receipt.name}
    assert snapshot(pin) == pinned and set(project.rglob("*")) == {pin, pin.parent, pin.parent.parent}
    print(f'{original} -> {expected["cliVersion"]} via symlink, preserved service and second install, repeat OK')


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", required=True, type=executable, help="Older upgrade-capable Groot")
    parser.add_argument("--release", required=True, type=executable, help="Current standalone release for this machine")
    args = parser.parse_args()
    with TemporaryDirectory(prefix="groot self upgrade ") as temp:
        exercise(Path(temp).resolve(), args.cli.resolve(), args.release.resolve())
