---
title: "16 · Inspect and review changes"
---

# Inspect a service before editing it

Start from the [Shipping quickstart](quickstart.md). The same commands work in Go and Effect TypeScript. They inspect local architecture. No database or running service is needed.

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

Use `context` for the declarations and edges around one ID. Use `impact` to follow reverse dependencies. A change in the Quote port can affect the provider, the HTTP route and the MCP tool. The graph uses `config:` followed by the fully qualified key for a configuration node.

If a section appears under `incomplete`, read its diagnostics and native source before concluding that a caller or operation does not exist. [IR 2.0](ir-v2.md) explains the evidence model. The [CLI boundary test](https://github.com/techsavvyash/groot/blob/main/tests/architecture/check.py) exercises startup refusal and machine-readable diagnostics across both languages.

## Inspect recent operations

Start `groot dev`, call the quote endpoint, and run the following in another terminal in the same project.

```sh
groot inspect service shipping/quote --live --json
```

Go and Effect development hosts report completions to the CLI through a private pipe on Unix. The CLI groups HTTP calls and MCP tool calls by their operation ID. The report covers 60 seconds and includes successful, rejected and failed calls, error counts, success rate, requests per minute and approximate p50, p95 and p99 durations in seconds. Bounded histograms support these estimates. A full pipe can drop samples, so use this as a local debugging aid.

The CLI accepts IDs from the active model and filters error codes. It writes a private [versioned summary](https://groot-docs.vercel.app/spec/observations/v1/live.schema.json) in `.groot/live.json`. A missing, stale or malformed summary fails the query. Request values, exception text and runtime counts stay out of static IR and compatibility comparisons.

## Review compatibility

Capture the baseline before editing. Run the first command only after a successful inspection. Once a snapshot is committed you can compare with the corresponding Git object directly.

```sh
groot inspect --full --json > groot.ir.json
groot diff --base groot.ir.json --json
groot diff --base HEAD:groot.ir.json --fail-on breaking
```

A Git reference reads a committed snapshot. The default candidates are `groot.ir.json`, `.groot/ir.json` and `dist/groot/ir.json`. Use `REF:path/to/snapshot.json` for another file in the repository. The comparison leaves the checkout untouched. Keep deployment reports out of baseline files.

| Change | What to review |
| --- | --- |
| An input field becomes mandatory | Older callers may omit it. |
| A response field disappears | Clients may require it, even if the request is unchanged. |
| A new response enum value appears | A linked consumer that declares a closed accepted set must include the new value. |
| A required configuration key applies more broadly | Removing its condition or selecting its provider by default can require a new deployment value. |
| An event channel or version changes, or an enabled host is withdrawn | Review published links and consumer rollout before deployment. |
| A required key loses its default | Recheck deployments that rely on the old default. |
| A deadline becomes shorter | Review retry budgets and downstream latency separately from wire changes. |
| An index or migration changes | Review data preservation, rollout and rollback separately from the service API. |

Use `groot storage check` to validate the logical record, port, scope, key fields, physical representation, indexes and migration references when declared. This is a structural check. A real storage adapter still needs contract tests, concurrent writes and recovery exercises.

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
```

Save the workspace snapshot to compare services and their incoming links against a baseline.

```sh
groot workspace inspect --json > groot.workspace.json
groot diff --workspace --base groot.workspace.json --json
groot diff --workspace --base HEAD:groot.workspace.json --fail-on breaking
```

Workspace diffs match services by application name and qualify changed IDs with it. Output compatibility uses incoming links from the baseline, so relaxing a current consumer's accepted set does not erase a change for release candidates still using the old consumer contract.

Associate the [workspace schema](https://groot-docs.vercel.app/spec/workspace/v1/workspace.schema.json) with `groot.work.yaml` in your editor. Workspace graphs qualify local IDs with the application name. HTTP and MCP links require a published operation on the requested transport. Queue links require a declared channel and a matching event. A link addressed to a queue operation requires that event to name the operation as a consumer. Workspace checks reject unknown transports when the IR has no verification rules for them. When an incoming link declares `accepts`, all finite values in the target response or event payload must be accepted. A link without `accepts` carries no evidence about which values its consumer can handle. These checks use declared dependencies; arbitrary calls in application code are outside the graph.

[Public model](ir-v2.md) · [Generation workflow](planning.md) · [Verification](implementation.md)
