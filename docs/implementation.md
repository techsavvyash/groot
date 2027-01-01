---
title: "Verification"
---

# What is ready to use?

You can [install Groot](quickstart.md) and [create a complete service from one reviewed declaration](planning.md) in Go or Effect TypeScript. Each starter runs locally. Add the application's own business rules, verify its consistency guarantees and configure access before exposing it beyond local development.

Each checked item describes a tested scenario. Earlier revisions show the progression from a checkout-only prototype to the installable toolkit. Use the verification commands below against the revision you intend to adopt.

## Workstreams

- [Typed configuration and selection](https://github.com/techsavvyash/groot/issues/5)
- [Modules, transport profiles and architecture](https://github.com/techsavvyash/groot/issues/6)
- [Contracts, errors and observability](https://github.com/techsavvyash/groot/issues/7)
- [Architecture analysis and compatibility](https://github.com/techsavvyash/groot/issues/8)
- [Planning, generation and delivery](https://github.com/techsavvyash/groot/issues/9)
- [Storage, reliability and recovery](https://github.com/techsavvyash/groot/issues/10)
- [Books developer experience and language parity](https://github.com/techsavvyash/groot/issues/11)
- [IR stability and fuzz testing](https://github.com/techsavvyash/groot/issues/12)
- [Heimdall authentication and authorization](https://github.com/techsavvyash/groot/issues/13) and [scoped Effect integration](https://github.com/techsavvyash/groot/issues/14)
- [Standalone CLI, Go install and binary distribution](https://github.com/techsavvyash/groot/issues/15)
- [Upgrade the running Groot CLI](https://github.com/techsavvyash/groot/issues/16)
- [Public operations, browser sessions and workspace access](https://github.com/techsavvyash/groot/issues/19)
- [Hosted MCP authorization](https://github.com/techsavvyash/groot/issues/20)
- [Error details, status codes and field validation](https://github.com/techsavvyash/groot/issues/21)
- [Host middleware and CORS](https://github.com/techsavvyash/groot/issues/22)
- [Per-route body and timeout limits](https://github.com/techsavvyash/groot/issues/23)
- [Scheduled outbox delivery](https://github.com/techsavvyash/groot/issues/24)

## Verify a standalone release

The [two install methods](quickstart.md#install-groot) distribute the same toolkit. The binary contains a source archive so that the Go runtime and Books starter survive Go's exclusion of nested modules. `groot version --json` reports the CLI tag and a separate SHA-256 digest of that archive. The CLI verifies cached starter and runtime sources against the embedded files before reuse. It records the first TypeScript build's output hashes in a local manifest.

From a checkout, download each CLI into its own temporary directory and run the [standalone test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/standalone.py). It compares release metadata, checks the offline catalog, exercises a failed setup and builds detached Books services. It blocks Node.js during the Go run and Go during the TypeScript run.

```sh
work=$(mktemp -d)
GOBIN="$work/go" go install github.com/techsavvyash/groot/cmd/groot@latest
curl -fsSL https://groot.techsavvyash.dev/install.sh | GROOT_INSTALL_DIR="$work/bin" sh
python3 tests/delivery/standalone.py --cli "$work/bin/groot" --peer "$work/go/groot"
```

For a specific source revision, contributors can still run `./scripts/install.sh --prefix "$HOME/.local" --revision HEAD` from a checkout with Git, Go, Node.js, npm and tar. That installer keeps `bin/groot` and its matching `lib/groot` tree together under the prefix.

### Verify CLI upgrades

The [upgrade command](quickstart.md#upgrade-the-cli) reads a small [release manifest](https://groot.techsavvyash.dev/cli/latest.json) generated from the curl installer's stable tag and four SHA-256 checksums. The CLI constructs the GitHub release URL for its own platform. It verifies the downloaded file, checks the version in a separate process, rechecks the original file and publishes the replacement with a rename in the installation directory. The installers share a lock. Comparing CLI version tags allows an upgrade even when two releases bundle the same toolkit.

Run the offline tests with `go test -race ./internal/upgrade`, `node --test site/release-manifest.test.mjs` and `python3 tests/delivery/install_binary.py`. After publishing, test the live channel with an older upgrade-capable CLI. Use the previous stable release as the source for each new test.

```sh
GOBIN="$work/previous" go install github.com/techsavvyash/groot/cmd/groot@v0.4.0
python3 tests/delivery/cli_upgrade.py --cli "$work/previous/groot" --release "$work/bin/groot"
```

The [live upgrade test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/cli_upgrade.py) works on a disposable copy. It checks both preview flags and then upgrades through a symlink with a different executable on PATH. It compares the result with the published binary, verifies a second upgrade leaves it in place and checks that the service and other installation are unchanged.

## Which design applies?

The [compiler](compiler.md), [providers](providers.md), [configuration](configuration.md), [IR 1.0](ir-v1.md) and [IR 2.0](ir-v2.md) chapters take precedence over earlier sketches. The application owns business rules, narrow ports and consistency guarantees. Inbound adapters drive application operations. Outbound adapters implement storage or external capabilities. Native source defines the architecture. A generated file or project settings file cannot override a handwritten decision silently.

- Use a Go CLI and shared compiler, native analysis per language, GoForj Wire for Go and typed Effect Layers for TypeScript. Keep Go constructors and Effect acquisitions independently testable. Pure TypeScript calculations may stay synchronous.
- Keep HTTP and MCP registrations independent. Grouped controllers and standalone callbacks can coexist. Use Huma on ServeMux and the official Go MCP SDK in Go, native Effect hosts in TypeScript. Chi and Fiber were router experiments. The earlier [Shipping API](developer-api.md), a reflection container, a custom DI engine and a maintained Wire fork are alternatives explored.
- Keep application scope as the default. Named injection, collections, request or session scope, transient ownership, request-time routing and live provider switching are proposals. Provider families use an explicit startup selector or a fixed `groot build --provider` choice. A declared Go application uses one Wire injector across transport and provider choices. Legacy hand-written Wire sets retain separate named transport entry points. The TypeScript backend negotiates protocol version 1 with the Go CLI.
- Use service-specific storage contracts. Every database replacement must meet the service’s actual guarantees. A generic repository, every database driver and a production Books product are outside the framework acceptance criteria.

## Reproduce the checks

Use Go 1.25+, Node.js 24+, npm, Git and Python 3.9+ on Linux or macOS for the full suite. The CLI and services without the TypeScript Heimdall SDK support Node.js 22.19+. For database verification, put the PostgreSQL server tools on PATH or point `GROOT_PG_BINDIR` to their binary directory. The tests use disposable clusters with private sockets. Run them as an ordinary user.

```sh
python3 -m venv /tmp/groot-test-env
. /tmp/groot-test-env/bin/activate
python3 -m pip install -r tests/requirements.txt
GROOT_VERIFY_POSTGRES=1 ./scripts/verify.sh --published "$(git rev-parse HEAD)"
```

The published check fetches a fresh GitHub clone, verifies the selected revision is on `main`, runs the native and integration suites and installs two revisions to test runtime upgrades and rollback. Use `./scripts/verify.sh --clean` to check a local working copy. A local run can skip database tests if server binaries are missing. Setting `GROOT_VERIFY_POSTGRES=1` makes missing server tools an error.

### Verify the tutorials

With Groot on your PATH, run this from the repository root to test the [Go](quickstart-go.md) and [TypeScript](quickstart-typescript.md) quickstarts. It creates temporary projects and runs the instructions from the published Markdown. It leaves your installed binary untouched.

```sh
python3 tests/docs/quickstarts.py --cli "$(command -v groot)"
```

## Check a protected service

[Connect Heimdall](heimdall.md) and run the [paired Books test](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) against a matching installed toolkit.

```sh
python3 tests/heimdall/check.py --cli "$(command -v groot)" --installed --transport-options
```

Add `--postgres` to check that denied callers cannot observe a catalog outage through HTTP or MCP. The test uses a disposable database and verifies that existing authorized sessions recover. This check runs automatically when PostgreSQL verification is enabled.

The `--transport-options` pass checks host middleware and CORS with a real `OPTIONS` request, browser credentials, a `401` challenge, a `413` rejection and a `429` while the only admission slot is occupied. The same run checks mixed public and protected access, two workspaces, MCP discovery and delegated grants. The packaged apps use the official Heimdall fixtures and the built-in [token introspection](heimdall.md#use-token-introspection) client against a local HTTPS server. The test checks active, expired, unlinked and revoked grants, the audience and client ID, and an unavailable provider. A real integration needs an authorization server and a product-specific account link.

The baseline maps five canonical operations to four product permissions. It checks that missing entries stop a build, an unauthorized dependency hides a tool, and provider outages surface as errors. It starts detached applications using the [Go](https://github.com/techsavvyash/groot/tree/main/runtimes/go/access/heimdall) and [Effect](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/heimdall-effect.test.ts) adapters with the official SDK fixtures. In TypeScript it verifies that the SDK and application share one Effect installation and that a host releases its client on both shutdown and failed startup. The release suite also exercises session ownership, rotating stdio credentials and cancellation.

## Run IR fuzzing

From the framework checkout, run a short campaign across all IR targets, or isolate an individual property. The budget applies to **each** target. The default is 30 seconds and two workers per target. Use a count ending in `x` to bound executions.

```sh
./scripts/fuzz-ir.sh 5s
./scripts/fuzz-ir.sh 10000x FuzzProjectDocument
./scripts/fuzz-ir.sh 10000x FuzzGeneratorState
./scripts/fuzz-ir.sh 10000x FuzzFaultDetails
./scripts/fuzz-ir.sh 10000x FuzzRequestCompatibility
./scripts/fuzz-ir.sh 10000x FuzzLinkAcceptancePermutations
GROOT_FUZZ_WORKERS=1 ./scripts/fuzz-ir.sh 2m FuzzValidateFixture
node --test backends/typescript/test/ir-mutations.test.ts
GROOT_TS_FUZZ_SEED=31337 GROOT_TS_FUZZ_CASES=1024 node --test backends/typescript/test/ir-mutations.test.ts
python3 tests/conformance/mutations.py --seed 247590
```

The Effect test generates 64 cases by default. Each case projects the same schema through HTTP and MCP in both declaration orders. The test name includes the seed and count. Set a decimal seed from 1 to 4294967295 and a count from 1 to 1024 to explore another repeatable set.

The [schema mutation test](https://github.com/techsavvyash/groot/blob/main/tests/conformance/mutations.py) edits each location in the public examples. It verifies that the compiler accepts the original fixtures and rejects each edit that Python's independent JSON Schema validator rejects. To test your own snapshots, repeat `--snapshot PATH` for each file. Use the same seed and file order to reproduce a run.

For example, run the following from the framework checkout after installing Groot and the [Books](books-preview.md) dependencies. The files stay local.

```sh
snapshots=$(mktemp -d)
for project in books-go books-ts; do
  (cd "examples/$project" && groot inspect --ir-version 1.0 --json) > "$snapshots/$project-v1.json"
  (cd "examples/$project" && groot inspect --ir-version 2.0 --json) > "$snapshots/$project-v2.json"
done
python3 tests/conformance/mutations.py --seed 20261227 \
  --snapshot "$snapshots/books-go-v1.json" --snapshot "$snapshots/books-ts-v1.json" \
  --snapshot "$snapshots/books-go-v2.json" --snapshot "$snapshots/books-ts-v2.json"
```

The [runner](https://github.com/techsavvyash/groot/blob/main/scripts/fuzz-ir.sh) discovers Go fuzz targets in the IR, project, model, query, CLI and Go projection packages. Go spends time shrinking inputs that reach new code, even when the check passes. The runner gives each reduction two seconds so short campaigns can keep exploring. Set `GROOT_FUZZ_MINIMIZE=60s` to allow more time for shrinking.

Each run stops on failure. Go prints the reproducer command and normally saves a minimized input under the affected package's `testdata/fuzz` directory. Preserve a failing input or turn it into a small regression test before fixing the implementation. Run the reproducer, the full package tests and the affected fuzz target again.

| Boundary | What the tests check |
| --- | --- |
| JSON, YAML and exact numbers | Reject ambiguous keys, malformed Unicode and appended documents. Mutate entire module declarations and check that enrichment preserves native ownership. Compare decimal bounds with an independent rational calculation. An accepted number must survive serialization without changing value. |
| Provider and application snapshots | Mutate published Go and Effect examples. Require deterministic validation, stable repeated builds and unchanged inputs. Compare the public schema with compiler acceptance for both versions. |
| Project files | Round-trip version 1 and 2 project documents, preserve the generation plan and check that rewriting `.groot/state.json` keeps its ownership hashes and produces stable bytes. |
| Declaration order | Shuffle accepted values, configuration aliases, permissions, storage guarantees and other sets independently. Removing an accepted value or a storage guarantee must still trigger the breaking-change gate. Separate tests check that changing middleware, composite key or index column order remains visible. |
| Native compiler responses | Reject conflicting project headers, configuration and null inventories. Compare the TypeScript startup check against full validation so malformed diagnostics cannot hide errors. Check project identity before caching plans, reloading a service or comparing staged Git source. |
| Native type extraction | Project recursive Go types and mutate paired Effect HTTP and MCP schemas. Check symbol identities, references and numeric constraints across declaration orderings. |
| Workflows and graphs | Check transaction state on every generated path. Compare reverse impact against an independent transitive closure. |
| Public errors | [FuzzFaultDetails](https://github.com/techsavvyash/groot/blob/main/internal/fullmodel/fuzz_test.go) mutates field names, types and counts on the Go and TypeScript fixtures. It compares IR acceptance with the runtime’s detail checks and rejects an explicitly empty schema. |
| Compatibility | Compare old and new request domains, response guarantees, shared recursive types, workspace registrations and release decisions. The acceptance suite checks all 131,072 combinations in its bounded list model, including omitted defaults and duplicate values. Both Books applications also face a simulated older client. |

`go test ./...` replays the Go seeds and saved regression inputs. `npm test` runs the seeded TypeScript mutations. Set `GROOT_FUZZ_TIME=30s` when running `./scripts/verify.sh` to include a fresh Go campaign and the schema mutation test. A passing campaign covers the generated cases for the selected budget. Keep service-specific compatibility and migration tests in the release process.

## Verified scenarios

- [x] **Check IR boundaries.** The Go and Effect conformance fixtures pass the public schemas and compiler. The Books compatibility test compares each application with its packaged snapshot, then verifies that removing an optional field from a strict HTTP or MCP request fails the breaking-change gate.
- [x] **Create and serve.** The Go lifecycle test in `cmd/groot/integration_test.go` generates Shipping, checks stale wiring, verifies a real quote by HTTP and MCP and checks termination. The TypeScript test in `tests/acceptance/typescript_test.go` builds a temporary app, checks its IR, probes health and OpenAPI, lists MCP tools and compares the HTTP and MCP quote.
- [x] **Inspect explicit exports.** `tests/conformance/check.py` compares two real payments projections against separate goldens and a common graph. It checks schema failures and graph failures separately. The two ports belong to one provider. Legacy Wire sets can be absent. An empty export list says nothing about constructor requirements.
- [x] **Exercise native lifetimes.** Go runtime tests cover cancellation, listener failure and stdio. TypeScript provider tests cover shared identity, isolated graphs, ambiguous registrations and cleanup after failed acquisition. These tests cover different failure paths.
- [x] **Run the same service in both languages.** The [Books walkthrough](books-preview.md) uses a single declaration, an HTTP controller, a standalone list handler and a composed MCP tool. [The acceptance suite](https://github.com/techsavvyash/groot/tree/main/tests/books) exercises detached builds, PostgreSQL, stdio, custom project identities, reviewed plan replay, typed extensions and a live change to both transports.
- [x] **Verify the published checkout.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passed `./scripts/verify.sh --published e77feb8` from a fresh HTTPS clone. This includes both language backends, compiled hosts, cross-language checks and detached application builds.
- [x] **Repeat the complete developer walkthrough.** Exercise both languages in a clean sibling directory including a path with spaces. Add Quote and Estimate and a separate comparison tool. Verify a private method stays unreachable, changing a rule changes both callers, unrelated files stay intact and a second generation causes no diff. Reinstall from the generated dependency lock, run the native build and tests, then run the compiled TypeScript app without Go.

The [published checkout at 6561498](https://github.com/techsavvyash/groot/tree/6561498) passed with `GROOT_VERIFY_POSTGRES=1`. Its database tests used real overlapping writers, injected transaction failures and restored data. Its delivery tests moved both generated applications between two installed toolkits, then restored the older runtime and rebuilt.

## 1. Typed configuration

[Typed configuration](configuration.md) defines the precedence and lifecycle. Both runtimes expose immutable snapshots. Use the same data and expected results in both runtimes. Include a positive reloadable `payments.max_amount`, startup-only `payments.storage.provider`, positive `postgres.max_connections`, sensitive `postgres.dsn` and a boolean with a true default. The suggested test values below are fixture data.

| Test | Acceptance in Go and Effect |
| --- | --- |
| Precedence | Give the amount values 10, 20, 30, 40, 50 and 60 in declaration defaults, shared YAML, environment YAML, development local YAML, external values and `GROOT_PAYMENTS__MAX_AMOUNT`. Remove winners one at a time and verify both the value and its reported origin. |
| Environment isolation | Ignore local overrides in test and production. Keep local files out of Git. Keep project tooling settings separate from deployment values. A missing optional overlay leaves defaults intact. |
| Parsing and constraints | Preserve explicit false. Reject an explicit zero for a positive field, invalid integer, overflow, malformed YAML and a missing required key. Exercise duplicate keys, unknown keys and colliding environment spellings with deterministic diagnostics. |
| Selection | Memory works without a DSN and opens no database. An invalid selector or missing active credential fails before any acquisition. Valid Postgres acquires once. Failed startup never falls back to memory. |
| Confidentiality | Inject a unique secret in both valid and invalid inputs. Search stdout, stderr, diagnostics, traces, explanations, examples, generated sources, IR and build metadata for that value. Report key and origin safely. |
| Read consistency | Hold one operation across a reload. Its paired reads agree. A later operation sees the new snapshot. Run concurrent readers and reject a candidate with one invalid field without publishing any of its fields. |
| Lifetime | Keep graph selection and routes fixed until restart. Recheck changed startup values on restart. Changing only a deployment value requires no wiring edit. Changing an injected type requires a new native check. |
| Tooling | Sync twice without disturbing comments or values. Add missing non-secret keys, update editor schemas, report obsolete keys and preserve ignored local overrides. Verify validate and explain in text and machine-readable output. |

- [x] **CLI and immutable configuration primitives.** [115af32](https://github.com/techsavvyash/groot/tree/115af32) passes `python3 tests/config/check.py`, including a deliberate initialization failure, idempotent sync, conditional credentials, false values, invalid integers and cross-language schema equality. The Go configuration package passes the race detector. The Effect tests exercise scoped polling and rejection of invalid reloads.
- [x] **Validate before acquisition.** [Evidence at dc96986](https://github.com/techsavvyash/groot/tree/dc96986) · The native config fixtures exercise startup validation, module-owned settings and secret redaction. `tests/acceptance/reachability_test.go` checks disabled branches. The configuration suites in both runtimes cover guarded snapshots.
- [x] **Reload and resolve startup addresses.** [Evidence at dc96986](https://github.com/techsavvyash/groot/tree/dc96986) · `tests/config/check.py`, `native.py` and `test_regressions.py` check the command surface. The Go race suite and the generated Effect HTTP and MCP tests cover reload isolation. Startup addresses can reference non-sensitive configuration. A collision prevents provider acquisition.

## 2. Composition, boundaries and generators

- [x] Go checks explicit declarations, native registrations and import boundaries in `backends/go/declarations` and `backends/go/analysis`. TypeScript checks static declarations and native types. Go generator tests and the TypeScript scaffold tests cover preservation of edits.
- [x] **Go boundaries and native model.** [c7bd86c](https://github.com/techsavvyash/groot/tree/c7bd86c) checks private exports across modules and fails on empty package discovery.
- [x] **Compact and split generation.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passes [the two-language generator workflow](generation.md). It switches between layouts, preserves a handwritten policy, adds an inbound and outbound port, adapter, standalone handler and grouped multi-port controllers. Wiring is stable on a second run.
- [x] **Module boundaries and dependency diagnostics.** [Evidence at 9401062](https://github.com/techsavvyash/groot/tree/9401062) · `tests/model/modules.py` composes exported ports across modules. The CLI diagnoses unresolved and ambiguous bindings or cycles with source locations and dependency chains. `tests/generation/check.py` exercises both layouts.
- [x] **Transport reachability.** [eb38e73](https://github.com/techsavvyash/groot/tree/eb38e73) passes `TestAcquireOnlyReachableProviders` in both languages with HTTP-only, MCP-only and combined hosts. One module contains a shared service, two transport-specific services and one unreachable private service.
- [x] **Check the requested hosts before acquisition.** [Go registration tests](https://github.com/techsavvyash/groot/tree/f86da9c) cover reserved paths and deployment previews. [Effect host tests](https://github.com/techsavvyash/groot/tree/588b8c2) exercise undeclared hosts and skip address resolution for disabled registrations.
- [x] **Generated families.** [f3b3d7c](https://github.com/techsavvyash/groot/tree/f3b3d7c) passes `tests/generation/families.py`. The two targets generate a pair of ports per implementation, validate both configuration choices, preserve the static graph across overrides and run the selected test combinations.
- [x] **One reachable instance per application graph.** [Evidence at 7f15735](https://github.com/techsavvyash/groot/tree/7f15735) · `TestAcquireOnlyReachableProviders`, native Wire lifecycle tests and the Effect provider tests cover shared identity, failed construction, cleanup, separate graphs and pruning of inactive branches. Request credentials and transaction handles stay scoped to the call.
- [x] **Select one provider for all family ports.** [Evidence at f526c09](https://github.com/techsavvyash/groot/tree/f526c09) · `tests/generation/families.py` checks the graph, configuration and test matrix. `tests/storage/generated.py` exercises identity and conditional acquisition with memory and PostgreSQL. The port choice is made at startup.
- [x] **Startup refusal.** [720f83d](https://github.com/techsavvyash/groot/tree/720f83d) passes `tests/architecture/check.py` with real Go and Effect projects, covering indirect imports, generated files, active Go build tags and unmanaged Effect execution.
- [x] **Reject forbidden dependencies.** [Evidence at fe140df](https://github.com/techsavvyash/groot/tree/fe140df) · `tests/architecture/check.py` and the backend purity tests cover aliases, indirect dependencies, build profiles, generated source and unmanaged Effect execution. The CLI gates checked launches and returns structured diagnostics. Native build tools can still be run independently.
- [x] **Generate an editable service.** [Evidence at 008ce78](https://github.com/techsavvyash/groot/tree/008ce78) · `tests/planning/bootstrap.py`, `declarative.py`, `intent.py` and `tests/generation/check.py` cover new projects, existing modules, headers, dependencies, handlers, controllers, errors, source preservation and conflicts. Fresh projects require the reviewed ID. See [the example](planning.md).

## 3. Transports, failures and telemetry

- [x] Both stacks expose health, generated OpenAPI and Streamable HTTP MCP. Both also support MCP over stdio. Go fault catalog tests exercise classification. Effect host tests cover a shared scope and redacted errors.
- [x] **Compiled profile matrix.** [49f26f0](https://github.com/techsavvyash/groot/tree/49f26f0) exercises both native outputs with real clients. The four profiles per language cover HTTP, MCP, combined and production, plus one missing-credential check per language.
- [x] **Independent hosts and custom transports.** [Evidence at 7f15735](https://github.com/techsavvyash/groot/tree/7f15735) · `TestCompiledTransportProfiles` and `TestLiveOperationOverlay` exercise HTTP, MCP, combined profiles, stdio framing and shutdown. Go and Effect host tests cover the extension points and readiness. See [hosting](hosting.md).
- [x] **Live discovery and drift.** [822c27e](https://github.com/techsavvyash/groot/tree/822c27e) passes `TestExportedContracts` for the exported, packaged and live HTTP and MCP surfaces. It checks private services, cross-transport business edits and both contract drift gates.
- [x] **Go operation telemetry.** [b62e138](https://github.com/techsavvyash/groot/tree/b62e138) passes the runtime race tests including `TestOperationTelemetry`. Ten HTTP and MCP invocations yield ten completions and preserve cause redaction. The [Go host guide](contracts.md) covers exporter setup.
- [x] **Correlate actual execution.** [Live observation tests](https://github.com/techsavvyash/groot/tree/e2b530b) reject a stale IR fingerprint and ignore completions from a draining process. [Go and Effect trace tests](https://github.com/techsavvyash/groot/tree/80eef63) exercise the operation, workflow step and storage call in one trace. They check that the child spans keep failure details private and add no operation count.
- [x] **Compare native and published contracts.** [Evidence at 69d987f](https://github.com/techsavvyash/groot/tree/69d987f) · `TestExportedContracts` and `TestTypedNativeContracts` compare routes, native schemas, running discovery, typed DTOs, public errors and drift in both backends. The isolated export tests supply no live business infrastructure.
- [x] **Keep public errors bounded.** [Evidence at 44b0b80](https://github.com/techsavvyash/groot/tree/44b0b80) · Backend analysis and fault tests cover module catalogs, duplicate codes, invalid declarations, wrapped errors and safe fallback. The generated access tests exercise public classification without exposing an underlying failure.
- [x] **Observe a completed operation once.** [Evidence at 276811c](https://github.com/techsavvyash/groot/tree/276811c) · Go and Effect in-memory exporters check spans and the duration histogram in seconds, including retry, rejected input and shutdown flush. [Effect cancellation](https://github.com/techsavvyash/groot/tree/ec678cd) and the private live summaries have separate tests. The [operation instruments](https://github.com/techsavvyash/groot/tree/2723860) appear together in the IR. The 122 model conformance cases include duration-only snapshots and invalid span definitions. The service supplies exporter credentials and owns retention.

## 4. Compiler, planning and delivery

- [x] **Two public formats.** [bd0f250](https://github.com/techsavvyash/groot/tree/bd0f250) passes the 1.0 and 2.0 conformance suites and `tests/model/native.py`. Preserve the closed [1.0 schema](ir-v1.md). Introduce separately versioned fixtures for requirements, bindings, ownership, source evidence, lifetimes, typed configuration and diagnostics. Reject duplicate IDs and dangling references. Distinguish literals, symbolic references, unresolved expressions and invalid bindings. Never run application code during static analysis.
- [x] **Declared type system.** [b5442bb](https://github.com/techsavvyash/groot/tree/b5442bb) passes `tests/model/shapes.py` on Go and Effect. The 26 type records cover three spaces, constraints, aliases, discriminated unions, collections, result and stream types, references, optionality and nullability. The fixture keeps an exact signed integer separate from a decimal-string wire type and database integer.
- [x] **Extract equivalent native payloads.** [Evidence at 69d987f](https://github.com/techsavvyash/groot/tree/69d987f) · `TestTypedNativeContracts` projects nested items, enum members, minimum length and nullable notes in both languages. Generated Huma GET and DELETE query inputs retain requiredness. A mixed body and parameter shape carries an incomplete-analysis marker when the model cannot represent every input.
- [x] **Validate authored application behavior.** [Evidence at e0c13c4](https://github.com/techsavvyash/groot/tree/e0c13c4) · `tests/model/contract.py`, `authoring.py`, `native.py` and `shapes.py` validate the [2.0 model](ir-v2.md), including error and event relationships, storage contracts, migration references, transaction paths, workflow steps and bounded telemetry. Authored business behavior remains an assertion for the application to test.
- [x] **Graph, workspace and compatibility commands.** [720f83d](https://github.com/techsavvyash/groot/tree/720f83d) passes `tests/model/query_regressions.py`. It covers service-qualified targets, unsafe migration references, rollback ordering and directional compatibility. See [the command guide](queries.md).
- [x] **Validate workflow conditions.** [The native Shipping fixture](https://github.com/techsavvyash/groot/tree/7a7973e/tests/model) uses the same declared weight limit in both languages. The compiler checks field and key types without reading deployment values. A false guard cannot suppress a transaction integrity error.
- [x] **Review cross-service impact.** [Evidence at e0c13c4](https://github.com/techsavvyash/groot/tree/e0c13c4) · `tests/model/query_regressions.py` checks service-qualified targets, workspace links, consumer expectations, request and response direction, storage changes, retry policy, configuration and exposure. See the [query reference](queries.md).
- [x] **Compare committed code and follow its impact.** [Git source baselines](https://github.com/techsavvyash/groot/tree/6de7083) work in both languages from a relocated installation. [Change detection](https://github.com/techsavvyash/groot/tree/71fb577) covers provider selection, exported port signatures, workflow branches, changed startup addresses and nested storage types. [Workspace impact](https://github.com/techsavvyash/groot/tree/70672bd) follows service-qualified records through queue links to dependent operations.
- [x] **Generation plans.** [7aecef8](https://github.com/techsavvyash/groot/tree/7aecef8) passes `python3 tests/planning/check.py` on fresh Go and Effect projects. Plan from the optional `plan` in `groot.yaml` or a standalone version 1 intent and actual source. Preview affected files and graph changes through the `groot generate … --dry-run --json` interface. Reject conflicting edits. Apply the plan, reanalyze, compare expected and actual changes and prove a second plan is empty. Keep `groot.yaml` tooling preferences separate.
- [x] **Create an application from one declaration.** [Project creation](https://github.com/techsavvyash/groot/tree/008ce78) checks the reviewed ID, refuses collisions and verifies a second plan is empty. [The split module fixture](https://github.com/techsavvyash/groot/tree/73ec6fc/tests/planning) verifies shared ports, alternate memory and PostgreSQL adapters and independent HTTP and MCP handlers in both languages.
- [x] **Promote a ready revision.** [Development proxy tests](https://github.com/techsavvyash/groot/tree/17ccb6b/tests/delivery) exercise a compiler error, startup failure and a failed readiness probe while serving the previous version. A subsequent healthy revision takes over.
- [x] **Portable application builds.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passes `tests/delivery/check.py`. A copy of `dist/app` serves a real request with the production profile. The test checks stable manifests, source drift, checksum mismatches, redaction and preservation of unrelated files. The TypeScript protocol test rejects an incompatible version.
- [x] **Publish a complete starter.** [New project tests](https://github.com/techsavvyash/groot/blob/main/internal/cli/new_project_test.go) interrupt Go and npm setup before publication. They check that a concurrent creator, an empty directory or a dangling symlink keeps its place. The [guide tests](https://github.com/techsavvyash/groot/blob/main/internal/project/manifest_test.go) cover both languages and a custom configuration directory.
- [x] **Relocatable installation.** [1d47779](https://github.com/techsavvyash/groot/tree/1d47779) adds `tests/delivery/install.py`. It checks a path containing spaces, removes the original checkout from the tool search path and rebuilds both services from tracked files.
- [x] **Upgrade and roll back installed applications.** `python3 tests/delivery/releases.py --published --revision 7f2fe2c` installed two revisions, moved the checkout away, generated both applications with [1d47779](https://github.com/techsavvyash/groot/tree/1d47779) and upgraded their pinned runtimes with [7f2fe2c](https://github.com/techsavvyash/groot/tree/7f2fe2c). Each preserved a handwritten edit, passed the new checks, tests and packaging, then rebuilt from its earlier source with the earlier CLI. The toolkit ships its matching language backend. `tests/delivery/upgrade.py` covers incompatible runtime ABIs and tampered files.

## 5. Data ownership and production readiness

- [x] **Run the browser against a separate API origin.** The [Go](https://github.com/techsavvyash/groot/blob/main/runtimes/go/http_host_test.go) and [Effect](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/http-options.test.ts) host tests cover preflights, host errors, registered route precedence, request deadlines and oversized bodies. The [reload test](https://github.com/techsavvyash/groot/blob/main/tests/delivery/dev.py) checks that the browser origin changes only when a healthy revision replaces the running one.
- [x] **Schedule delivery across worker restarts.** The [shared database test](https://github.com/techsavvyash/groot/blob/main/tests/storage/cross.py) switches languages between enqueue and first claim, compares lease time with the requested instant and checks that future work has zero attempts. See [scheduled reminders](migrations.md#schedule-a-reminder).

- [x] **Use the same storage contract in two runtimes.** [Evidence at 5689f31](https://github.com/techsavvyash/groot/tree/5689f31) · The [inventory suite](https://github.com/techsavvyash/groot/tree/main/tests/storage) checks memory and PostgreSQL against shared cases, including isolation, expected versions, rollback and contention. Both writers also use the same PostgreSQL schema in a mixed-language run.
- [x] **Commit one authorized command.** [Evidence at 6561498](https://github.com/techsavvyash/groot/tree/6561498) · `tests/storage/cross.py` verifies scoped receipts, audit, stock and events with independent SQL queries. Overlapping writers, changed intent, injected failures, lost responses and retries after restore exercise the commit boundary.
- [x] **Deliver and serve authorized facts.** [Evidence at 9a03c3f](https://github.com/techsavvyash/groot/tree/9a03c3f) · The Go and Effect delivery suites verify retries, lease fencing, quarantine, reconciliation and transactional inbox consumption. Slow publishers leave an uncertain result while the lease permits a durable transition. [Read tests](https://github.com/techsavvyash/groot/tree/6561498/tests/storage) check scope, freshness, ordering, cursor and cache isolation, and three presenters.
- [x] **Authorize composed operations and drain requests.** [Evidence at 33be554](https://github.com/techsavvyash/groot/tree/33be554) · `TestGeneratedAccessPolicy` checks granted and denied identities on both transports, including added ports on an existing service. [GRT305](https://github.com/techsavvyash/groot/tree/7b2b073) rejects missing service checks in protected Go registrations and distinguishes a port alias from independently authorized capabilities. [MCP identity tests](https://github.com/techsavvyash/groot/tree/c0a25e1) check verified principals in HTTP and stdio sessions. The [host tests](https://github.com/techsavvyash/groot/tree/ec678cd/runtimes/typescript/test) cover readiness, authentication deadlines and cancellation. `TestGeneratedGoTelemetryBootstrap` drains an active write and flushes its span.
- [x] **Database recovery harness.** [31ea57e](https://github.com/techsavvyash/groot/tree/31ea57e) passes `tests/storage/recovery.py` on PostgreSQL 14 and 15 in disposable private clusters. It detects row, sequence and index drift after a real dump and restore.
- [x] **Upgrade and restore a real service.** [Evidence at 6561498](https://github.com/techsavvyash/groot/tree/6561498) · `tests/storage/generated.py` runs old and new artifacts against an additive schema and checks the restored service in each language. [Migration guidance](migrations.md) covers operator controls. The [Books mapping](architecture.md) translates the independent inventory example to an issuance command and an authorized read view.
