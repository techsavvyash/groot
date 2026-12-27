"""Run the documented split-module, provider-family blueprint under both compilers."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

import yaml
from jsonschema import Draft202012Validator

ROOT = Path(__file__).resolve().parents[2]
EXAMPLE = Path(__file__).with_name("repository.yaml").read_text()
SELECTOR = "GROOT_PAYMENTS__REPOSITORY__PROVIDER"
SECRET = "GROOT_PAYMENTS__POSTGRES__DSN"


def exercise(cli, work, language):
    spec = EXAMPLE.replace("language: go", "language: " + language)
    schema = json.loads((ROOT / "spec/application/v1/application.schema.json").read_text())
    Draft202012Validator(schema).validate(yaml.safe_load(spec))
    (work / "application.yaml").write_text(spec)
    app = work / "payments"
    env = {key: value for key, value in os.environ.items() if not key.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    marker = "do-not-display-dsn"

    def invoke(*args, cwd=app, fail=False, **deployment):
        result = subprocess.run([cli, *args], cwd=cwd, env={**env, **deployment}, capture_output=True,
                                text=True, timeout=360)
        assert marker not in result.stdout + result.stderr
        assert fail == (result.returncode != 0), (language, args, result.stderr[-1800:], result.stdout[-500:])
        return result.stdout

    plan = json.loads(invoke("plan", "--json", cwd=work))
    assert plan["createsProject"] and not app.exists()
    print(language, "reviewed both candidates and a second inbound binding", flush=True)
    assert json.loads(invoke("apply", "--expect", plan["id"], "--json", cwd=work)) == plan
    assert not json.loads(invoke("plan", "--json", cwd=work))["files"]
    view = json.loads(invoke("inspect", "--full"))
    family, = view["families"]
    assert family["selectorKey"] == "payments.repository.provider"
    assert set(family["portIds"]) == {"port:payments/outbound/PaymentStore", "port:payments/outbound/RefundStore"}
    provider, = [row for row in view["providers"] if "port:payments/inbound/Quote" in row["portIds"]]
    assert "port:payments/inbound/Preview" in provider["portIds"]
    assert set(family["portIds"]) == {r["portId"] for r in view["requirements"] if r["consumerId"] == provider["id"]}
    assert json.loads(invoke("inspect", "providers", "--env", "test", "--json"))["families"][0]["candidate"] == "memory"
    invoke("config", "validate", "--env", "test", fail=True, **{SELECTOR: "postgres"})
    deployed = {SELECTOR: "postgres", SECRET: "postgres://example.invalid/" + marker}
    selected = json.loads(invoke("inspect", "providers", "--env", "test", "--json", **deployed))
    assert selected["families"][0]["candidate"] == "postgres"
    operation = json.loads(invoke("openapi", "--json", **deployed))["paths"]["/v1/estimate"]["get"]
    assert any(p["name"] == "value" and p["in"] == "query" for p in operation["parameters"])
    assert json.loads(invoke("mcp", "tools", "--json", **deployed))["tools"][0]["name"] == "compare_quotes"
    invoke("test")
    invoke("build")
    print(language, "shared ports, split declarations, PostgreSQL selection and static contracts passed", flush=True)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="groot-planned-family-") as scratch:
        base = Path(scratch)
        cli = base / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            work = base / language
            work.mkdir()
            exercise(cli, work, language)
