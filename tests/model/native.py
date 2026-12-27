"""Verify native inspection using generated, edited applications as the source of truth."""
import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
SECRET = "GROOT_INSPECTION_PROBE_6E4C"
MODEL = """version: 2
types:
  - id: type:shipping/Weight
    moduleId: module:shipping
    space: domain
    kind: scalar
    representation: int64
    constraints: { min: 1 }
operations:
  - id: operation:shipping/quote
    timeoutMs: 800
    permissions: [shipping.read]
workflows:
  - id: workflow:shipping/quote
    moduleId: module:shipping
    operationId: operation:shipping/quote
    complete: true
    steps:
      - {id: step:quote/start, kind: authorize}
      - {id: step:quote/end, kind: end}
    edges:
      - {from: step:quote/start, to: step:quote/end, on: success}
"""
VALIDATE = Draft202012Validator(json.loads((ROOT / "spec/ir/v2/application.schema.json").read_text()))
GUARD = (HERE / "shipping.guard.yaml").read_text()


def verify_guard(invoke, module, model, go):
    """The same authored guard reads the type of a key without loading its value."""
    if go:
        (module / "config.go").write_text('''package feature

import c "github.com/techsavvyash/groot/runtimes/go/config"

var weightLimit = c.Int64("weight_limit", c.Default(int64(50)), c.Min(1), c.Reloadable())
var token = c.Secret("token")
var Config = c.Group("shipping", weightLimit, token)
''')
    else:
        (module / "config.ts").write_text('''import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("shipping", {
  weightLimit: Config.int64("weight_limit", { default: 50, min: 1, lifecycle: "reloadable" }),
  token: Config.secret("token")
})
''')
    model.write_text(GUARD)
    result = json.loads(invoke("inspect", "--full", "--json"))
    VALIDATE.validate(result)
    workflow = next(w for w in result["workflows"] if w["id"] == "workflow:shipping/dispatch")
    edge = workflow["edges"][0]
    assert edge["condition"] == '(input.weight <= config("shipping.weight_limit"))', edge
    assert "guard" not in edge
    impacted = json.loads(invoke("impact", "config:shipping.weight_limit", "--json"))
    assert workflow["id"] in impacted["dependents"], impacted
    for bad in ("shipping.unknown", "shipping.token"):
        model.write_text(GUARD.replace("shipping.weight_limit", bad))
        invoke("inspect", "--full", "--json", fail=True)
    model.write_text(GUARD.replace("path: weight", "path: missing"))
    invoke("inspect", "--full", "--json", fail=True)
    model.write_text(GUARD)
    assert json.loads(invoke("inspect", "--full", "--json")) == result


