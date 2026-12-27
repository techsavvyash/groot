"""Cross-check the compiler against schema-invalid edits to both public IRs."""
import argparse
from copy import deepcopy
from decimal import Decimal, DecimalException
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
    # Only the control is assumed semantically valid. JSON Schema cannot
    # check arbitrary graph relationships.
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


def read_control(binary, fixture, label):
    try:
        raw = fixture.read_bytes()
    except OSError:
        raise ValueError(f"{label}: could not read a local snapshot") from None

    try:
        # Locate the validator for a single document before embedding its raw
        # bytes in the helper's JSON batch. Do not forward Python's rendering.
        header = json.loads(raw)
    except (ValueError, RecursionError):
        raise ValueError(f"{label}: expected one well-formed IR JSON document") from None
    version = header.get("irVersion") if isinstance(header, dict) else None
    if version not in ("1.0", "2.0"):
        raise ValueError(f"{label}: expected irVersion 1.0 or 2.0")
    case = json.dumps(dict(version=version, name=label, valid=True)).encode("utf-8")
    result = subprocess.run(
        [binary], cwd=ROOT, input=b"[" + case[:-1] + b',"document":' + raw + b"}]",
        capture_output=True,
    )
    if result.returncode:
        raise ValueError(f"{label}: compiler rejected the original IR JSON document")

    def roundtrippable_float(token):
        value = float(token)
        if Decimal(json.dumps(value, allow_nan=False)) != Decimal(token):
            raise ValueError
        return value

    try:
        model = json.loads(raw, parse_float=roundtrippable_float)
    except (ValueError, OverflowError, DecimalException):
        raise ValueError(f"{label}: JSON number cannot round-trip through the mutation tool") from None
    return version, model["language"], model


def check(seed, snapshots=()):
    rng = Random(seed)
    print(f"IR schema mutations with seed {seed}", flush=True)
    if snapshots:
        fixtures = [(path, f"snapshot {index}") for index, path in enumerate(snapshots, 1)]
    else:
        fixtures = [
            (ROOT / "tests" / folder / f"{language}.json", f"IR {version} {language} fixture")
            for version, folder in [("1.0", "conformance"), ("2.0", "model")]
            for language in ["go", "typescript"]
        ]
    validators = {}
    with TemporaryDirectory(prefix="groot-conformance-") as directory:
        binary = Path(directory) / "validate"
        subprocess.run(["go", "build", "-o", binary, "./tests/conformance"], cwd=ROOT, check=True)
        for fixture, label in fixtures:
            version, language, model = read_control(binary, fixture, label)
            if version not in validators:
                schema = ROOT / "spec/ir" / f"v{version[0]}" / "application.schema.json"
                validators[version] = Draft202012Validator(json.loads(schema.read_text()))
            validator = validators[version]
            if not validator.is_valid(model):
                raise ValueError(f"{label}: control did not satisfy the public IR schema")
            count, batch = 0, []
            for case in cases(rng, version, language, model, validator):
                if not case["valid"]:
                    count += 1
                batch.append(case)
                if len(batch) == 64:
                    cross_check(binary, batch)
                    batch.clear()
            if batch:
                cross_check(binary, batch)
            if not count:
                raise ValueError(f"{label}: no invalid edits generated")
            print(f"IR {version} {language} accepted control, rejected {count} invalid edits", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--seed", type=int, default=247590)
    parser.add_argument(
        "--snapshot", type=Path, action="append",
        help="read a local IR 1.0 or 2.0 JSON snapshot instead of the defaults (repeatable)",
    )
    args = parser.parse_args()
    try:
        check(args.seed, args.snapshot)
    except ValueError as error:
        parser.exit(1, f"{error}\n")
