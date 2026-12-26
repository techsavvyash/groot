"""Exercise a shared graph of native, declared and opaque types across both targets."""
from copy import deepcopy
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from jsonschema import Draft202012Validator

ROOT = Path(__file__).resolve().parents[2]
SCHEMA = Draft202012Validator(json.loads((ROOT / "spec/ir/v2/application.schema.json").read_text()))
PREFIX = "type:shipping/"
INT64_MAX = 9223372036854775807


def record(name, kind, /, space="domain", **data):
    return {"id": PREFIX + name, "moduleId": "module:shipping", "kind": kind, "space": space, **data}


def field(name, target, optional=False, nullable=False):
    return {"name": name, "typeId": PREFIX + target, "optional": optional, "nullable": nullable}


def shapes():
    key = PREFIX + "RequestId"
    amount = PREFIX + "Amount"
    result = PREFIX + "Decision"
    variants = [PREFIX + "Quoted", PREFIX + "Refused"]
    return [
        record("Amount", "scalar", representation="int64", constraints={"min": 0, "max": INT64_MAX}),
        record("Decimal", "scalar", "wire", representation="string", format="decimal",
               constraints={"pattern": "^[0-9]+$"}),
        record("Column", "scalar", "storage", representation="BIGINT"),
        record("RequestId", "opaque", representation="string", format="uuid"),
        record("Currency", "enum", values=["INR", "USD"]),
        record("Price", "alias", baseTypeId=amount),
        record("Prices", "list", elementTypeId=amount),
        record("Ids", "set", elementTypeId=key),
        record("Index", "map", keyTypeId=key, elementTypeId=amount),
        record("Range", "tuple", memberTypeIds=[amount, amount]),
        record("Missing", "literal", values=[None]),
        record("Success", "literal", values=["quoted"]),
        record("Failure", "literal", values=["refused"]),
        record("Quoted", "record", fields=[field("kind", "Success"), field("amount", "Price")]),
        record("Refused", "record", fields=[field("kind", "Failure"), field("detail", "RequestId", True, True)]),
        record("Outcome", "union", memberTypeIds=variants),
        record("Decision", "discriminatedUnion", discriminator="kind", memberTypeIds=variants),
        record("Metadata", "record", fields=[field("id", "RequestId")]),
        record("Receipt", "intersection", memberTypeIds=[PREFIX + "Metadata", PREFIX + "Quoted"]),
        record("Parent", "reference", baseTypeId=PREFIX + "Receipt", nullable=True),
        record("T", "parameter", name="T"),
        record("Batch", "generic", name="Batch", argumentTypeIds=[PREFIX + "T"]),
        record("BatchOfDecisions", "instance", baseTypeId=PREFIX + "Batch", argumentTypeIds=[result]),
        record("DecisionStream", "stream", elementTypeId=result),
        record("Resolution", "result", successTypeId=variants[0], errorTypeId=variants[1]),
        record("Extension", "unknown", reason="plugin-defined value"),
    ]


def exercise(cli, parent, lang):
    directory = parent / ("shape-" + lang)
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    subprocess.run([cli, "new", directory.name, "--lang", lang], cwd=parent, env=env, check=True)
    subprocess.run([cli, "generate", "service", "shipping/quote"], cwd=directory, env=env, check=True)
    path = directory / ("internal" if lang == "go" else "src/modules") / "shipping/groot.model.yaml"

    def inspect(records, fail=False):
        path.write_text(json.dumps({"version": 2, "types": records}, indent=2))
        result = subprocess.run([cli, "inspect", "--full", "--json"], cwd=directory, env=env,
                                capture_output=True, text=True, timeout=90)
        if fail != (result.returncode != 0):
            raise AssertionError(f"{lang}: {result.stderr[:380]} expected failure = {fail}, tail = {records[-1]}")
        if not fail:
            value = json.loads(result.stdout)
            SCHEMA.validate(value)
            return value

    expected = shapes()
    doc = inspect(expected)
    actual = {entry["id"]: entry for entry in doc["types"] if entry.get("evidence") == "declared"}
    for shape in expected:
        found = deepcopy(actual[shape["id"]])
        del found["evidence"]
        assert found.pop("source")["file"].endswith("/shipping/groot.model.yaml")
        for nested in found.get("fields", []):
            location = nested.pop("source")
            assert location["file"] == path.relative_to(directory).as_posix()
            assert path.read_text().splitlines()[location["line"] - 1].strip() == "{"
        assert found == shape, (found, shape)
    for invalid in [
        record("Forged", "record", fields=[{**field("x", "Price"), "source": {"file": "fake.go", "line": 1}}]),
        record("MissingBase", "alias", baseTypeId=PREFIX + "Oops"),
        record("BrokenStream", "stream"),
        record("Duplicate", "record", fields=[field("x", "Price"), field("x", "Amount")]),
        record("BadResult", "result", successTypeId=PREFIX + "Price", errorTypeId=PREFIX + "Oops"),
        record("BadBound", "scalar", constraints={"min": 9007199254740993, "max": 9007199254740992}),
        record("DecimalBound", "scalar", constraints={"min": "0.1000000000000000001", "max": "0.1"}),
        record("Overlapping", "union", memberTypeIds=[PREFIX + "Amount", PREFIX + "Amount"]),
    ]:
        inspect([*expected, invalid], fail=True)
    print(lang, "validated", len(expected), "declared type records and refused invalid shapes", flush=True)


def main():
    with TemporaryDirectory(prefix="groot-shapes-") as tmp:
        parent = Path(tmp)
        cli = parent / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for lang in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, parent, lang)


if __name__ == "__main__":
    main()