def exercise(cli, work, language):
    parent = work / language
    parent.mkdir()
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    app = parent / "shipping"
    subprocess.run([cli, "new", "shipping", "--lang", language], cwd=parent, env=env, check=True)
    go = language == "go"

    def invoke(*args, fail=False):
        result = subprocess.run([cli, *args], cwd=app, env=env, capture_output=True, text=True, timeout=120)
        assert SECRET not in result.stdout + result.stderr, "deployment secret exposed"
        if (result.returncode != 0) != fail:
            raise AssertionError(f"{language} {args} exit={result.returncode} {result.stderr[:900]}")
        return result.stdout

    for kind in ("service", "http", "mcp"):
        invoke("generate", kind, "shipping/quote")
    invoke("wire")
    v1 = json.loads(invoke("inspect", "--json"))
    assert v1["irVersion"] == "1.0"
    assert v1 == json.loads(invoke("inspect", "--ir-version=1.0", "--json"))
    invoke("inspect", "--ir-version", "7.0", fail=True)
    module = app / ("internal/shipping" if go else "src/modules/shipping")
    # A malformed deployment file must never be needed for static analysis.
    (app / "config/default.yaml").write_text("forbidden: [" + SECRET)
    env["GROOT_SERVICE__SECRET"] = SECRET
    model = module / "groot.model.yaml"
    model.write_text(MODEL)
    source = module / ("app/quote.go" if go else "app/quote.ts")
    with source.open("a") as stream:
        stream.write('\nfunc init() { panic("static inspection executed application code") }\n' if go
                     else '\nthrow new Error("static inspection executed application code")\n')
    raw = invoke("inspect", "--ir-version", "2.0", "--json")
    assert str(parent) not in raw
    assert raw == invoke("inspect", "--full", "--json")
    doc = json.loads(raw)
    VALIDATE.validate(doc)
    assert doc["language"] == language and doc["name"] == "shipping"
    assert doc["providers"][0]["portIds"] == ["port:shipping/inbound/Quote"]
    provider = doc["providers"][0]
    constructor = provider["constructor"].rsplit("/", 1)[-1]
    assert json.loads(invoke("inspect", "provider", constructor, "--json")) == provider
    invoke("inspect", "provider", "module:shipping", "--json", fail=True)
    op = next(x for x in doc["operations"] if x["id"] == "operation:shipping/quote")
    assert op["timeoutMs"] == 800 and op["permissions"] == ["shipping.read"]
    assert doc["workflows"][0]["evidence"] == "declared"
    step = doc["workflows"][0]["steps"][0]
    assert step["source"]["file"] == model.relative_to(app).as_posix()
    assert "step:quote/start" in MODEL.splitlines()[step["source"]["line"] - 1]
    duration, span = doc["telemetry"]
    assert duration == {"id": "telemetry:duration", "kind": "histogram", "name": "groot.operation.duration",
                        "evidence": "generated", "unit": "s", "operationIds": [op["id"]],
                        "attributes": ["transport", "operation.id", "outcome", "error.code", "error.type"]}
    assert span == {"id": "telemetry:operation-span", "kind": "span", "name": "groot.operation",
                    "evidence": "generated", "operationIds": [op["id"]],
                    "attributes": duration["attributes"]}
    assert any(t["id"] == "type:shipping/Weight" for t in doc["types"])
    assert json.loads(invoke("inspect", "--json")) == v1
    for invalid in (
        MODEL.replace("operationId: operation:shipping/quote", "operationId: operation:shipping/missing"),
        MODEL.replace("module:shipping", "module:other"),
        MODEL.replace("to: step:quote/end", "to: step:quote/missing"),
        MODEL.replace("timeoutMs: 800", "kind: command\n    source: {file: fake.go, line: 1}"),
        MODEL.replace("kind: authorize", "kind: write, transaction: order"),
        MODEL.replace("kind: authorize", "kind: write, targetId: 'module:shipping'"),
        MODEL.replace("kind: authorize", "kind: authorize, source: {file: fake.go, line: 7}"),
        MODEL + "telemetry:\n  - {id: 'telemetry:custom', name: groot.operation.duration, kind: histogram, unit: ms, attributes: [user_id]}\n",
        MODEL + "providers: []\n",
    ):
        model.write_text(invalid)
        invoke("inspect", "--full", "--json", fail=True)
    model.write_text(MODEL)
    assert len(doc["routes"]) == len(doc["tools"]) == 1, doc["incomplete"]
    route, tool = doc["routes"][0], doc["tools"][0]
    assert route["method"] == "POST"
    assert route["path"] == {"kind": "literal", "value": "/v1/shipping/quote"}
    assert tool["name"] == {"kind": "literal", "value": "shipping_quote"}
    assert route["operationId"] == tool["operationId"] == op["id"]
    # Type identity is local to each implementation. Compare the JSON shape
    # after dereferencing it, independent of Go or TypeScript type names.
    types = {row["id"]: row for row in doc["types"]}

    def shape(target):
        item = types[target]
        assert item["space"] == "wire", (target, item)
        if item["kind"] in ("alias", "reference"):
            return shape(item["baseTypeId"])
        if item["kind"] == "scalar":
            return item["representation"]
        assert item["kind"] == "record", item
        return {f["name"]: (shape(f["typeId"]), f.get("optional", False), f.get("nullable", False))
                for f in item["fields"]}

    for endpoint in (route, tool):
        assert shape(endpoint["inputTypeId"]) == {"value": ("string", False, False)}, endpoint
        assert shape(endpoint["outputTypeId"]) == {"result": ("string", False, False)}, endpoint
    quote = next(p for p in doc["ports"] if p["id"] == "port:shipping/inbound/Quote")
    assert len(quote["methods"]) == 1, quote
    assert quote["methods"][0]["name"].lower() == "execute"
    assert {h["id"] for h in doc["hosts"] if h["enabled"]} == {"host:http", "host:mcp"}
    requirements = {r["id"]: r["consumerId"] for r in doc["requirements"]}
    consumers = {requirements[b["requirementId"]] for b in doc["bindings"]
                 if b["targetId"] == doc["providers"][0]["id"]}
    assert {route["id"], tool["id"]} <= consumers, consumers
    verify_guard(invoke, module, model, go)
    return route["id"], tool["id"], op["id"], op["portIds"]


def main():
    with TemporaryDirectory(prefix="groot-native-") as temp:
        root = Path(temp)
        cli = root / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        go = exercise(cli, root, "go")
        print("Go native IR 2.0 passed", flush=True)
        ts = exercise(cli, root, "typescript")
        assert go == ts, (go, ts)
    print("TypeScript native IR 2.0 and cross-language endpoint identity passed")


if __name__ == "__main__":
    main()
