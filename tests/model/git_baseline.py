"""Compare an ordinary generated app to a committed main without an IR export."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]


def exercise(cli, work, language):
    env = {key: value for key, value in os.environ.items() if not key.startswith(("GIT_", "GROOT_"))}
    env.update(GROOT_FRAMEWORK=str(ROOT), GOWORK="off", GOMAXPROCS="2")

    def run(dir, *args, fail=False, overrides=None):
        result = subprocess.run(args, cwd=dir, env={**env, **(overrides or {})}, capture_output=True, timeout=180)
        assert (result.returncode != 0) == fail, (args, result.stdout[-1000:], result.stderr[-1000:])
        return result.stderr if fail else result.stdout

    run(work, "git", "init", "-q", "-b", "main")
    run(work, "git", "config", "user.email", "baseline@example.invalid")
    run(work, "git", "config", "user.name", "Groot fixture")
    run(work, "git", "config", "commit.gpgsign", "false")
    sub = work / "directory with spaces"
    sub.mkdir()
    run(sub, cli, "new", "inventory", "--lang", language, "--pin-runtime")
    app = sub / "inventory"
    run(app, cli, "generate", "service", "shipping/quote")
    run(app, cli, "generate", "http", "shipping/quote")
    run(app, cli, "wire")
    run(work, "git", "add", ".")
    run(work, "git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "Committed source without an IR export")
    run(work, "git", "switch", "-qc", "working")
    assert json.loads(run(app, cli, "diff", "--base", "main", "--json"))["changes"] == []
    run(app, cli, "generate", "mcp", "shipping/quote")
    run(app, cli, "wire")
    run(work, "git", "add", ".")
    sentinel = app / "untracked.txt"
    sentinel.write_text("leave unchanged")
    marker = work / "ambient-tool-ran"
    if language == "go":
        hook = app / "poison-go"
        hook.write_text('#!/bin/sh\nprintf "unsafe" > "$GROOT_TEST_POISON_MARKER"\nexit 1\n')
        hook.chmod(0o755)
        ambient = {"GOFLAGS": "-mod=mod -toolexec=./poison-go"}
        watched = {path: (app / path).read_bytes() for path in ("go.mod", "go.sum")}
    else:
        hook = app / "poison-node.cjs"
        hook.write_text('require("node:fs").writeFileSync(process.env.GROOT_TEST_POISON_MARKER, "unsafe"); process.exit(1)\n')
        ambient = {"NODE_OPTIONS": "--require=./poison-node.cjs"}
        watched = {path: (app / path).read_bytes() for path in ("package.json", "package-lock.json")}
    ambient["GROOT_TEST_POISON_MARKER"] = str(marker)
    (app / ".groot/tmp").mkdir(exist_ok=True)
    (app / ".groot/tmp/live.json").symlink_to(work / "missing-live-observations")
    local_tmp = app / "local temp"
    local_tmp.mkdir()
    ambient["TMPDIR"] = str(local_tmp)
    before = run(work, "git", "status", "--porcelain=v1", "-z")
    index = (work / ".git/index").read_bytes()
    result = json.loads(run(app, cli, "diff", "--base", "main", "--json", overrides=ambient))
    assert not marker.exists(), "ambient Go or Node tool hooks ran during source inspection"
    assert not list(local_tmp.iterdir()), "source inspection left a staging tree"
    assert all((app / path).read_bytes() == expected for path, expected in watched.items())
    assert any(item["id"] == "tool:shipping/quote" and "added" in item["change"] for item in result["changes"]), result
    assert (work / ".git/index").read_bytes() == index
    assert run(work, "git", "status", "--porcelain=v1", "-z") == before
    assert sentinel.read_text() == "leave unchanged"
    assert run(work, "git", "branch", "--show-current").strip() == b"working"
    if language == "go":
        mod = app / "go.mod"
        rule = app / "internal/shipping/app/quote.go"
        original_mod, original_rule = mod.read_bytes(), rule.read_bytes()
        with TemporaryDirectory(prefix="unrequired-lib-", dir=app) as local:
            library = Path(local)
            (library / "go.mod").write_text("module example.test/lib\n\ngo 1.25.0\n")
            (library / "stock.go").write_text("package lib\nconst Stock = 1\n")
            changed_mod = original_mod + f"\nreplace example.test/lib => ./{library.name}\n".encode()
            mod.write_bytes(changed_mod)
            package, remainder = original_rule.split(b"\n", 1)
            rule.write_bytes(package + b'\nimport "example.test/lib"\n' + remainder + b"\nvar _ = lib.Stock\n")
            failure = run(app, cli, "diff", "--base", "main", "--json", fail=True, overrides={
                "GOFLAGS": "-mod=mod", "GOPROXY": "off", "GOSUMDB": "off", "GOWORK": "off",
            })
            assert b"cannot inspect current Groot source offline" in failure, failure
            assert mod.read_bytes() == changed_mod
            assert (app / "go.sum").read_bytes() == watched["go.sum"]
        mod.write_bytes(original_mod)
        rule.write_bytes(original_rule)
    if language == "typescript":
        lock = app / "package-lock.json"
        installed = lock.read_bytes()
        lock.write_bytes(installed + b"\n")
        failure = run(app, cli, "diff", "--base", "main", "--json", fail=True)
        assert b"dependency pin differs" in failure, failure
        lock.write_bytes(installed)
        runtime_link = app / "node_modules/@groot/typescript-runtime"
        correct_link = os.readlink(runtime_link)
        runtime_link.unlink()
        runtime_link.symlink_to("../../.groot/runtime/typescript/storage")
        failure = run(app, cli, "diff", "--base", "main", "--json", fail=True)
        assert b"installed TypeScript runtime link differs" in failure, failure
        runtime_link.unlink()
        runtime_link.symlink_to(correct_link)
        external = app / "src/invalid-reference.ts"
        external.write_text('import "../../../../working-only.js"\n')
        run(work, "git", "add", str(external))
        run(work, "git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "Escaping historical import")
        failure = run(app, cli, "diff", "--base", "HEAD", "--json", fail=True)
        assert b"outside the committed project" in failure, failure
        run(work, "git", "rm", str(external))
    link = app / "unsafe-link"
    link.symlink_to("/etc/passwd")
    run(work, "git", "add", str(link))
    run(work, "git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "Unsafe historical source")
    failure = run(app, cli, "diff", "--base", "HEAD", "--json", fail=True)
    assert b"unsupported link, submodule or unsafe path" in failure, failure
    print(language, "committed source baseline and no-mutation checks passed", flush=True)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="groot git baseline ") as scratch:
        base = Path(scratch)
        cli = base / "groot"
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True,
                       env={**os.environ, "GOMAXPROCS": "2"})
        for language in sys.argv[1:] or ("go", "typescript"):
            repo = base / language
            repo.mkdir()
            exercise(cli, repo, language)
