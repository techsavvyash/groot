"""Upgrade a real prior installed toolkit and its generated applications on disk."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
from tempfile import TemporaryDirectory

sys.dont_write_bytecode = True
from install import PUBLIC, ROOT, run

PREVIOUS = "1d477791d86f2a8bf2b6a46dbbe7455dadd9b44d"


def snapshot(app):
    return {p.relative_to(app).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
            for p in app.rglob("*") if p.is_file() and p.relative_to(app).parts[0] not in
            ("node_modules", "dist", ".git", "service")}


def exercise(work, env, previous, current, lang):
    def cli(binary, *args):
        return run(app, env, binary, *args)

    with TemporaryDirectory(dir=work, prefix=f"rollback {lang} ") as rollback:
        backup = Path(rollback) / ("rollback " + lang)
        with TemporaryDirectory(dir=work, prefix=f"upgrade {lang} ") as upgrade_dir:
            upgrade = Path(upgrade_dir)
            name = "shipping-" + lang
            run(upgrade, env, previous, "new", name, "--lang", lang)
            app = upgrade / name
            for kind in ("service", "http", "mcp"):
                cli(previous, "generate", kind, "shipping/quote")
            cli(previous, "wire")
            rule = app / ("internal/shipping/app/quote.go" if lang == "go" else "src/modules/shipping/app/quote.ts")
            with rule.open("a") as f:
                f.write("\n// preserved handwritten feature policy\n")
            original = rule.read_bytes()
            cli(previous, "check")
            old = snapshot(app)
            shutil.copytree(app, backup, ignore=shutil.ignore_patterns("node_modules", ".git"))
            print(lang, "generated and checked by previous installed CLI", flush=True)
            proposal = json.loads(cli(current, "runtime", "update", "--dry-run", "--json"))
            assert old == snapshot(app), "a preview changed the original project"
            assert proposal["files"], "different toolkit revisions must record the upgrade"
            assert proposal["runtimeABI"] == 1
            assert proposal["toolkitRevision"] == json.loads(cli(current, "version", "--json"))["toolkitRevision"]
            cli(current, "runtime", "update", "--expect", proposal["id"])
            assert rule.read_bytes() == original
            assert not json.loads(cli(current, "runtime", "update", "--dry-run", "--json"))["files"]
            if lang == "typescript":
                run(app, env, "npm", "ci", "--no-audit", "--no-fund")
            cli(current, "wire")
            cli(current, "check")
            cli(current, "test")
            cli(current, "build")
            assert json.loads(cli(current, "doctor", "--json"))["valid"]
            assert rule.read_bytes() == original
            print(lang, "upgraded, tested and packaged with the new CLI", flush=True)
        # Reinstall dependencies only after disposing of the upgraded project.
        app = backup
        if lang == "typescript":
            run(app, env, "npm", "ci", "--no-audit", "--no-fund")
        assert old == snapshot(app)
        cli(previous, "check")
        cli(previous, "build")
        assert json.loads(cli(previous, "doctor", "--json"))["valid"]
        print(lang, "reverted to previous runtime and CLI from the saved source", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--published", action="store_true")
    parser.add_argument("--revision", default="HEAD")
    parser.add_argument("--previous", default=PREVIOUS)
    parser.add_argument("--language", choices=("go", "typescript", "both"), default="both")
    args = parser.parse_args()
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "GROOT_", "GOWORK"))}
    env["GOWORK"] = "off"
    with TemporaryDirectory(prefix="groot release ") as temp:
        work = Path(temp)
        current_prefix = work / "install current"
        current = current_prefix / "bin/groot"
        with TemporaryDirectory(dir=work, prefix="install previous ") as previous_dir:
            previous_prefix = Path(previous_dir)
            previous = previous_prefix / "bin/groot"
            with TemporaryDirectory(dir=work, prefix="framework source ") as source:
                repository = Path(source) / "checkout"
                run(work, env, "git", "clone", "--quiet", "--no-local",
                    PUBLIC if args.published else ROOT, repository)
                target_revision = run(
                    repository, env, "git", "rev-parse", "--verify", "--end-of-options",
                    args.revision + "^{commit}",
                ).strip()
                for name, prefix, binary in (
                    (args.previous, previous_prefix, previous),
                    (target_revision, current_prefix, current),
                ):
                    run(repository, env, "git", "checkout", "--quiet", "--detach", name)
                    revision = run(repository, env, "git", "rev-parse", "HEAD").strip()
                    if args.published:
                        run(repository, env, "git", "merge-base", "--is-ancestor", revision, "origin/main")
                    run(work, env, repository / "scripts/install.sh", "--prefix", prefix, "--revision", revision)
                    assert json.loads(run(work, env, binary, "version", "--json"))["toolkitRevision"] == revision
                    print("Installed", revision, flush=True)
            # Both installations must work once the original checkout is gone.
            for target in ("go", "typescript") if args.language == "both" else (args.language,):
                exercise(work, env, previous, current, target)

        if args.published:
            # Exercise a detached installation, including the shipped template
            # catalog and its pinned runtimes. No framework checkout is required.
            published_env = dict(env)
            if "GROOT_PG_BINDIR" in os.environ:
                published_env["GROOT_PG_BINDIR"] = os.environ["GROOT_PG_BINDIR"]
            postgres = os.environ.get("GROOT_VERIFY_POSTGRES") == "1" or "GROOT_PG_BINDIR" in published_env
            cli_args = ("--cli", current, "--language", args.language)
            if postgres:
                print(run(work, published_env, sys.executable, ROOT / "tests/storage/generated.py",
                          *cli_args, timeout=900), end="", flush=True)
            for script in ("parity", "scaffold", "extensions", "iteration"):
                extra = ["--postgres"] if postgres and script == "parity" else []
                print(f"Testing installed Books {script}", flush=True)
                print(run(work, published_env, sys.executable, ROOT / f"tests/books/{script}.py",
                          *cli_args, *extra, timeout=1500), end="", flush=True)
            print("Testing Heimdall access with installed Books", flush=True)
            extra = ["--postgres"] if postgres else []
            print(run(work, published_env, sys.executable, ROOT / "tests/heimdall/check.py",
                      *cli_args, "--installed", "--transport-options", *extra, timeout=1500), end="", flush=True)


if __name__ == "__main__":
    main()
