"""Verify the two small files users write against the same IR definitions the compiler reads."""
import json
from pathlib import Path
import sys

from jsonschema import Draft202012Validator
from referencing import Registry, Resource

ROOT = Path(__file__).resolve().parents[2] / "spec"
BASE = ROOT / "ir/v2"
OUTPUT = BASE / "module.schema.json"
IR = json.loads((BASE / "application.schema.json").read_text())


def module_schema():
    # Module declarations may enrich existing native operations. Other facts
    # have their normal IR shape, with provenance assigned by the compiler.
    schema = {
        "$schema": IR["$schema"],
        "$id": IR["$id"].rsplit("/", 1)[0] + "/" + OUTPUT.name,
        "title": "Groot module facts",
        "description": "Supplement native declarations in groot.model.yaml. Regenerate with python3 tests/model/authoring.py --write.",
        "type": "object", "additionalProperties": False, "required": ["version"],
        "properties": {"version": {"const": 2}},
        "$defs": {"declaration": {"type": "object", "not": {"required": ["source"]},
                                  "properties": {"evidence": {"const": "declared"}}}},
    }
    for section in ("types", "operations", "events", "workflows", "storage", "errors", "links", "telemetry"):
        definition = IR["properties"][section]["items"]["$ref"]
        ref = "application.schema.json" + definition
        item = {"allOf": [{"$ref": ref}, {"$ref": "#/$defs/declaration"}]}
        owned = {"items": {"not": {"required": ["source"]}}}
        if section == "types":
            item["allOf"].append({"properties": {"fields": owned}})
        if section in ("operations", "workflows"):
            native = IR["$defs"][definition.split("/")[-1]]
            required = ["id"] if section == "operations" else [key for key in native["required"] if key != "evidence"]
            properties = {key: {"$ref": ref + "/properties/" + key}
                          for key in native["properties"] if key not in ("source", "evidence")}
            if section == "workflows":
                properties["steps"] = {"allOf": [properties["steps"], owned]}
                properties["evidence"] = {"const": "declared"}
            item = {"type": "object", "additionalProperties": False,
                    "required": required, "properties": properties}
        schema["properties"][section] = {"type": "array", "items": item}
    return schema


def main():
    schema = module_schema()
    if sys.argv[1:] == ["--write"]:
        OUTPUT.write_text(json.dumps(schema, indent=2) + "\n")
    assert schema == json.loads(OUTPUT.read_text()), "regenerate module.schema.json after updating IR"
    Draft202012Validator.check_schema(schema)
    registry = Registry().with_resource(IR["$id"], Resource.from_contents(IR))
    module = Draft202012Validator(schema, registry=registry)
    sample = json.loads((ROOT.parent / "tests/model/go.json").read_text())
    model = {k: sample[k] for k in schema["properties"] if k != "version"}
    model["version"] = 2
    module.validate(model)
    for section, child in (("workflows", "steps"), ("types", "fields")):
        parent = next(r for r in model[section] if r.get(child))
        nested = {**parent[child][0], "source": {"file": "fake.go", "line": 7}}
        assert not module.is_valid({"version": 2, section: [{**parent, child: [nested]}]})
    op = {"id": "operation:shipping/quote", "timeoutMs": 800}
    module.validate({"version": 2, "operations": [op]})
    for bad in [{"version": 1}, {"version": 2, "routes": []}, {"version": 2, "providers": []},
                {"version": 2, "operations": [{**op, "source": {"file": "fake.go", "line": 1}}]},
                {"version": 2, "types": [{**sample["types"][0], "evidence": "inferred"}]}]:
        assert not module.is_valid(bad), bad
    schema = json.loads((ROOT / "workspace/v1/workspace.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    workspace = Draft202012Validator(schema)
    workspace.validate({"version": 1, "services": ["shipping", "services/rates", "teams/shared service"]})
    for bad in ([], ["a", "a"], [""], ["../outside"], ["/tmp/project"], ["a/./b"], ["a//b"], ["a/.."], ["a/"]):
        assert not workspace.is_valid({"version": 1, "services": bad}), bad
    print("Module and workspace authoring schemas verified with local references")


if __name__ == "__main__":
    main()
