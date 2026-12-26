"""Independent CLI checks using equivalent declarations and a fresh deployment directory."""

from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import subprocess

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SECRET = "GROOT_TEST_PRIVATE_5E2B"
DEFINITIONS = json.loads((HERE / "definitions.json").read_text())
CASES = {
    "go": {
        "payments": '''package payments

import c "github.com/techsavvyash/groot/runtimes/go/config"

var Config = c.Group("payments",
  c.Bool("allow_refunds", c.Default(false), c.Reloadable()),
  c.Int64("max_amount", c.Default(int64(100000)), c.Min(1), c.Reloadable()),
  c.Provider[any]("storage.provider", c.Values("memory","postgres"), c.Default("memory")),
)

func init() { panic("inspection ran the application") }
''',
        "postgres": '''package postgres

import c "github.com/techsavvyash/groot/runtimes/go/config"

var Config = c.Group("postgres",
  c.Secret("dsn", c.RequiredWhen("payments.storage.provider", "postgres")),
  c.Int("max_connections", c.Default(5), c.Min(1)),
)
'''
    },
    "typescript": {
        "payments": '''import { Config as C } from "@groot/typescript-runtime"
export const Settings = C.group("payments", {
  refunds: C.boolean("allow_refunds", { default: false, lifecycle: "reloadable" }),
  max: C.int64("max_amount", { default: 100000, min: 1, lifecycle: "reloadable" }),
  storage: C.provider("storage.provider", { values: ["memory", "postgres"], default: "memory" })
})
throw new Error("inspection ran the application")
''',
        "postgres": '''import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("postgres", {
  dsn: Config.secret("dsn", { required: true, when: { key: "payments.storage.provider", equals: "postgres" } }),
  max: Config.integer("max_connections", { default: 5, min: 1 })
})
'''
    }
}


def exercise(cli, work, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    app = work / language
    app.mkdir()
    (app / "groot.yaml").write_text(f"version: 1\nname: checkout\nlanguage: {language}\n")
    if language == "go":
        (app / "go.mod").write_text(
            "module example.org/checkout\n\ngo 1.25.0\n\n"
            "require github.com/techsavvyash/groot/runtimes/go v0.0.0\n"
            f'replace github.com/techsavvyash/groot/runtimes/go => "{ROOT}/runtimes/go"\n'
        )
    else:
        (app / "package.json").write_text('{"name":"checkout","groot":{"language":"typescript"}}')
    for feature, text in CASES[language].items():
        src = "internal" if language == "go" else "src/modules"
        ext = "go" if language == "go" else "ts"
        target = app / src / feature / f"config.{ext}"
        target.parent.mkdir(parents=True)
        target.write_text(text)
    if language == "go":
        subprocess.run(["go", "mod", "tidy"], env=env, cwd=app, check=True)
    directory = app / "config"
    directory.mkdir()
    defaults = directory / "default.yaml"
    defaults.write_text("payments:\n  max_amount: 20  # keep the operator value\n")

    def run(*args, fail=False, **overrides):
        command = [cli, "config", *args]
        proc = subprocess.run(command, cwd=app, env={**env, **overrides}, capture_output=True, text=True)
        assert SECRET not in proc.stdout + proc.stderr, "operator value disclosed"
        if (proc.returncode != 0) != fail:
            raise AssertionError(f"{language} {args} exit={proc.returncode}: {proc.stdout} {proc.stderr}")
        return proc.stdout

    assert json.loads(run("list", "--json")) == DEFINITIONS
    run("sync")
    paths = [defaults, directory / "schema.json", app / ".env.example"]
    first = [p.read_bytes() for p in paths]
    assert "# keep the operator value" in defaults.read_text()
    assert "dsn:" not in defaults.read_text()
    editor = json.loads(paths[1].read_text())
    Draft202012Validator.check_schema(editor)
    assert json.loads(run("schema")) == editor
    validator = Draft202012Validator(editor)
    validator.validate({"payments": {"max_amount": 10, "allow_refunds": False}})
    assert not validator.is_valid({"payments": {"max_amount": 0}})
    assert not validator.is_valid({"payments": {"storage": {"provider": "unknown"}}})
    run("sync")
    assert first == [p.read_bytes() for p in paths], "second sync changed output"
    (directory / "development.yaml").write_text("payments:\n  max_amount: 30\n")
    (directory / "local.yaml").write_text("payments:\n  max_amount: 40\n")
    (directory / "production.yaml").write_text("payments:\n  max_amount: 50\n")
    for args, values, want in [
        ([], {}, 40),
        (["--env", "test"], {}, 20),
        (["--env", "production"], {}, 50),
        ([], {"GROOT_PAYMENTS__MAX_AMOUNT": "60"}, 60),
    ]:
        row = json.loads(run("explain", "payments.max_amount", "--json", *args, **values))
        assert row["value"] == want, row
    run("validate", GROOT_PAYMENTS__MAX_AMOUNT="0", fail=True)
    select = {"GROOT_PAYMENTS__STORAGE__PROVIDER": "postgres"}
    run("validate", **select, fail=True)
    active = {**select, "GROOT_POSTGRES__DSN": SECRET}
    run("validate", **active)
    row = json.loads(run("explain", "postgres.dsn", "--json", **active))
    assert row["sensitive"] and row["present"]
    diff = json.loads(run("diff", "development", "production", "--json", **active))
    amount = next(d for d in diff if d["key"] == "payments.max_amount")
    assert (amount["before"]["value"], amount["after"]["value"]) == (40, 50)
    assert json.loads(run("list", "--json", **active)) == DEFINITIONS
    assert json.loads(run("validate", "--json", **active)) == {"valid": True}
    assert not json.loads(run("validate", "--json", **select, fail=True))["valid"]
    assert "postgres.dsn" in run("explain", "postgres.dsn", **active)
    for value in ["-10", "8.5", "9223372036854775808"]:
        run("validate", GROOT_PAYMENTS__MAX_AMOUNT=value, fail=True)
    (directory / "development.yaml").write_text("payments:\n  legacy: true\n")
    report = json.loads(run("sync", "--json"))
    assert any(item["key"] == "payments.legacy" for item in report["obsolete"]), report
    run("validate", fail=True)
    (directory / "development.yaml").write_text("payments:\n  max_amount: 3\n  max_amount: 2\n")
    run("validate", fail=True)
    (directory / "development.yaml").unlink()
    run("validate", GROOT_PAYMENTS__STORAGE__PROVIDER=SECRET, fail=True)
    (directory / "development.yaml").write_text("payments: [" + SECRET)
    run("validate", fail=True)
    assert all(SECRET.encode() not in path.read_bytes() for path in paths)
    return json.loads(paths[1].read_text())


def main():
    schema = json.loads((ROOT / "spec/config/v1/definitions.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    validator.validate(DEFINITIONS)
    assert not validator.is_valid([{**DEFINITIONS[3], "default": SECRET}])
    with TemporaryDirectory(prefix="groot configuration ") as tmp:
        root = Path(tmp)
        cli = root / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        go = exercise(cli, root, "go")
        ts = exercise(cli, root, "typescript")
        assert go == ts, "editor schemas diverged"
    print("Go and TypeScript CLI configuration conformance passed")


if __name__ == "__main__":
    main()
