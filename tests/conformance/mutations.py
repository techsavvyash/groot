"""Cross-check the compiler against schema-invalid edits to both public IRs."""
import argparse
from copy import deepcopy
import json
from pathlib import Path
from random import Random
import subprocess
from tempfile import TemporaryDirectory

from jsonschema import Draft202012Validator


ROOT = Path(__file__).resolve().parents[2]


def locations(value, path=()):
    if isinstance(value, dict):
        children = value.items()
    elif isinstance(value, list):
        children = enumerate(value)
    else:
        return
    for key, item in children:
        yield path + (key,), item
        yield from locations(item, path + (key,))


def replacements(rng, original):
    choices = ["", ".", "..", "name\n", [], {}, 0, -1, True, False, 1.25, "1",
               "9007199254740993", "é", "module:unknown", "../outside", ["one", "one"]]
    if isinstance(original, str):
        choices.extend([original + "\x00x", original + "\n", original.upper(),
                        " " + original, original + "//post"])
    if isinstance(original, list) and original:
        choices.extend([original + [original[0]], [None], list(reversed(original))])
    if isinstance(original, dict):
        choices.extend([{**original, "_unknown": True}, {}])
    return [None, *rng.sample(choices, 5)]


def cases(rng, version, language, model, validator):
    # A valid control prevents a broken reader which rejects everything from
    # passing the negative tests. Only the original fixture is assumed valid
    # semantically: JSON Schema cannot check arbitrary graph relationships.
    validator.validate(model)
    yield dict(version=version, name=f"{language} control", valid=True, document=model)
    for path, original in locations(model):
        for index, value in enumerate(replacements(rng, original)):
            edited = deepcopy(model)
            target = edited
            for part in path[:-1]:
                target = target[part]
            target[path[-1]] = value
            if not validator.is_valid(edited):
                name = f"IR {version} {language} {path} mutation {index}"
                yield dict(version=version, name=name, valid=False, document=edited)


def cross_check(binary, batch):
    subprocess.run([binary], cwd=ROOT, input=json.dumps(batch), text=True, check=True)


def check(seed):
    rng = Random(seed)
    print(f"IR schema mutations with seed {seed}", flush=True)
    with TemporaryDirectory(prefix="groot-conformance-") as directory:
        binary = Path(directory) / "validate"
        subprocess.run(["go", "build", "-o", binary, "./tests/conformance"], cwd=ROOT, check=True)
        for version, folder in [("1.0", "conformance"), ("2.0", "model")]:
            schema = ROOT / "spec/ir" / f"v{version[0]}" / "application.schema.json"
            validator = Draft202012Validator(json.loads(schema.read_text()))
            for language in ["go", "typescript"]:
                fixture = ROOT / "tests" / folder / f"{language}.json"
                count, batch = 0, []
                for case in cases(rng, version, language, json.loads(fixture.read_text()), validator):
                    if not case["valid"]:
                        count += 1
                    batch.append(case)
                    if len(batch) == 64:
                        cross_check(binary, batch)
                        batch.clear()
                if batch:
                    cross_check(binary, batch)
                if not count:
                    raise ValueError(f"No invalid edits generated for {fixture}")
                print(f"IR {version} {language} accepted control, rejected {count} invalid edits", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seed", type=int, default=247590)
    check(parser.parse_args().seed)
