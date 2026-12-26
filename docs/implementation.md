---
title: "13 · Implementation and acceptance"
---

# What is ready to use?

You can [install Groot and create a service](quickstart.md) in Go or Effect TypeScript, generate an operation, expose it through HTTP and MCP, and inspect its provider exports. The installers and project-local runtimes are available from [1d47779](https://github.com/techsavvyash/groot/tree/1d47779). The original [baseline](https://github.com/techsavvyash/groot/tree/fc38513) required a local checkout. A production deployment still needs the access, reliability and operational evidence below.

A checked item names a working slice and its evidence. An open item states a remaining acceptance test. Keep partial results scoped to the language and scenario tested. When closing an item, record the test or artifact and the revision that passed it. Keep earlier evidence when later releases add capabilities.

## Workstreams

- [Typed configuration and selection](https://github.com/techsavvyash/groot/issues/5)
- [Modules, transport profiles and architecture](https://github.com/techsavvyash/groot/issues/6)
- [Contracts, errors and observability](https://github.com/techsavvyash/groot/issues/7)
- [Architecture analysis and compatibility](https://github.com/techsavvyash/groot/issues/8)
- [Planning, generation and delivery](https://github.com/techsavvyash/groot/issues/9)
- [Storage, reliability and recovery](https://github.com/techsavvyash/groot/issues/10)

## Which design applies?

The [compiler](compiler.md), [providers](providers.md), [configuration](configuration.md) and [IR 1.0](ir-v1.md) chapters take precedence over earlier sketches. The application owns business rules, narrow ports and consistency guarantees. Inbound adapters drive application operations. Outbound adapters implement storage or external capabilities. Native source defines the architecture. A generated file or project settings file cannot override a handwritten decision silently.

- Use a Go CLI and shared compiler, native analysis per language, GoForj Wire for Go and typed Effect Layers for TypeScript. Keep Go constructors and Effect acquisitions independently testable. Pure TypeScript calculations may stay synchronous.
- Keep HTTP and MCP registrations independent. Grouped controllers and standalone callbacks can coexist. Use Huma on ServeMux and the official Go MCP SDK in Go, native Effect hosts in TypeScript. Chi and Fiber were router experiments. The earlier [Shipping API](developer-api.md), a reflection container, a custom DI engine and a maintained Wire fork are alternatives explored.
- Keep application scope as the default. Named injection, collections, request or session scope, transient ownership, request-time routing and live provider switching are proposals. Provider families use an explicit startup selector. The TypeScript backend negotiates protocol version 1 with the Go CLI.
- Use service-specific storage contracts. The database examples illustrate substitutions that need evidence. A generic repository, every database driver and a production Books product are outside the framework acceptance criteria.

## Reproduce the baseline

From a clean checkout with Go 1.25+, Node.js 22.19+, npm and Python with `jsonschema` installed, run the following. The opt-in test installs dependencies and starts a real listener on Unix. Run the Go lifecycle test without `-short`.

```sh
npm ci
npm run build
npm run typecheck
npm test
go test -count=1 ./... ./runtimes/go/...
go vet ./... ./runtimes/go/...
python3 tests/conformance/check.py
GROOT_ACCEPTANCE=1 go test -count=1 -timeout 25m -v ./tests/acceptance
```

- [x] **Create and serve.** The Go lifecycle test in `cmd/groot/integration_test.go` generates Shipping, checks stale wiring, verifies a real quote by HTTP and MCP and checks termination. The TypeScript test in `tests/acceptance/typescript_test.go` builds a temporary app, checks its IR, probes health and OpenAPI, lists MCP tools and compares the HTTP and MCP quote.
- [x] **Inspect explicit exports.** `tests/conformance/check.py` compares two real payments projections against separate goldens and a common graph. It checks schema failures and graph failures separately. The two ports belong to one provider. Legacy Wire sets can be absent. An empty export list says nothing about constructor requirements.
- [x] **Exercise native lifetimes.** Go runtime tests cover cancellation, listener failure and stdio. TypeScript provider tests cover shared identity, isolated graphs, ambiguous registrations and cleanup after failed acquisition. These tests cover different failure paths.
- [x] **Keep business logic reusable.** `examples/books` tests Go pricing, plans, memory snapshots and the combined application. The [Books walkthrough](books-preview.md) shows HTTP preview and an MCP tool combining preview with plan splitting. The captured [HTTP schema](books.huma.openapi.json) and [tool listing](books.mcp.tools.json) are examples.
- [x] **Verify the published checkout.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passed `./scripts/verify.sh --published e77feb8` from a fresh HTTPS clone. This includes both language backends, compiled hosts, cross-language checks and detached application builds.
- [ ] **Repeat the complete developer walkthrough.** Exercise both languages in a clean sibling directory including a path with spaces. Add Quote and Estimate and a separate comparison tool. Verify a private method stays unreachable, changing a rule changes both callers, unrelated files stay intact and a second generation causes no diff. Reinstall from the generated dependency lock, run the native build and tests, then run the compiled TypeScript app without Go.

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
- [ ] Load and validate before listeners or constructors. Inject only relevant typed, read-only settings through Go inputs or Effect Context. Keep credentials and mutable global state outside domain code.
- [ ] Pass the matrix, including concurrent reload under the Go race detector and overlapping Effect operations. Exercise the proposed `groot config sync`, validation and explanation commands. Preserve symbolic route expressions during inspection and reject collisions after startup resolution.

## 2. Composition, boundaries and generators

- [x] Go checks explicit declarations, native registrations and import boundaries in `backends/go/declarations` and `backends/go/analysis`. TypeScript checks static declarations and native types. Go generator tests and the TypeScript scaffold tests cover preservation of edits.
- [x] **Go boundaries and native model.** [c7bd86c](https://github.com/techsavvyash/groot/tree/c7bd86c) checks private exports across modules and fails on empty package discovery.
- [x] **Compact and split generation.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passes [the two-language generator workflow](generation.md). It switches between layouts, preserves a handwritten policy, adds an inbound and outbound port, adapter, standalone handler and grouped multi-port controllers. Wiring is stable on a second run.
- [ ] Give each module one entry point. Compare inline and split declarations after dropping source locations. Resolve dependencies from native requirements. Keep providers private by default and reject undeclared cross-module use, cyclic imports, missing or ambiguous bindings, incompatible ports and constructor cycles. Report a full path from consumer to missing dependency.
- [x] **Transport reachability.** [eb38e73](https://github.com/techsavvyash/groot/tree/eb38e73) passes `TestAcquireOnlyReachableProviders` in both languages with HTTP-only, MCP-only and combined hosts. One module contains a shared service, two transport-specific services and one unreachable private service.
- [x] **Generated families.** [f3b3d7c](https://github.com/techsavvyash/groot/tree/f3b3d7c) passes `tests/generation/families.py`. The two targets generate a pair of ports per implementation, validate both configuration choices, preserve the static graph across overrides and run the selected test combinations.
- [ ] Generate one acquisition per reachable provider per graph across both hosts. Verify pointer or object identity, graph isolation, construction errors, reverse cleanup on partial failure and shutdown, and zero acquisition for disabled branches. Keep request identity, deadlines and transaction handles per invocation.
- [ ] Select one candidate across all ports in a family. Check every candidate, duplicate names, unsupported defaults and selector cycles before startup. Hoist shared resources and instantiate only the selected branch. Test two ports sharing one selected repository.
- [x] **Startup refusal.** [720f83d](https://github.com/techsavvyash/groot/tree/720f83d) passes `tests/architecture/check.py` with real Go and Effect projects, covering indirect imports, generated files, active Go build tags and unmanaged Effect execution.
- [ ] Enforce the [layer rules](contracts.md) in both languages, including aliases, indirect imports, generated sources, build profiles and incomplete analysis. Reject unmanaged execution inside Effect services. Test that invalid source blocks check, dev, run and build. Emit deterministic rule, file, position, dependency chain and remediation in JSON and text.
- [ ] Complete module, port, adapter, error and controller generation with focused tests and a short project guide. Preserve handwritten business logic, native registrations and existing injectors. Reject unsafe paths, collisions and modified generated outputs before writing. Check twice for identical output. Failed regeneration must preserve the last valid revision.

## 3. Transports, failures and telemetry

- [x] Both stacks expose health, generated OpenAPI and Streamable HTTP MCP. Go also tests MCP stdio. Go fault catalog tests exercise classification. Effect host tests cover a shared scope and redacted errors.
- [x] **Compiled profile matrix.** [49f26f0](https://github.com/techsavvyash/groot/tree/49f26f0) exercises both native outputs with real clients. The four profiles per language cover HTTP, MCP, combined and production, plus one missing-credential check per language.
- [ ] Run HTTP-only, MCP-only and combined profiles. Exercise local stdio with clean protocol stdout where supported. Verify middleware, payload limits, cancellation, declared public operations, independent DTOs, tool composition and shutdown. Add a third transport through registration and lifecycle hooks without changing core or business code.
- [x] **Live discovery and drift.** [822c27e](https://github.com/techsavvyash/groot/tree/822c27e) passes `TestExportedContracts` for the exported, packaged and live HTTP and MCP surfaces. It checks private services, cross-transport business edits and both contract drift gates.
- [x] **Go operation telemetry.** [b62e138](https://github.com/techsavvyash/groot/tree/b62e138) passes the runtime race tests including `TestOperationTelemetry`. Ten HTTP and MCP invocations yield ten completions and preserve cause redaction. The [Go host guide](contracts.md) covers exporter setup.
- [ ] Derive routes and tool manifests from native declarations without live infrastructure. Exercise the proposed `groot routes` and `groot openapi` commands. Export stable OpenAPI and MCP discovery separately. Validate references, parameters, required versus nullable fields, declared failures, security metadata and duplicate registrations. Compare committed output for drift. Test local docs and production defaults. Keep management endpoints out of the business contract.
- [ ] Check module-owned catalogs for duplicate codes and bindings, missing entries and unknown operation declarations. Test wrapped errors, outermost classification, undeclared errors, input rejection, unavailable dependencies and unexpected failures. Preserve internal causes while returning safe HTTP and MCP outcomes. Separate protocol failures from tool failures.
- [ ] Verify one `groot.operation.duration` observation in seconds per completed inbound operation with transport, stable operation ID, outcome and bounded error code. Count recovered retries once as successful. Test rejected inputs separately from failures. For failures, check span status, `error.type` and at most one exception. Use an in-memory exporter and check for sensitive or unbounded attributes. Repeat with exporters disabled.

## 4. Compiler, planning and delivery

- [x] **Two public formats.** [bd0f250](https://github.com/techsavvyash/groot/tree/bd0f250) passes the 1.0 and 2.0 conformance suites and `tests/model/native.py`. Preserve the closed [1.0 schema](ir-v1.md). Introduce separately versioned fixtures for requirements, bindings, ownership, source evidence, lifetimes, typed configuration and diagnostics. Reject duplicate IDs and dangling references. Distinguish literals, symbolic references, unresolved expressions and invalid bindings. Never run application code during static analysis.
- [x] **Declared type system.** [b5442bb](https://github.com/techsavvyash/groot/tree/b5442bb) passes `tests/model/shapes.py` on Go and Effect. The 26 type records cover three spaces, constraints, aliases, discriminated unions, collections, result and stream types, references, optionality and nullability. The fixture keeps an exact signed integer separate from a decimal-string wire type and database integer.
- [ ] Verify native extraction for equivalent rich Go and Effect wire types and cross-language compatibility.
- [ ] Extend contracts to operations, errors, routes, tools and events. Capture hosts, health, middleware, logical storage guarantees, physical indexes and migrations. Represent declared workflow branches, joins, retries, timeouts, compensation and transaction boundaries. Mark inferred flows incomplete. Record bounded telemetry definitions without trace payloads.
- [x] **Graph, workspace and compatibility commands.** [720f83d](https://github.com/techsavvyash/groot/tree/720f83d) passes `tests/model/query_regressions.py`. It covers service-qualified targets, unsafe migration references, rollback ordering and directional compatibility. See [the command guide](queries.md).
- [ ] Combine applications at workspace scope. Link service calls, queues, events and deadlines. Derive reverse dependencies for impact queries and focused context. Compare snapshots by semantic ID with request and response direction, consumer enum expectations, configuration, storage and retry changes reported separately.
- [x] **Generation plans.** [7aecef8](https://github.com/techsavvyash/groot/tree/7aecef8) passes `python3 tests/planning/check.py` on fresh Go and Effect projects. Plan from optional `application.yaml` and actual source. Preview affected files and graph changes through the `groot generate … --dry-run --json` interface. Reject conflicting edits. Apply the plan, reanalyze, compare expected and actual changes and prove a second plan is empty. Keep `groot.yaml` tooling preferences separate.
- [x] **Portable application builds.** [e77feb8](https://github.com/techsavvyash/groot/tree/e77feb8) passes `tests/delivery/check.py`. A copy of `dist/app` serves a real request with the production profile. The test checks stable manifests, source drift, checksum mismatches, redaction and preservation of unrelated files. The TypeScript protocol test rejects an incompatible version.
- [x] **Relocatable installation.** [1d47779](https://github.com/techsavvyash/groot/tree/1d47779) adds `tests/delivery/install.py`. It checks a path containing spaces, removes the original checkout from the tool search path and rebuilds both services from tracked files.
- [x] **Upgrade and roll back installed applications.** `python3 tests/delivery/releases.py --published --revision 7f2fe2c` installed two revisions, moved the checkout away, generated both applications with [1d47779](https://github.com/techsavvyash/groot/tree/1d47779) and upgraded their pinned runtimes with [7f2fe2c](https://github.com/techsavvyash/groot/tree/7f2fe2c). Each preserved a handwritten edit, passed the new checks, tests and packaging, then rebuilt from its earlier source with the earlier CLI. The toolkit ships its matching language backend. `tests/delivery/upgrade.py` covers incompatible runtime ABIs and tampered files.

## 5. Data ownership and production readiness

- [ ] Prove the same narrow storage contract against memory and real PostgreSQL. Test ordering, uniqueness, isolated snapshots, scope, empty state, cancellation, outages, conflicts, rollback and concurrent writes. Keep migrations and data transfer separate from provider selection.
- [ ] For durable commands, test verified identity and scoped authorization before writes, validated restoration, optimistic conflicts and one application-owned transaction. Commit business changes, idempotency receipt, audit and outbox together. Scope retry keys by workspace, actor and operation. Exercise rollback on failure, panic or cancellation. Resolve uncertain commits from the receipt. Simulate lost responses, concurrent key reuse and mismatched intent. Reauthorize before replay.
- [ ] Test relay crashes, broker outage, consumer deduplication, expired leases, bounded retry, quarantine and uncertain external outcomes. Commit consumer inbox records with local changes and keep network calls outside transactions. Check read-model freshness, ordering, cursor scope, cache isolation and outage bypass. Verify data, screen and tool presenters only transform already authorized facts. Validate reconciliation and audited replay without duplicate local effects.
- [ ] Require explicit access policy beyond local development. Exercise access-aware discovery and per-operation authorization within composed tools. Test dependency-aware readiness, intake stop, deadline-bound drain, cancellation, resource release and telemetry flush during active writes.
- [x] **Database recovery harness.** [31ea57e](https://github.com/techsavvyash/groot/tree/31ea57e) passes `tests/storage/recovery.py` on PostgreSQL 14 and 15 in disposable private clusters. It detects row, sequence and index drift after a real dump and restore.
- [ ] Run upgrade, rollback-window and restore drills. Document backup recovery, migration ordering, operator controls and limits. Demonstrate reuse in an unrelated service and map a Books write and read-only view to the [reliability contracts](architecture.md) before claiming those guarantees.
