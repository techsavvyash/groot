"""Compare real native configuration loaders, including provenance and redaction."""
from pathlib import Path
from tempfile import TemporaryDirectory
import json
import os
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
AMOUNT = "payments.max_amount"
VAR = "GROOT_PAYMENTS__MAX_AMOUNT"
SECRET = "GROOT_PRIVATE_NEVER_EMIT_31C769"
PROVIDER = "GROOT_PAYMENTS__STORAGE__PROVIDER"
DSN = "GROOT_POSTGRES__DSN"
FILES = {name: f"payments:\n  max_amount: {num}\n" for num, name in
         [(20, "default"), (30, "development"), (40, "local"), (29, "test"), (27, "production")]}


def check(root):
    cases, expected = [], []

    def case(name, value=None, source=None, *, files=None, env=None, external=None,
             key=AMOUNT, sensitive=False, present=True):
        target = root / str(len(cases))
        target.mkdir()
        for file, text in (files or {}).items():
            (target / f"{file}.yaml").write_text(text)
        cases.append(dict(dir=str(target), env=env or {}, external=external, key=key))
        expected.append((name, None if source is None else
                         dict(key=key, source=source, value=value, present=present, sensitive=sensitive)))

    case("defaults", 10, "default")
    case("base", 20, "default.yaml", files={"default": FILES["default"]})
    case("development", 30, "development.yaml", files={"development": FILES["development"]})
    case("local", 40, "local.yaml", files=FILES)
    case("external", 50, "external[1]", files=FILES, external={AMOUNT: "50"})
    case("env", 60, VAR, files=FILES, external={AMOUNT: "50"}, env={VAR: "60"})
    case("empty env", 40, "local.yaml", files=FILES, env={"GROOT_ENV": ""})
    case("test ignores local", 29, "test.yaml", files=FILES, env={"GROOT_ENV": "test"})
    case("production ignores local", 27, "production.yaml", files=FILES, env={"GROOT_ENV": "production"})
    for invalid in ("local", "default", "../other", "Dev"):
        case("invalid empty/reserved path " + invalid, files=FILES, env={"GROOT_ENV": invalid})
    case("decimal plus sign", 17, VAR, env={VAR: "+17"})
    case("exact int64", 9223372036854775807, VAR, env={VAR: "9223372036854775807"})
    case("exact YAML int64", 9223372036854775807, "default.yaml",
         files={"default": "payments.max_amount: 9223372036854775807\n"})
    for val in ("", "0", "-1", "1.5", "1e1", " 23", "9223372036854775808", SECRET):
        case("bad integer " + str(len(cases)), env={VAR: val})
    case("explicit false", False, "default.yaml", files={"default": "payments.enabled: false\n"}, key="payments.enabled")
    case("overridden value", 53, VAR, env={VAR: "53"}, files={"default": 'payments.max_amount: "12"\n'})
    case("alias", 13, "default.yaml", files={"default": "payments.previous_amount: 13\n"})
    case("alias conflict", env={VAR: "35", "GROOT_PAYMENTS__PREVIOUS_AMOUNT": "11"})
    for name, content in {
        "duplicate": "payments.max_amount: 1\npayments.max_amount: 2",
        "dotted duplicate": "payments: {max_amount: 1}\npayments.max_amount: 2",
        "unknown": "payments.missing: 1",
        "alias collision": "payments: {max_amount: 1, previous_amount: 2}",
        "explicit tag": "payments.max_amount: !!int 2",
        "anchor": "payments.max_amount: &only 2",
        "sequence": "payments.max_amount: [1]",
        "quoted integer": 'payments.max_amount: "20"',
        "null": "payments.max_amount: null",
        "second document": "payments.enabled: true\n---\npayments.enabled: false",
        "invalid secret": "postgres.dsn: [" + SECRET + "]",
    }.items():
        case(name, files={"default": content + "\n"})
    case("inactive absent credential", None, "", key="postgres.dsn", sensitive=True, present=False)
    case("active credential missing", env={PROVIDER: "postgres"})
    case("active credential empty", env={PROVIDER: "postgres", DSN: ""})
    case("invalid selection", env={PROVIDER: "unknown", DSN: SECRET})
    case("redacted credential", "[REDACTED]", DSN, key="postgres.dsn", sensitive=True,
         env={PROVIDER: "postgres", DSN: SECRET})

    failures = []
    commands = {"go": ["go", "run", "./tests/config/native"], "typescript": ["node", "tests/config/native/main.mjs"]}
    for lang in sys.argv[1:] or commands:
        run = subprocess.run(commands[lang], cwd=ROOT, input=json.dumps(cases),
                             env={k: v for k, v in os.environ.items() if not k.startswith("GROOT_")},
                             text=True, capture_output=True, timeout=90)
        assert SECRET not in run.stdout + run.stderr, f"{lang} disclosed the canary"
        assert not run.returncode, run.stderr[-850:]
        actual = [json.loads(line) for line in run.stdout.splitlines()]
        assert len(actual) == len(cases)
        before = len(failures)
        for (name, want), row in zip(expected, actual):
            if want is None:
                valid = bool(row.get("error"))
            else:
                valid = ("error" not in row and row.get("source", "") == want["source"]
                         and row.get("key") == want["key"] and row.get("sensitive") is want["sensitive"]
                         and row.get("present") is want["present"]
                         and str(row.get("value")) == str(want["value"]))
            if not valid:
                failures.append(f"{lang}: {name} differs from the expected source, value or validation result")
        print(f"{lang} native configuration passed {len(cases)-len(failures)+before}/{len(cases)} cases", flush=True)
    if failures:
        raise AssertionError("\n".join(failures))


if __name__ == "__main__":
    with TemporaryDirectory(prefix="native settings ") as tmp:
        check(Path(tmp))
