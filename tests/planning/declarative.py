"""Prove one reviewed spec can bootstrap either native backend and detect drift."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

import yaml

sys.dont_write_bytecode = True
from check import ROOT, inventory
from project_schema import SCHEMA

SOURCE = Path(__file__).with_name("payments.yaml").read_text()


def exercise(cli, work, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    app = work / "payments"
    intent = work / "groot.yaml"
    document = SOURCE.replace("language: typescript", "language: " + language)
    document += "config: {directory: deployment/settings}\n"
    SCHEMA.validate(yaml.safe_load(document))
    intent.write_text(document)

    def run(*args, cwd=work, fails=False):
        result = subprocess.run([cli, *args], cwd=cwd, env=env, timeout=300, text=True, capture_output=True)
        assert fails == (result.returncode != 0), (language, args, result.stderr[-2000:], result.stdout[-800:])
        return result.stderr if fails else result.stdout

    plan = json.loads(run("plan", "--json"))
    assert plan["createsProject"] and not app.exists()
    assert [s["kind"] for s in plan["steps"]] == ["module", "port", "adapter", "service", "http", "mcp"]
    assert json.loads(run("apply", "--expect", plan["id"], "--json")) == plan
    assert not (app / "application.yaml").exists() and not list(app.glob(".groot*.json"))
    assert (app / ".groot/state.json").is_file()
    assert not (app / ".groot/tmp").exists()
    assert not (app / "config").exists(), "left default configuration at the wrong path"
    for name in ["default.yaml", "schema.json"]:
        assert (app / "deployment/settings" / name).is_file()
    for name in [".gitignore", "README.md", "AGENTS.md"]:
        assert "deployment/settings/local.yaml" in (app / name).read_text()
    SCHEMA.validate(yaml.safe_load((app / "groot.yaml").read_text()))
    model = json.loads(run("inspect", "--full", cwd=app))
    service = next(p for p in model["providers"] if "port:payments/inbound/Create" in p["portIds"])
    assert [r["portId"] for r in model["requirements"] if r["consumerId"] == service["id"]] == [
        "port:payments/outbound/PaymentStore"
    ]
    assert "post" in json.loads(run("openapi", "--json", cwd=app))["paths"]["/v1/payments"]
    tools = json.loads(run("mcp", "tools", "--json", cwd=app))["tools"]
    assert [t["name"] for t in tools] == ["create_payment"]
    run("test", cwd=app)
    run("build", cwd=app)
    profile = yaml.safe_load((app / "dist/app/groot.yaml").read_text())
    assert "plan" not in profile and profile["language"] == language
    assert not (app / "dist/app/.groot/state.json").exists()
    print(language, "reviewed project compiles with actual requirements and declared HTTP + MCP addresses", flush=True)
    stable = inventory(app)
    assert not json.loads(run("plan", "--json"))["files"]
    for before, after, diagnostic in [
        ("method: POST", "method: PUT", "method"),
        ("/v1/payments", "/v2/payments", "path"),
        ("name: create_payment", "name: other_tool", "name"),
        ("requires: [payment-store]", "requires: [other-store]", "dependencies"),
        ("implements: payment-store", "implements: payment-store\n          driver: postgres", "driver"),
    ]:
        new_spec = document.replace(before, after)
        SCHEMA.validate(yaml.safe_load(new_spec))
        intent.write_text(new_spec)
        failure = run("plan", fails=True)
        assert "conflict for" in failure and diagnostic in failure, failure
        assert stable == inventory(app), "conflicting generation modified customer files"
    intent.write_text(document)
    assert stable == inventory(app)
    print(language, "verified idempotence and five independent drift checks", flush=True)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="groot-payments-") as scratch:
        base = Path(scratch)
        cli = base / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            work = base / language
            work.mkdir()
            exercise(cli, work, language)
