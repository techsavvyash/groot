---
title: "Inspect and compare"
---

# Inspect a service before editing it

Start from the [Go](quickstart-go.md) or [TypeScript](quickstart-typescript.md) shipping quickstart. The same commands work in Go and Effect TypeScript. They inspect local architecture. No database or running service is needed.

```sh
groot inspect --full --json
groot inspect module shipping --json
groot inspect providers --json
groot inspect providers --env test --json
groot explain GRT101
groot inspect service operation:shipping/quote
groot inspect errors
groot inspect workflow
groot graph --mermaid
groot context operation:shipping/quote --json
groot impact port:shipping/inbound/Quote --json
```

Use `context` for the declarations and edges around one ID. Use `impact` to follow reverse dependencies. A change in the Quote port can affect the provider, the HTTP route and the MCP tool. To review the predicates on a declared workflow, use [typed workflow guards](ir-v2.md). The graph uses `config:` followed by the fully qualified key for a configuration node.

If a section appears under `incomplete`, read its diagnostics and native source before concluding that a caller or operation does not exist. [IR 2.0](ir-v2.md) explains the evidence model. The [CLI boundary test](https://github.com/techsavvyash/groot/blob/main/tests/architecture/check.py) exercises startup refusal and machine-readable diagnostics across both languages.

## Inspect recent operations

Start `groot dev`, call the quote endpoint, and run the following in another terminal in the same project.

```sh
groot inspect service shipping/quote --live --json
```

Go and Effect development hosts report completions to the CLI through a private pipe on Unix. The CLI groups HTTP calls and MCP tool calls by their operation ID. The report covers 60 seconds and includes successful, rejected and failed calls, error counts, success rate, requests per minute and approximate p50, p95 and p99 durations in seconds. Bounded histograms support these estimates. A full pipe can drop samples, so use this as a local debugging aid.

The CLI accepts IDs from the active model and filters error codes. It writes a private [versioned summary](https://groot.techsavvyash.dev/spec/observations/v1/live.schema.json) in `.groot/tmp/live.json`. [Cleaning the project](quickstart.md#project-files-and-cleanup) clears this local snapshot. The `irVersion` and `irSha256` fields tie the measurements to the full application model using the same JSON representation as `dist/groot/ir.json`. A reload keeps the window when the model matches and starts a new one when it changes. Events from the previous process no longer count after handoff. If the model does not match, the summary is stale or the fingerprint is missing, retry after the new revision becomes ready. Request values, exception text and runtime counts stay out of static IR and compatibility comparisons.

## Review compatibility

From a Git checkout, compare the service in your working tree with the same directory on a local branch. A breaking change makes the second command exit unsuccessfully.

```sh
groot diff --base main --json
groot diff --base main --fail-on breaking
```

Groot looks for `groot.ir.json`, `.groot/ir.json` and `dist/groot/ir.json`, in that order, at the selected commit. When no snapshot exists, it inspects isolated copies of the committed and current sources offline. There is no checkout, dependency installation or execution of application constructors. The comparison includes local edits to the service.

Source comparison requires a committed `groot.yaml`, generator state and pinned runtime. Go requires a local toolchain and cached modules. Effect requires a standalone JSON `tsconfig.json`, matching dependency manifests and a local installation from the lockfile. Use a saved IR for dependency upgrades, external module replacements, cgo, linked source trees, submodules or projects larger than 128 MiB. Each file is limited to 32 MiB in source comparison.

To save a baseline, run the first command below on the version you intend to compare against. Verify that it succeeds before editing the service. Use the final command after committing the snapshot.

```sh
groot inspect --full --json > groot.ir.json
groot diff --base groot.ir.json --json
groot diff --base HEAD:groot.ir.json --fail-on breaking
```

A local file takes precedence over a Git reference with the same name. `REF:path/to/snapshot.json` selects one explicit file relative to the repository root. A missing or invalid explicit snapshot fails the comparison. Keep deployment reports out of baseline files. [Source comparisons](https://github.com/techsavvyash/groot/blob/main/tests/model/git_baseline.py) and [snapshot comparisons](https://github.com/techsavvyash/groot/blob/main/tests/model/query_regressions.py) have separate tests.

| Change | What to review |
| --- | --- |
| An exported port is removed or its signature changes | Source consumers can fail to build. Internal provider or binding changes are reported for review. |
| A workflow step or an edge changes | Check the new ordering, compensation and transaction boundaries. |
| A public address depends on a changed default | A different or withdrawn default can move the HTTP path or MCP tool even though its expression stayed the same. |
| An input field becomes mandatory | Older callers may omit it. |
| An input field disappears | Closed HTTP and MCP requests reject clients still sending that field, even if it used to be optional. |
| A list constraint changes | An explicit minimum length of zero is equivalent to omitting that bound. A uniqueness rule only changes accepted lists when a list of two or more items can satisfy both length limits. |
| A section becomes incomplete or an error diagnostic count rises | The release gate fails under `analysis`. Check whether the compiler lost evidence about a public contract. |
| Operation kind, ports or physical schema version change | Review the declaration and its consumers. These changes alone are advisory. |
| A response field disappears | Clients may require it, even if the request is unchanged. |
| A new response enum value appears | A linked consumer that declares a closed accepted set must include the new value. |
| A link's `accepts` list changes | Reordering the same values is compatible. Changing membership triggers the breaking-change gate. The string `"1"`, integer `1` and boolean `true` are distinct. |
| A required configuration key applies more broadly | Removing its condition or selecting its provider by default can require a new deployment value. |
| An event channel or version changes, or an enabled host is withdrawn | Review published links and consumer rollout before deployment. |
| A required key loses its default | Recheck deployments that rely on the old default. |
| A deadline becomes shorter | Review retry budgets and downstream latency separately from wire changes. |
| A tool loses its read-only guarantee or an operation loses idempotence | Callers may have relied on safe repetition or absence of writes. |
| A column narrows or a migration loses reversibility | Groot follows nested record types even if the type IDs stay the same. Review preservation of existing data and the rollback window. |
| A span or a health check changes | Check dashboards and probes. This appears under operational changes. |

Inspect the `section` of each change in JSON output. A breaking `analysis` result means the comparison lost evidence. A breaking `wire` result identifies a contract change. An unchanged partial model still compares equal to itself, so review `incomplete` in both snapshots. Repeated references to a shared type report the changed definition at the first deterministic path for each contract and direction.

Groot also treats configuration aliases, allowed values, storage guarantees and `atomicWith` references as sets. Reordering them leaves the report unchanged. Moving an index within a list of index definitions is safe. Changing the order of columns within that index can break a storage contract. Order also matters for middleware, tuple members and composite storage keys.

Use `groot storage check` to validate the logical record, port, scope, key fields, physical representation, indexes and migration references when declared. Use a storage ID or its outbound port ID to check a specific store. Unknown IDs, ambiguous matches and an empty incomplete inventory fail the check. An explicitly complete empty inventory is valid. This is a structural check. A real storage adapter still needs contract tests, concurrent writes and recovery exercises.

## Inspect several applications together

From the directory above two generated projects, add `groot.work.yaml`. The paths below are relative to that file.

```yaml
version: 1
services:
  - shipping
  - rates
```

A module can declare service links in its `groot.model.yaml`. This example assumes the rates application has an operation with the stated ID.

```yaml
version: 2
links:
  - id: link:shipping/rates
    fromId: operation:shipping/quote
    toService: rates
    toId: operation:rates/lookup
    transport: http
    timeoutMs: 300
    retry: {attempts: 2, initialMs: 25, backoff: exponential}
```

```sh
groot workspace inspect --json
groot workspace graph --mermaid
groot workspace check
groot workspace impact rates --json
groot workspace impact rates/operation:rates/lookup --json
```

The first impact command lists dependent applications. The second follows the exact operation through the validated graph and includes the calling link and operation in Shipping. Use the same `SERVICE/ID` form for types and events. A change to a payload reaches its event and declared consumers, including consumers connected through queue links.

Save the workspace snapshot to compare services and their incoming links against a baseline. A Git workspace comparison requires a committed snapshot.

```sh
groot workspace inspect --json > groot.workspace.json
groot diff --workspace --base groot.workspace.json --json
groot diff --workspace --base HEAD:groot.workspace.json --fail-on breaking
```

Workspace diffs match services by application name and qualify changed IDs with it. Impact analysis follows links through the matching enabled HTTP route or MCP tool, including its wire types and configured address. A consumer pinned to version 1 does not block a response enum extension isolated to version 2. Output compatibility uses incoming links from the baseline, so relaxing a current consumer's accepted set does not erase a change for release candidates still using the old consumer contract.

Associate the [workspace schema](https://groot.techsavvyash.dev/spec/workspace/v1/workspace.schema.json) with `groot.work.yaml` in your editor. Workspace graphs qualify local IDs with the application name. HTTP and MCP links require a published operation on the requested transport. Queue links require a declared channel and a matching event. A link addressed to a queue operation requires that event to name the operation as a consumer. Workspace checks reject unknown transports when the IR has no verification rules for them. When an incoming link declares `accepts`, all finite values in the target response or event payload must be accepted. A link without `accepts` carries no evidence about which values its consumer can handle. These checks use declared dependencies; arbitrary calls in application code are outside the graph.

[Public model](ir-v2.md) · [Generation workflow](planning.md) · [Verification](implementation.md)
