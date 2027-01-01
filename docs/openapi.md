---
title: "OpenAPI and contracts"
---

# Publish an API contract

Groot derives OpenAPI from the registered HTTP operations. The same application can also publish an MCP tool catalogue. Start with the [shipping quickstart](quickstart-go.md) or its [TypeScript equivalent](quickstart-typescript.md). You need no separate OpenAPI file to declare the route.

## Inspect before starting

Run these from the project root. No running server is required.

```sh
groot routes
groot openapi --json
groot mcp tools --json
```

In the OpenAPI document, follow `paths` → `/v1/shipping/quote` → `post`. Check the request body, the successful response and any referenced component schemas. For an environment-specific address, use `groot openapi --env test --json`.

| Change you need | Change it here |
| --- | --- |
| Path, method or operation name | [HTTP adapter](http.md#where-the-route-lives) |
| Required input or nested field | Go input type or Effect `Input` schema |
| Status and safe error details | [Error catalogue and operation declarations](errors.md) |
| Tool argument schema | [MCP adapter](mcp.md) |

## Read the running contract

With `groot dev` running, use another terminal.

```sh
curl -fsS http://127.0.0.1:8080/openapi.json
```

The CLI is useful when reviewing a proposed revision. The endpoint shows what the active HTTP host serves. After an unsuccessful [development reload](development.md), the active host can still be serving the previous revision.

## Track a contract

Write reviewable snapshots to the project.

```sh
groot wire
groot contracts export
groot contracts check
```

| File | Review |
| --- | --- |
| `api/openapi.json` | HTTP paths, parameters, request and response schemas |
| `api/mcp.json` | Tool names, descriptions, input and output schemas |

Commit the pair with the implementation. `groot contracts check` compares the files with a fresh export and fails if either is missing or stale. In CI, run the check before any export command can rewrite the evidence.

## Change an existing API

For an intentional change, run `groot contracts export` and inspect `git diff -- api`. An up-to-date snapshot can still describe a breaking change. Use [compatibility checks](queries.md#review-compatibility) to compare the project with a reviewed baseline.

The Go exporter compiles and runs registration code. Keep registration free of network calls and database work. [Contract details](contracts.md) covers schema limitations, failure categories and telemetry.
