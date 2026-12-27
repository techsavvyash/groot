"""Exercise additive generation from a clean starter without relying on a working tree."""
from hashlib import sha256
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import subprocess

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SECRET = "GROOT_PLAN_VALUE_24C518"
SPEC = (HERE / "application.yaml").read_text()
SLICE = {"version": 1, "modules": [{"name": "shipping", "services": [
    {"name": "quote", "transports": ["http", "mcp"]}, {"name": "calculate-tax"}
]}]}


def sha(file):
    return sha256(file.read_bytes()).hexdigest()


def inventory(project):
    files = {}
    for directory, dirs, names in os.walk(project):
        dirs[:] = [d for d in dirs if d not in (".git", "node_modules")]
        for name in names:
            path = Path(directory) / name
            files[str(path.relative_to(project))] = sha(path), path.stat().st_mtime_ns
    return files


def exercise(cli, tmp, language):
    app = tmp / ("order-" + language)
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    subprocess.run([cli, "new", app.name, "--lang", language], cwd=tmp, env=env, check=True)
    env["GROOT_PRIVATE__KEY"] = SECRET
    (app / ".env").write_text(f"GROOT_PRIVATE__KEY={SECRET}\n")
    (app / "config/local.yaml").write_text(f"# {SECRET}\n")
    (app / "application.yaml").write_text(SPEC)

    def run(*args, fail=False):
        result = subprocess.run([cli, *args], cwd=app, env=env, capture_output=True, text=True, timeout=150)
        assert SECRET not in result.stdout + result.stderr
        if "--json" in args:
            assert str(tmp) not in result.stdout
        if (result.returncode != 0) != fail:
            raise AssertionError(f"{language} {args} exit={result.returncode}: {result.stdout} {result.stderr}")
        return result.stdout

    before = inventory(app)
    one = json.loads(run("generate", "service", "shipping/quote", "--dry-run", "--json"))
    assert one["files"] and one["after"] != one["before"]
    assert before == inventory(app), "single generator preview changed project"
    plan = json.loads(run("plan", "--json"))
    assert plan == json.loads(run("plan", "--json")), "plan depends on staging path"
    assert plan["version"] == 1 and plan["files"] and len(plan["id"]) == 64
    assert len(plan["after"]["modules"][0]["providers"]) == 2
    assert [f["path"] for f in plan["files"]] == sorted(f["path"] for f in plan["files"])
    run("apply", "--expect", one["id"], fail=True)
    assert before == inventory(app), "mismatched plan modified source"
    published = json.loads(run("apply", "--expect", plan["id"], "--json"))
    assert published == plan
    after = inventory(app)
    for item in plan["files"]:
        relative = item["path"]
        assert relative in after
        assert after[relative][0] == item["afterSha256"]
        assert item["action"] == ("update" if relative in before else "create")
        if relative in before:
            assert before[relative][0] == item["beforeSha256"]
    assert {key for key in after if before.get(key) != after[key]} == {f["path"] for f in plan["files"]}
    assert not before.keys() - after.keys()
    assert json.loads(run("inspect", "--json")) == plan["after"]
    assert json.loads(run("plan", "--json"))["files"] == []
    assert after == inventory(app)
    run("check")
    tests = run("test")
    if language == "typescript":
        assert "tests 0" not in tests and "quote" in tests.lower(), tests
    source = app / ("internal/shipping/app/quote.go" if language == "go" else "src/modules/shipping/app/quote.ts")
    with source.open("a") as out:
        out.write("\n// handwritten business rule\n")
    revised = inventory(app)
    assert json.loads(run("apply", "--json"))["files"] == []
    assert revised == inventory(app), "replay changed an existing implementation"
    for invalid in (
        SPEC.replace("name: quote", "name: ../quote"),
        SPEC.replace("[http, mcp]", "[http, http]"),
        SPEC.replace("name: calculate-tax", "name: quote"),
        SPEC + "extra: true\n",
    ):
        (app / "application.yaml").write_text(invalid)
        original = inventory(app)
        run("apply", fail=True)
        assert original == inventory(app), "invalid spec changed project"
    if language == "go":
        # Legacy Go projects take their identity from the original directory.
        # Staging must not substitute its own random name or publish a manifest.
        (app / "groot.yaml").rename(tmp / "original-groot.yaml")
        (app / "application.yaml").write_text(SPEC.rstrip() + "\n      - name: estimate\n")
        # On a case-insensitive volume a nested Wire process sees this exact
        # spelling when it inventories the temporary .groot directory.
        notes = app / ".GROOT" / "notes"
        if (app / ".groot").is_dir() and notes.parent.is_dir() and notes.parent.samefile(app / ".groot"):
            (app / ".groot").rename(notes.parent)
        else:
            notes.parent.mkdir(exist_ok=True)
        notes.write_text("leave this in place")
        previous = inventory(app)
        snapshot = json.loads(run("inspect", "--full", "--json"))
        assert snapshot["name"] == app.name
        legacy = json.loads(run("plan", "--json"))
        assert legacy["project"] == app.name and legacy["files"], legacy
        edited = {file["path"] for file in legacy["files"]}
        assert "groot.yaml" not in edited
        assert all(path.lower() != ".groot/staged-project-name" for path in edited)
        assert json.loads(run("plan", "--json")) == legacy
        assert previous == inventory(app), "legacy preview modified source"
        assert json.loads(run("apply", "--expect", legacy["id"], "--json")) == legacy
        assert json.loads(run("plan", "--json"))["files"] == []
        assert json.loads(run("inspect", "--full", "--json"))["name"] == app.name
        assert not (app / "groot.yaml").exists()
        assert notes.read_text() == "leave this in place"
        assert {path for path, state in inventory(app).items() if previous.get(path) != state} == edited
    assert not list(tmp.glob(".groot-plan-*"))


def main():
    schema = json.loads((ROOT / "spec/application/v1/application.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    validator.validate(SLICE)
    assert not validator.is_valid({"version": 1})
    assert not validator.is_valid({**SLICE, "unknown": True})
    with TemporaryDirectory(prefix="groot planning ") as temp:
        work = Path(temp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in ("go", "typescript"):
            exercise(cli, work, language)
            print(f"{language} plan/apply conformance passed", flush=True)


if __name__ == "__main__":
    main()
