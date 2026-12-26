"""Verify compatible pinned runtime upgrades, refusal and Git-style reversion."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]


def exercise(cli, work, lang, env):
    def run(cwd, *args, fail=False):
        result = subprocess.run([cli, *args], cwd=cwd, env=env,
                                capture_output=True, text=True, timeout=150)
        if (result.returncode != 0) != fail:
            raise AssertionError((lang, args, result.returncode, result.stderr[-1000:]))
        return result.stdout

    name = "upgrade-" + lang
    run(work, "new", name, "--lang", lang)
    app = work / name
    ledger = app / ".groot/runtime/manifest.json"
    initial = ledger.read_bytes()
    old = json.loads(initial)
    old.pop("runtimeABI", None)
    old["toolkitRevision"] = "1" * 40
    previous = json.dumps(old).encode()
    ledger.write_bytes(previous)
    run(app, "check")  # Compatible previous ledger and a different provenance.
    preview = json.loads(run(app, "runtime", "update", "--dry-run", "--json"))
    assert ledger.read_bytes() == previous
    assert any(edit["path"] == ".groot/runtime/manifest.json" for edit in preview["files"])
    run(app, "runtime", "update", "--expect", "different-plan", fail=True)
    assert ledger.read_bytes() == previous
    run(app, "runtime", "update", "--expect", preview["id"])
    current = ledger.read_bytes()
    assert json.loads(current)["runtimeABI"] == 1
    assert not json.loads(run(app, "runtime", "update", "--dry-run", "--json"))["files"]
    # Reverting checked-in runtime files restores the compatible prior ABI.
    ledger.write_bytes(previous)
    run(app, "check")
    ledger.write_bytes(json.dumps({**old, "runtimeABI": 999}).encode())
    run(app, "check", fail=True)
    run(app, "runtime", "update", "--dry-run", fail=True)
    ledger.write_bytes(current)
    runtime_file = app / next(iter(json.loads(current)["files"]))
    runtime_file.write_bytes(runtime_file.read_bytes() + bytes([10]))
    run(app, "runtime", "update", "--dry-run", fail=True)
    print(lang, "compatible upgrade, guarded apply, revert and refusal passed", flush=True)


def main():
    env = {key: value for key, value in os.environ.items() if not key.startswith("GROOT_")}
    env["GOWORK"] = "off"
    with TemporaryDirectory(prefix="groot runtime upgrade ") as tmp:
        work = Path(tmp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for lang in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, work, lang, env)


if __name__ == "__main__":
    main()
