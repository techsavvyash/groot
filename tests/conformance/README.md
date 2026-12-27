# Public IR conformance

## Provider IR 1.0

From the root, install the workspace dependencies with `npm ci`. Use the repository’s Go and Node versions and Python 3.9+ with `jsonschema>=4.18,<5` installed.

```sh
python3 tests/conformance/check.py
```

The harness builds the Go CLI in a temporary directory and runs it against
[the standalone Go module](go/internal/payments/module.go). It runs the TypeScript
inspector against [the payments project](../../backends/typescript/test/fixtures/payments).
Each JSON document must match its language’s golden and the public schema.
The two graphs must also match after removing language, native constructors and
source locations. Both declarations expose two ports on one provider.

Each entry in [invalid.json](invalid.json) is a pair of a JSON path and a value.
The harness applies each change separately to both real documents. A list index
equal to its length appends an element. Cases under `schema` must fail JSON Schema.
Cases under `semantic` must pass JSON Schema and fail graph validation.
The Go helper checks strict decoding and graph validation for every document.

## Application IR 2.0 and schema mutations

Run `python3 tests/model/contract.py` to check the application fixtures against
both the public 2.0 schema and the compiler. Run `python3 tests/conformance/mutations.py`
to edit each location in both versions of the Go and TypeScript examples.
Use `--seed 1234` to choose a different repeatable sequence.

The mutation test requires acceptance of each unmodified control. Every edited
document rejected by the independent Python schema validator must also fail in
the Go compiler. A schema-valid mutation can still violate graph invariants,
so those cases belong to the semantic tests and Go fuzz targets.

To sweep your own project, capture local JSON snapshots from the service directory.

```sh
snapshots=$(mktemp -d)
groot inspect --ir-version 1.0 --json > "$snapshots/provider.json"
groot inspect --ir-version 2.0 --json > "$snapshots/application.json"
```

In the same shell, switch to the framework repository root and run the sweep.

```sh
python3 tests/conformance/mutations.py --seed 1234 \
  --snapshot "$snapshots/provider.json" \
  --snapshot "$snapshots/application.json"
```

Each `--snapshot` adds a local file in argument order. Supplying any snapshots
replaces the four default examples. The script selects the schema using each
file's `irVersion`. It sends the original bytes to the compiler before
generating edits. Duplicate keys, malformed JSON and numbers that would change
value during Python's JSON round trip cause the sweep to fail.
