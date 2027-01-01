"""Install a committed toolkit, move it and rebuild both starters without the source repo."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]
PUBLIC = "https://github.com/techsavvyash/groot.git"


def run(root, env, *args, fail=False, timeout=240):
    result = subprocess.run(args, cwd=root, env=env, timeout=timeout,
                            capture_output=True, text=True)
    if (result.returncode != 0) != fail:
        raise AssertionError(f"{Path(str(args[0])).name} {args[1:3]} exit={result.returncode}\n"
                             f"{result.stdout[-450:]}\n{result.stderr[-720:]}")
    return result.stdout


def assert_clean_source_diff(cli, app, env):
    before_status = run(app, env, "git", "status", "--porcelain=v1", "-z")
    assert not before_status, f"fixture is not clean before diff: {before_status!r}"
    index = (app / ".git/index").read_bytes()
    worktrees = run(app, env, "git", "worktree", "list", "--porcelain")
    private = app / ".groot"
    paths = {item.relative_to(private) for item in private.rglob("*")}
    report = json.loads(run(app, env, cli, "diff", "--base", "main", "--json"))
    assert report["changes"] == [], report
    assert (app / ".git/index").read_bytes() == index, "diff modified the Git index"
    assert run(app, env, "git", "--no-optional-locks", "status", "--porcelain=v1", "-z") == before_status
    assert run(app, env, "git", "worktree", "list", "--porcelain") == worktrees
    assert {item.relative_to(private) for item in private.rglob("*")} == paths, "diff left private state"


def exercise(cli, work, env, lang):
    name = f"moving-{lang}"
    run(work, env, cli, "new", name, "--lang", lang)
    app = work / name
    assert (app / "groot.yaml").read_text().startswith("version: 2\n")
    assert not (app / "application.yaml").exists() and not list(app.glob(".groot*.json"))
    assert json.loads((app / ".groot/state.json").read_text())["version"] == 1
    for kind in ("service", "http", "mcp"):
        run(app, env, cli, "generate", kind, "shipping/quote")
    run(app, env, cli, "wire")
    run(app, env, cli, "check")
    runtime = app / ".groot" / "runtime" / lang
    assert runtime.is_dir() and not runtime.is_symlink()
    assert not any(item.is_symlink() for item in runtime.rglob("*")), "runtime depends on external files"
    assert not any(p.name in (".env", ".npmrc", ".git", "node_modules") for p in runtime.rglob("*"))
    for manifest in (["go.mod", "go.sum"] if lang == "go" else ["package.json", "package-lock.json"]):
        data = (app / manifest).read_text()
        assert str(work) not in data and str(ROOT) not in data, "host-local path in generated project"
    run(app, env, "git", "-c", "core.hooksPath=/dev/null", "init", "-q", "-b", "main")
    scratch = app / ".groot/tmp/cache"
    scratch.mkdir(parents=True, exist_ok=True)
    (scratch / "leftover").write_text("temporary")
    run(app, env, "git", "add", "--", ".")
    run(app, env, "git", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false",
        "commit", "-qm", "Temporary source baseline")
    assert_clean_source_diff(cli, app, env)
    tracked = run(app, env, "git", "ls-files", "-z").rstrip("\0").split("\0")
    assert ".groot/state.json" in tracked and ".groot/runtime/manifest.json" in tracked
    assert not any(name.startswith(".groot/tmp/") for name in tracked)
    dry = json.loads(run(app, env, cli, "clean", "--dry-run", "--json"))
    assert dry["dryRun"] and dry["files"] == [{"action": "remove", "path": ".groot/tmp/"}]
    assert (scratch / "leftover").exists()
    run(app, env, cli, "clean")
    assert not (app / ".groot/tmp").exists()
    assert json.loads(run(app, env, cli, "clean", "--json"))["files"] == []
    assert json.loads(run(app, env, cli, "project", "migrate", "--dry-run", "--json"))["files"] == []
    assert not run(app, env, "git", "status", "--porcelain")
    # Simulate a fresh repository checkout rather than carrying dependencies and build outputs.
    moved = work / "fresh source" / name
    for item in tracked:
        dest = moved / item
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(app / item, dest)
    shutil.copytree(app / ".git", moved / ".git")
    app.rename(work / ("unused-original-" + lang))
    assert (moved / runtime.relative_to(app)).is_dir(), "pinned runtime is ignored by Git"
    assert not (moved / "node_modules").exists()
    assert not (moved / "dist").exists()
    if lang == "typescript":
        run(moved, env, "npm", "ci", "--no-audit", "--no-fund")
        run(moved, env, "npm", "run", "typecheck")
        storage = moved / runtime.relative_to(app) / "storage"
        assert (storage / "dist/index.d.ts").is_file()
        assert (storage / "dist/index.js").is_file()
        assert not (moved / "node_modules/@effect/sql-pg").exists(), "unused driver installed in starter"
    else:
        run(moved, env, "go", "test", "./...")
        # The service may not import every package in its runtime yet. Compile
        # all pinned packages so missing embedded assets fail before release.
        run(moved / runtime.relative_to(app), env, "go", "test", "./...")
    run(moved, env, cli, "wire")
    run(moved, env, cli, "check")
    assert_clean_source_diff(cli, moved, env)
    run(moved, env, cli, "contracts", "export")
    run(moved, env, cli, "test")
    run(moved, env, cli, "build")
    assert json.loads(run(moved, env, cli, "doctor", "--json"))["valid"]
    ledger = moved / ".groot/runtime/manifest.json"
    ledger_contents = ledger.read_bytes()
    ledger.unlink()
    for command in ("check", "build", "doctor"):
        run(moved, env, cli, command, fail=True)
    ledger.write_bytes(ledger_contents)
    doc = json.loads((moved / "dist/contracts/openapi.json").read_text())
    assert "/v1/shipping/quote" in doc["paths"]
    print(lang, "rebuilt from tracked files after moving project and toolkit", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--revision", default="HEAD")
    parser.add_argument("--published", action="store_true")
    args = parser.parse_args()
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "GROOT_", "GOWORK"))}
    env.update({"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull,
                "GIT_AUTHOR_NAME": "Groot fixture", "GIT_AUTHOR_EMAIL": "fixture@example.invalid",
                "GIT_COMMITTER_NAME": "Groot fixture", "GIT_COMMITTER_EMAIL": "fixture@example.invalid"})
    with TemporaryDirectory(prefix="groot installer ") as temp:
        work = Path(temp)
        checkout = work / "framework checkout"
        prefix = work / "installed toolkit"
        source = PUBLIC if args.published else str(ROOT)
        run(work, env, "git", "clone", "--no-local", "--quiet", source, checkout)
        run(checkout, env, "git", "checkout", "--quiet", "--detach", args.revision)
        revision = run(checkout, env, "git", "rev-parse", "HEAD").strip()
        if args.published:
            run(checkout, env, "git", "merge-base", "--is-ancestor", revision, "origin/main")
        print("Installing Groot", revision, flush=True)
        entry = checkout / "scripts/install.sh"
        prefix.mkdir()
        keep = prefix / "keep"
        keep.write_text("unrelated data")
        # The source installer coordinates with self-upgrade and the standalone
        # installer. A failed attempt must not consume the previous receipt.
        binary = prefix / "bin/groot"
        binary.parent.mkdir()
        lock = binary.parent / ".groot-install-lock"
        lock.mkdir()
        run(work, env, entry, "--prefix", prefix, "--revision", revision, fail=True)
        assert lock.is_dir() and not (prefix / "lib/groot/.install-lock").exists()
        lock.rmdir()
        receipt = binary.parent / ".groot-binary.sha256"
        binary.write_bytes(b"previous installation")
        binary.chmod(0o755)
        receipt.write_text("0" * 64 + "\n")
        run(work, env, entry, "--prefix", prefix, "--revision", revision, fail=True)
        assert receipt.read_text() == "0" * 64 + "\n" and not lock.exists()
        record = hashlib.sha256(binary.read_bytes()).hexdigest() + "\n"
        receipt.write_text(record)
        run(work, env, entry, "--prefix", prefix, "--revision", "not-a-real-revision", fail=True)
        assert binary.read_bytes() == b"previous installation" and receipt.read_text() == record
        run(work, env, entry, "--prefix", prefix, "--revision", revision)
        assert not receipt.exists() and not lock.exists()
        assert not (prefix / "lib/groot" / revision / "node_modules/@techsavvyash/heimdall-sdk").exists()
        run(work, env, entry, "--prefix", prefix, "--revision", "not-a-real-revision", fail=True)
        binary_data = binary.read_bytes()
        protocol = prefix / "lib/groot" / revision / "backends/typescript/src/protocol-cli.ts"
        protocol_data = protocol.read_bytes()
        protocol.unlink()
        run(work, env, entry, "--prefix", prefix, "--revision", revision, fail=True)
        assert binary.read_bytes() == binary_data, "reinstall replaced the prior executable on failure"
        protocol.write_bytes(protocol_data)
        assert keep.read_text() == "unrelated data"
        checkout.rename(work / "unused-checkout")
        moved = work / "relocated toolkit"
        prefix.rename(moved)
        cli = moved / "bin/groot"
        assert json.loads(run(work, env, cli, "version", "--json"))["irVersions"] == ["1.0", "2.0"]
        env["GOWORK"] = "off"
        for lang in ("go", "typescript"):
            exercise(cli, work, env, lang)


if __name__ == "__main__":
    main()
