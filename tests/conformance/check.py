"""Check real Go and Effect TypeScript projections against the v1 contract."""

import json
import os
import subprocess
from copy import deepcopy
from pathlib import Path
from tempfile import TemporaryDirectory

from jsonschema import Draft202012Validator

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]


def inspect():
    with TemporaryDirectory() as tmp:
        cli = Path(tmp) / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        go = subprocess.check_output(
            [cli, "inspect", "--json"], cwd=HERE / "go", env=dict(os.environ, GOWORK="off")
        )
    ts = subprocess.check_output(
        ["node", "src/cli.ts", "test/fixtures/payments"], cwd=ROOT / "backends/typescript"
    )
    return {"go": json.loads(go), "typescript": json.loads(ts)}


def architecture(document):
    result = deepcopy(document)
    del result["language"]
    for module in result["modules"]:
        for provider in module["providers"]:
            del provider["constructor"], provider["source"]
    return result


def mutate(document, path, value):
    # Paths address a single field or list element. Index len(list) appends.
    result = deepcopy(document)
    target = result
    for key in path[:-1]:
        target = target[key]
    if isinstance(target, list) and path[-1] == len(target):
        target.append(value)
    else:
        target[path[-1]] = value
    return result


def main():
    schema = json.loads((ROOT / "spec/ir/v1/application.schema.json").read_text())
    Draft202012Validator.check_schema(schema)
    validator = Draft202012Validator(schema)
    invalid = json.loads((HERE / "invalid.json").read_text())
    cases = []
    actual = inspect()
    for language, document in actual.items():
        validator.validate(document)
        if document != json.loads((HERE / f"{language}.json").read_text()):
            raise ValueError(f"{language} projection differs from golden:\n{json.dumps(document, indent=2)}")
        cases.append(dict(name=language, valid=True, document=document))
        for kind in ("schema", "semantic"):
            for path, value in invalid[kind]:
                name = f"{language} {kind} {path} = {value!r}"
                bad = mutate(document, path, value)
                if validator.is_valid(bad) != (kind == "semantic"):
                    raise ValueError(f"Unexpected schema result for {name}")
                cases.append(dict(name=name, valid=False, document=bad))
    if architecture(actual["go"]) != architecture(actual["typescript"]):
        raise ValueError("Go and TypeScript export different provider graphs")
    subprocess.run(
        ["go", "run", "./tests/conformance"], cwd=ROOT, check=True,
        input=json.dumps(cases), text=True,
    )
    print(f"IR v1 conformance passed for Go and TypeScript ({len(cases)} cases)")


if __name__ == "__main__":
    main()
