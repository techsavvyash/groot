"""Verify the two small files users write against the same IR definitions the compiler reads."""
import copy
import json
from pathlib import Path
import sys

from jsonschema import Draft202012Validator
from referencing import Registry, Resource

ROOT = Path(__file__).resolve().parents[2] / "spec"
BASE = ROOT / "ir/v2"
OUTPUT = BASE / "module.schema.json"
IR = json.loads((BASE / "application.schema.json").read_text())
COVERAGE = ("events", "links", "storage", "telemetry", "workflows")


def module_schema():
    # Module declarations may enrich existing native operations. Other facts
    # have their normal IR shape, with provenance assigned by the compiler.
    schema = {
        "$schema": IR["$schema"],
        "$id": IR["$id"].rsplit("/", 1)[0] + "/" + OUTPUT.name,
        "title": "Groot module facts",
        "description": "Supplement native declarations in groot.model.yaml. Regenerate with python3 tests/model/authoring.py --write.",
        "type": "object", "additionalProperties": False, "required": ["version"],
        "properties": {
            "version": {"const": 2},
            "covers": {
                "type": "array", "minItems": 1, "uniqueItems": True,
                "items": {"enum": list(COVERAGE)},
            },
        },
        "allOf": [
            {"if": {"required": ["covers"], "properties": {
                "covers": {"contains": {"const": section}}}},
             "then": {"required": [section]}}
            for section in COVERAGE
        ],
        "$defs": {"declaration": {"type": "object", "not": {"required": ["source"]},
                                  "properties": {"evidence": {"const": "declared"}}}},
    }
    scalar = {"type": ["string", "boolean", "integer"]}
    guard_ref = {"$ref": "#/$defs/guard"}
    def guard_variant(kind, properties):
        return {"type": "object", "additionalProperties": False,
                "required": ["kind", *properties],
                "properties": {"kind": {"const": kind}, **properties}}
    variants = [
        guard_variant("literal", {"value": scalar}),
        guard_variant("config", {"key": {"$ref": "application.schema.json#/$defs/key"}}),
        guard_variant("field", {"path": {"type": "string", "pattern": r"^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$"}}),
        guard_variant("list", {"items": {"type": "array", "minItems": 1, "maxItems": 32, "items": guard_ref}}),
    ]
    for arity, names in (
        (1, ["not", "length"]),
        (2, ["eq", "ne", "lt", "lte", "gt", "gte", "add", "sub", "mul", "div", "and", "or", "concat", "startsWith", "contains"]),
        (3, ["if"]),
    ):
        variants.append(guard_variant("op", {"op": {"enum": names}, "args": {
            "type": "array", "minItems": arity, "maxItems": arity, "items": guard_ref}}))
    schema["$defs"]["guard"] = {"oneOf": variants}
    edge = IR["$defs"]["edge"]
    schema["$defs"]["authoredEdge"] = {
        "type": "object", "additionalProperties": False,
        "required": edge["required"],
        "properties": {**{key: {"$ref": "application.schema.json#/$defs/edge/properties/" + key}
                          for key in edge["properties"]}, "guard": guard_ref},
        "allOf": [{"if": {"required": ["guard"]}, "then": {
            "required": ["on"], "properties": {"on": {"const": "condition"}},
            "not": {"required": ["condition"]}}}],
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
                properties["edges"] = {"type": "array", "uniqueItems": True, "items": {"$ref": "#/$defs/authoredEdge"}}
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
    model = {k: sample[k] for k in schema["properties"] if k not in ("version", "covers")}
    model["version"] = 2
    module.validate(model)
    module.validate({"version": 2, "covers": list(COVERAGE), **{section: [] for section in COVERAGE}})
    for section in COVERAGE:
        module.validate({"version": 2, "covers": [section], section: []})
        assert not module.is_valid({"version": 2, "covers": [section]})
        assert not module.is_valid({"version": 2, "covers": [section], section: None})
    for invalid in ([], ["modules"], ["events", "events"], [42], "events"):
        assert not module.is_valid({"version": 2, "covers": invalid, "events": []})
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
    workflow = copy.deepcopy(sample["workflows"][0])
    base = {"from": "step:charge/verify", "to": "step:charge/begin"}
    def validate_edge(edge):
        return module.is_valid({"version": 2, "workflows": [{**workflow, "edges": [edge]}]})
    assert validate_edge({**base, "on": "condition", "condition": "legacy condition"})
    literal = lambda value: {"kind": "literal", "value": value}
    field = {"kind": "field", "path": "invoice.amount"}
    config = {"kind": "config", "key": "payments.max_amount"}
    operation = lambda name, *args: {"kind": "op", "op": name, "args": list(args)}
    expressions = [literal(True), literal(42), literal("ok"), field, config,
                   {"kind": "list", "items": [literal(1), literal(2)]},
                   operation("not", literal(False)), operation("length", literal("abc")),
                   operation("eq", field, config), operation("if", literal(True), literal(1), literal(2))]
    expressions.extend(operation(name, literal(1), literal(2)) for name in
                       ["ne", "lt", "lte", "gt", "gte", "add", "sub", "mul", "div", "and", "or", "concat", "startsWith", "contains"])
    for expression in expressions:
        assert validate_edge({**base, "on": "condition", "guard": expression}), expression
    for edge in [
        {**base, "guard": literal(True)},
        {**base, "on": "success", "guard": literal(True)},
        {**base, "on": "condition", "condition": "old", "guard": literal(True)},
        {**base, "on": "condition", "guard": literal(1.5)},
        {**base, "on": "condition", "guard": {"kind": "field", "path": "invoice..amount"}},
        {**base, "on": "condition", "guard": {"kind": "config", "key": "BAD"}},
        {**base, "on": "condition", "guard": {"kind": "list", "items": []}},
        {**base, "on": "condition", "guard": {"kind": "list", "items": [literal(1)] * 33}},
        {**base, "on": "condition", "guard": operation("eq", literal(1))},
        {**base, "on": "condition", "guard": operation("unknown", literal(1))},
        {**base, "on": "condition", "guard": {**literal(True), "extra": "no"}},
    ]:
        assert not validate_edge(edge), edge
    schema = json.loads((ROOT / "workspace/v1/workspace.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    workspace = Draft202012Validator(schema)
    workspace.validate({"version": 1, "services": ["shipping", "services/rates", "teams/shared service"]})
    for bad in ([], ["a", "a"], [""], ["../outside"], ["/tmp/project"], ["a/./b"], ["a//b"], ["a/.."], ["a/"]):
        assert not workspace.is_valid({"version": 1, "services": bad}), bad
    print("Module and workspace authoring schemas verified with local references")


if __name__ == "__main__":
    main()
