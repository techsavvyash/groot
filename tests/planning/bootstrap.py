"""Verify reviewed first-project creation and idempotent plans from the parent."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]


def exercise(cli, work, language):
    env = {key: value for key, value in os.environ.items() if not key.startswith(("GROOT_", "GOWORK"))}
    env.update(GROOT_FRAMEWORK=str(ROOT), GOWORK="off")
    spec = work / "application.yaml"
    document = {
        "version": 1,
        "application": {"name": "payments", "language": language},
        "modules": [{"name": "billing", "services": [{"name": "quote", "transports": ["http", "mcp"]}]}],
    }
    if language == "go":
        document["application"]["module"] = "example.org/billing"
    source = json.dumps(document).encode()
    spec.write_bytes(source)
    note = work / "unrelated.txt"
    note.write_text("untouched")
    target = work / "payments"

    def run(*args, cwd=work, fail=False):
        result = subprocess.run([cli, *args], cwd=cwd, env=env, capture_output=True, text=True, timeout=240)
        assert (result.returncode != 0) == fail, (language, args, result.stdout[-600:], result.stderr[-1000:])
        if fail:
            return result.stderr
        return json.loads(result.stdout)

    expected_parent = {"application.yaml", "unrelated.txt"}
    creation = run("plan", "application.yaml", "--json")
    assert creation["createsProject"] and creation["project"] == "payments"
    assert creation["language"] == language and len(creation["steps"]) >= 3
    assert creation["after"]["modules"][0]["id"] == "module:billing"
    assert creation["beforeFacts"] and creation["afterFacts"]
    files = {item["path"]: item for item in creation["files"]}
    assert "application.yaml" not in files and not any(path.startswith(".groot/tmp/") for path in files)
    assert {"groot.yaml", ".groot/state.json", "config/default.yaml", "config/schema.json", ".env.example",
            ".groot/runtime/manifest.json"} <= files.keys(), sorted(files)
    assert str(work) not in json.dumps(creation) and ".groot-bootstrap-" not in json.dumps(creation)
    assert {entry.name for entry in work.iterdir()} == expected_parent
    assert "--expect" in run("apply", fail=True)
    run("plan", "nested/../application.yaml", fail=True)
    spec.write_text(json.dumps({**document, "application": {**document["application"], "name": "../outside"}}))
    run("plan", fail=True)
    spec.write_bytes(source)
    assert {entry.name for entry in work.iterdir()} == expected_parent

    if language == "go":
        spec.write_bytes(source + b"\n")
        assert "plan identifier differs" in run("apply", "--expect", creation["id"], fail=True)
        spec.write_bytes(source)
        assert {entry.name for entry in work.iterdir()} == expected_parent

    target.mkdir()
    assert "without groot.yaml" in run("apply", "--expect", creation["id"], fail=True)
    assert not list(target.iterdir())
    target.rmdir()
    target.symlink_to(work)
    assert "already exists" in run("apply", "--expect", creation["id"], fail=True)
    target.unlink()

    applied = run("apply", "application.yaml", "--expect", creation["id"], "--json")
    assert applied == creation, "apply did not reproduce the reviewed project"
    assert {entry.name for entry in work.iterdir()} == expected_parent | {"payments"}
    assert note.read_text() == "untouched"
    for name, item in files.items():
        assert item["action"] == "create" and not Path(name).is_absolute() and ".." not in Path(name).parts
        assert hashlib.sha256((target / name).read_bytes()).hexdigest() == item["afterSha256"], name
    if language == "go":
        assert (target / "go.mod").read_text().startswith("module example.org/billing\n")
    else:
        dependencies = json.loads((target / "package-lock.json").read_text())["packages"]
        assert dependencies["node_modules/@groot/typescript-runtime"]["link"]
    repeated = run("plan", "application.yaml", "--json")
    assert not repeated.get("createsProject", False) and not repeated["files"], repeated
    assert not run("apply", "--expect", repeated["id"], "--json")["files"]
    assert (target / "groot.yaml").is_file()
    (target / "wrong.yaml").write_text(json.dumps({**document, "application": {**document["application"], "name": "different"}}))
    assert "does not match" in run("plan", "wrong.yaml", cwd=target, fail=True)
    print(language, "fresh project plan and idempotent parent apply verified", flush=True)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="groot bootstrap parent ") as scratch:
        base = Path(scratch)
        cli = base / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            work = base / language
            work.mkdir()
            exercise(cli, work, language)
