---
title: "Observability"
---

# Inspect a running operation

Use local observations to answer a small question first. Did my request reach the expected service? For a deployed application, connect OpenTelemetry providers at the host boundary.

## Watch a shipping quote

From the project root, start the [development server](development.md).

```sh
groot dev
```

In a second terminal in the **same project directory**, send a request and inspect the operation within a minute.

```sh
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
groot inspect service shipping/quote --live --json
```

Look for an HTTP completion under `operation:shipping/quote`. If the first report is empty, allow the development host a moment to publish its summary and repeat the inspection. Make an [MCP call](mcp.md#call-a-tool) and compare the transport counts for the same operation.

Without `--live`, `groot inspect service operation:shipping/quote` describes the declared operation. It can show a route even before any traffic arrives.

## Read the local window

The summary covers 60 seconds of completions. It groups requests by operation and transport and reports outcomes, latency estimates and bounded error codes. On the current CLI, `.groot/tmp/live.json` holds the local snapshot. [Cleanup](quickstart.md#project-files-and-cleanup) clears it after you stop the host.

Use the [observation schema](https://groot.techsavvyash.dev/spec/observations/v1/live.schema.json) for automation. A quiet window means no traffic was observed during the sample. Use `/readyz` for readiness.

## Connect OpenTelemetry

The host records a `groot.operation` span and a `groot.operation.duration` histogram observation in seconds for each completed operation. Group by `transport`, `operation.id` and `outcome`. For failures with a defined code, use `error.code` to identify the category.

| Outcome | Example |
| --- | --- |
| `success` | A quote was returned |
| `rejected` | An expected business conflict |
| `failed` | A required store was unavailable |

Install the application's tracer and meter providers in [the Go or Effect bootstrap](contracts.md#operation-telemetry). Choose and configure an exporter there. The CLI's local observations do not create an external telemetry backend.

Use [catalogue codes](errors.md) as dimensions. Keep customer identifiers, exception messages, credentials and complete request bodies out of metric labels. The [workflow example](contracts.md#follow-a-workflow-into-storage) shows how child spans connect an operation to a storage call.
