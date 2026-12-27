"""Public IR 2.0 conformance. Native extraction and graph semantics have separate tests."""
from copy import deepcopy
import json
from pathlib import Path
import subprocess

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def load(name):
    return json.loads((ROOT / name).read_text())


def portable(document):
    normalized = deepcopy(document)
    del normalized["language"]
    for item in normalized["providers"]:
        del item["constructor"]
    for section in ("modules", "families", "providers", "requirements"):
        for item in normalized[section]:
            del item["source"]
    return normalized


def check():
    spec = load("spec/ir/v2/application.schema.json")
    Draft202012Validator.check_schema(spec)
    validator = Draft202012Validator(spec)
    for name, shape in load("spec/config/v1/definitions.schema.json")["$defs"].items():
        assert spec["$defs"][name] == shape, "config schema diverged"
    go = load("tests/model/go.json")
    ts = load("tests/model/typescript.json")
    assert portable(go) == portable(ts)
    paths = [
        (["irVersion"], "1.0"),
        (["language"], "javascript"),
        (["modules", 0, "source", "file"], "/home/user/payments"),
        (["modules", 0, "source", "file"], "a/../b.go"),
        (["modules", 0, "source", "file"], "a/./b.go"),
        (["modules", 0, "source", "file"], "a\\b.go"),
        (["providers", 0, "scope"], "request"),
        (["providers", 0, "secret"], "unexpected"),
        (["requirements", 0, "portId"], "operation:checkout/refund"),
        (["bindings", 0, "targetId"], "port:payments/inbound/Charger"),
        (["families", 0, "candidates"], []),
        (["configuration", 4, "default"], "do-not-include"),
        (["configuration", 3, "lifecycle"], "reloadable"),
        (["types", 0, "space"], "unknown"),
        (["types", 1, "fields", 0, "optional"], "yes"),
        (["routes", 0, "path", "kind"], "compute"),
        (["routes", 0, "path", "parts", 0, "value"], "resolved"),
        (["tools", 0, "name"], "untyped"),
        (["errors", 0, "code"], "no namespace"),
        (["storage", 0, "implementations", 1, "indexes", 0, "fields"], []),
        (["workflows", 0, "steps", 5, "retry", "attempts"], 0),
        (["links", 0, "timeoutMs"], -2),
        (["telemetry", 0, "traceId"], "unbounded"),
        (["telemetry", 0, "attributes"], ["code", "code"]),
        (["telemetry", 0, "attributes", 1], "customer_id"),
        (["telemetry", 0, "attributes", 3], "authorization"),
        (["telemetry", 0, "kind"], "gauge"),
        (["telemetry", 0, "unit"], "ms"),
        (["incomplete"], ["ports", "ports"]),
        (["diagnostics"], [{"message": "missing severity and rule"}]),
    ]
    span_mutations = (
        ("id", "telemetry:other"), ("name", "custom.span"), ("kind", "counter"), ("unit", "s"),
        ("attributes", ["transport", "operation.id", "outcome", "error.code", "customer_id"]),
    )
    cases = []

    def expect(doc, valid, label):
        if valid:
            validator.validate(doc)
        else:
            assert not validator.is_valid(doc), f"schema accepted {label}"
        cases.append(dict(version="2.0", name=label, valid=valid, document=doc))

    for sample in (go, ts):
        language = sample["language"]
        expect(sample, True, language)
        instrumented = deepcopy(sample)
        span = {"id": "telemetry:operation-span", "name": "groot.operation", "kind": "span",
                "attributes": sample["telemetry"][0]["attributes"],
                "operationIds": [sample["operations"][0]["id"]]}
        instrumented["telemetry"].append(span)
        instrumented["telemetry"].append({"id": "telemetry:custom", "name": "checkout.process",
                                           "kind": "span", "attributes": ["queue"]})
        expect(instrumented, True, f"{language} instrumented")
        for field, value in span_mutations:
            invalid = deepcopy(instrumented)
            invalid["telemetry"][-2][field] = value
            expect(invalid, False, f"{language} span {field} = {value}")
        for path, value in paths:
            mutated = deepcopy(sample)
            target = mutated
            for key in path[:-1]:
                target = target[key]
            target[path[-1]] = value
            expect(mutated, False, f"{language} {path} = {value}")
        for key in list(sample):
            missing = deepcopy(sample)
            del missing[key]
            expect(missing, False, f"{language} missing section {key}")
        expect({**sample, "unknown": 1}, False, f"{language} unknown section")
    subprocess.run(
        ["go", "run", "./tests/conformance"], cwd=ROOT, check=True,
        input=json.dumps(cases), text=True,
    )
    print(f"IR 2.0 public schema and compiler passed for both languages ({len(cases)} cases)")


if __name__ == "__main__":
    check()
