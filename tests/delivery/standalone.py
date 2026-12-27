"""Verify detached Books projects from an embedded-toolkit Groot release."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


def executable(value):
    candidate = Path(value)
    if not candidate.is_absolute() or not candidate.is_file() or not os.access(candidate, os.X_OK):
        raise argparse.ArgumentTypeError("expected an absolute path to an executable Groot binary")
    return candidate


def call(cwd, env, *args, success=True):
    result = subprocess.run(args, cwd=cwd, env=env, text=True, capture_output=True, timeout=600)
    if (result.returncode == 0) != success:
        raise AssertionError(f"{Path(args[0]).name} {args[1:3]} returned {result.returncode}\n"
                             f"{result.stdout[-800:]}\n{result.stderr[-1200:]}")
    return result.stdout if success else result.stderr


def isolated_environment(work, languages):
    env = {key: value for key, value in os.environ.items()
           if not key.startswith(("GROOT_", "GIT_"))
           and key not in ("NODE_OPTIONS", "NODE_PATH", "GOFLAGS", "GOPACKAGESDRIVER")}
    env.update(GOWORK="off", GOMAXPROCS=env.get("GOMAXPROCS", "2"))
    # Preserve toolchain/download caches before replacing HOME and XDG paths.
    if "go" in languages:
        env.update(json.loads(call(work, env, "go", "env", "-json", "GOPATH", "GOMODCACHE", "GOCACHE")))
    if "typescript" in languages:
        env["npm_config_cache"] = call(work, env, "npm", "config", "get", "cache").strip()
    home, cache = work / "home", work / "cache"
    home.mkdir()
    cache.mkdir()
    env.update(HOME=str(home), XDG_CACHE_HOME=str(cache), GOENV="off")
    return env, (home, cache)


def check_catalog(work, env, binaries, cache_roots):
    empty_path = work / "no toolchains"
    empty_path.mkdir()
    offline = dict(env, PATH=str(empty_path), GOPROXY="off", GOSUMDB="off", npm_config_offline="true")
    metadata = [json.loads(call(work, offline, cli, "version", "--json")) for cli in binaries]
    current = metadata[0]
    assert re.fullmatch(r"v\d+\.\d+\.\d+(?:[-+].+)?", current["cliVersion"]), current
    revision = current["toolkitRevision"]
    assert re.fullmatch(r"[0-9a-f]{64}", revision), current
    assert all(item == current for item in metadata), "install forms report different release metadata"
    assert all(not list(root.iterdir()) for root in cache_roots), "version populated the toolkit cache"
    for cli in binaries:
        catalog = json.loads(call(work, offline, cli, "templates", "--json"))
        books, = [item for item in catalog if item["name"] == "books"]
        assert set(books["languages"]) == {"go", "typescript"}, books
    caches = [namespace for root in cache_roots for namespace in root.rglob("groot-toolkit-v1")]
    namespace, = caches
    assert (namespace / f"{revision}-source").is_dir(), "catalog did not reuse the release toolkit digest"
    return current, offline, namespace


def check_failed_setup(work, offline, cli, revision, namespace):
    failure = call(work, offline, cli, "new", "failed", "--lang", "typescript", success=False)
    assert "Node.js" in failure, failure
    assert not (work / "failed").exists(), "failed TypeScript setup published a project"
    assert not (namespace / f"{revision}-typescript").exists(), "published failed TypeScript cache"
    assert not list(namespace.glob(".prepare-*")), "left private TypeScript preparation files"


def exercise(work, env, cli, language, version):
    with TemporaryDirectory(dir=work, prefix=f"standalone {language} ") as temp:
        parent = Path(temp)
        stubs = parent / "blocked tools"
        stubs.mkdir()
        invoked = parent / "unexpected tool invocation"
        blocked = ("node", "npm", "npx") if language == "go" else ("go",)
        for tool in blocked:
            path = stubs / tool
            path.write_text("#!/bin/sh\nprintf '%s\\n' \"$0\" >> \"$STANDALONE_TEST_BLOCKED_TOOLS\"\nexit 99\n")
            path.chmod(0o755)
        check_env = dict(env, PATH=os.pathsep.join((str(stubs), env.get("PATH", os.defpath))),
                         STANDALONE_TEST_BLOCKED_TOOLS=str(invoked))
        # The compiler is a dev dependency even in a production environment.
        if language == "typescript":
            check_env["NODE_ENV"] = "production"
        call(parent, check_env, cli, "new", "books", "--template", "books", "--lang", language)
        app = parent / "books"
        pin = json.loads((app / ".groot/runtime/manifest.json").read_text())
        assert pin["language"] == language, pin["language"]
        assert pin["toolkitRevision"] == version["toolkitRevision"], "pinned a different toolkit"
        call(app, check_env, cli, "check")
        call(app, check_env, cli, "build")
        doctor = json.loads(call(app, check_env, cli, "doctor", "--json"))
        assert doctor["valid"] and doctor["cliVersion"] == version["cliVersion"], doctor
        manifest = json.loads((app / "dist/groot/manifest.json").read_text())
        assert manifest["language"] == language and manifest["project"] == app.name
        assert manifest["cliVersion"] == version["cliVersion"]
        assert manifest["entrypoint"] in manifest["files"]
        relative = Path(manifest["entrypoint"]).relative_to("dist/app")
        assert ".." not in relative.parts
        entrypoint = app / "dist/app" / relative
        assert entrypoint.is_file(), f"missing build artifact {entrypoint.name}"
        if language == "go":
            assert os.access(entrypoint, os.X_OK), "Go service entrypoint is not executable"
        assert not invoked.exists(), f"{language} invoked an unrelated toolchain"
    print(f"Verified detached {language} Books from {version['cliVersion']}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=executable, required=True)
    parser.add_argument("--peer", type=executable, help="Compare version and offline catalog from a second install form")
    parser.add_argument("--language", choices=("go", "typescript", "both"), default="both")
    args = parser.parse_args()
    languages = ("go", "typescript") if args.language == "both" else (args.language,)
    binaries = (args.cli, args.peer) if args.peer else (args.cli,)
    with TemporaryDirectory(prefix="groot standalone release ") as temp:
        work = Path(temp)
        env, cache_roots = isolated_environment(work, languages)
        version, offline, namespace = check_catalog(work, env, binaries, cache_roots)
        revision = version["toolkitRevision"]
        check_failed_setup(work, offline, args.cli, revision, namespace)
        for language in languages:
            exercise(work, env, args.cli, language, version)
            assert (namespace / f"{revision}-typescript").is_dir() == (language == "typescript")


if __name__ == "__main__":
    main()
