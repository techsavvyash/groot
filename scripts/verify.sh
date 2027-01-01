#!/usr/bin/env bash
# Run from a developer checkout, or verify the exact public commit in isolation.
set -euo pipefail
cd "$(dirname "$0")/.."
scratch=$(mktemp -d "${TMPDIR:-/tmp}/groot-verify.XXXXXXXX")
trap 'rm -rf "$scratch"' EXIT
source_root=$PWD

case ${1:-} in
  --published)
    revision=${2:-$(git rev-parse HEAD)}
    git clone --quiet https://github.com/techsavvyash/groot.git "$scratch/framework"
    cd "$scratch/framework"
    git checkout --quiet --detach "$revision"
    git merge-base --is-ancestor HEAD origin/main
    echo "Public Groot revision $(git rev-parse HEAD)"
    # Use the cloned script so verification follows the specified revision.
    ./scripts/verify.sh --clean
    if [[ -f tests/delivery/releases.py ]]; then
      python3 tests/delivery/releases.py --published --revision "$(git rev-parse HEAD)"
    fi
    test -z "$(git status --porcelain)"
    exit 0
    ;;
  --clean) npm ci --no-audit --no-fund ;;
  '') ;;
  *) echo "Usage: scripts/verify.sh [--clean | --published [REVISION]]" >&2; exit 2 ;;
esac

unset GROOT_ENV GROOT_CONFIG_DIRECTORY GROOT_ADDR GROOT_MCP_STDIO GROOT_MCP_TRANSPORT GROOT_FRAMEWORK GROOT_HTTP_ENABLED GROOT_MCP_ENABLED
if ! python3 -c 'from jsonschema import Draft202012Validator; import yaml' >/dev/null 2>&1; then
  echo "Install the test dependencies with python3 -m pip install -r tests/requirements.txt in a virtual environment." >&2
  exit 1
fi
npm run build
npm run typecheck
npm test
go vet ./... ./runtimes/go/...
(cd runtimes/go && GOWORK=off go vet ./... && GOWORK=off go test -race -count=1 ./...)
GROOT_ACCEPTANCE=1 go test -count=1 -timeout 40m ./... ./runtimes/go/...
# The test command above always replays fuzz seeds and saved regressions.
if [[ -n ${GROOT_FUZZ_TIME:-} ]]; then
  ./scripts/fuzz-ir.sh "$GROOT_FUZZ_TIME"
  python3 tests/conformance/mutations.py
fi
python3 tests/conformance/check.py
python3 tests/model/contract.py
python3 tests/model/authoring.py
python3 tests/model/shapes.py
python3 tests/model/native.py
python3 tests/model/modules.py
python3 tests/model/query_regressions.py
python3 tests/model/git_baseline.py
python3 tests/architecture/check.py
python3 tests/config/check.py
python3 tests/config/native.py
python3 tests/config/test_regressions.py
python3 tests/planning/check.py
python3 tests/planning/intent.py
python3 tests/planning/bootstrap.py
python3 tests/planning/declarative.py
python3 tests/planning/family.py
python3 tests/generation/check.py
python3 tests/generation/families.py
python3 tests/delivery/check.py
python3 tests/delivery/dev.py
node --test site/release-manifest.test.mjs
python3 tests/delivery/install_binary.py
python3 tests/delivery/install.py
python3 tests/delivery/upgrade.py
node --test tests/storage/typescript/read.test.ts
(cd tests/storage/go && GOWORK=off go vet ./... && GOWORK=off go test -race -count=1 ./...)
go build -o "$scratch/groot" ./cmd/groot
python3 tests/docs/quickstarts.py --cli "$scratch/groot"
if [[ -n ${GROOT_PG_BINDIR:-} || ${GROOT_VERIFY_POSTGRES:-} == 1 ]] || command -v initdb >/dev/null; then
  python3 tests/heimdall/check.py --cli "$scratch/groot" --transport-options --postgres
  python3 tests/storage/recovery.py
  python3 tests/storage/postgres.py -- go test -race -count=1 ./internal/migration
  python3 tests/storage/postgres.py -- npm test --workspace @groot/typescript-storage
  python3 tests/storage/generated.py
  (cd tests/storage/go && GOWORK=off python3 ../postgres.py -- go test -race -count=1 ./...)
  python3 tests/storage/cross.py --language both
  python3 tests/books/parity.py --cli "$scratch/groot" --projects examples --fixed-providers --postgres
else
  echo "PostgreSQL server tools unavailable. Set GROOT_PG_BINDIR or require them with GROOT_VERIFY_POSTGRES=1."
  python3 tests/heimdall/check.py --cli "$scratch/groot" --transport-options
  python3 tests/books/parity.py --cli "$scratch/groot" --projects examples --fixed-providers
fi

for language in go typescript; do
  (
    cd "$scratch"
    cli=$scratch/groot
    "$cli" new "demo-$language" --lang "$language" --framework "$source_root"
    cd "demo-$language"
    test -s groot.yaml
    test -s .groot/state.json
    test ! -f application.yaml
    test -s AGENTS.md
    if [[ $language == typescript ]]; then npm ci --no-audit --no-fund; fi
    "$cli" generate service shipping/quote
    "$cli" generate http shipping/quote
    "$cli" generate mcp shipping/quote
    if [[ $language == go ]]; then "$cli" wire; fi
    "$cli" config sync
    "$cli" config validate --env test
    "$cli" inspect --json
    "$cli" clean
    "$cli" check --json
    "$cli" test
    "$cli" build
  )
done
echo "Groot verification passed in both languages"
