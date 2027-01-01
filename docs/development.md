---
title: "Development server"
---

# Run a local service

Run commands from the directory containing `groot.yaml`. Use `groot dev` while editing and `groot run` when you want to start the current application once. Both use the project's transport declarations and configuration.

## Start a development session

```sh
groot dev
```

The default HTTP address is `127.0.0.1:8080`. In another terminal, check the host.

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

Health tells you that the process answers. Readiness also checks declared dependencies. A service can be alive while a required dependency is unavailable.

## Edit and reload

In the shipping quickstart, change the price in `internal/shipping/app/quote.go` or `src/modules/shipping/app/quote.ts` and save. The development supervisor builds a candidate separately. Once the candidate is ready it receives the traffic at the original address.

If compilation or readiness fails, the previous healthy revision keeps answering. Watch the first terminal for the failed candidate, fix it and save again. Receiving an HTTP 200 alone does not tell you whether the edit went live.

Run `groot wire` before committing changes to the graph. The development build can prepare wiring privately. [Inspect recent calls](telemetry.md) while the server is running.

## Choose an address or transport

Stop the previous command with **Ctrl+C**. Choose one of the following launch modes.

| Goal | Command |
| --- | --- |
| Use another port | `GROOT_ADDR=127.0.0.1:8081 groot dev` |
| Serve HTTP routes only | `groot dev --transport http` |
| Serve MCP over HTTP | `groot run --transport mcp --mcp-mode http` |
| Serve both on the same listener | `groot run --transport http,mcp` |
| Let a local MCP client launch the process | `groot run --transport mcp --mcp-mode stdio` |

Stdio uses standard input and output and opens no HTTP listener. A launch flag can only select transports declared by the application. Configure [access](hosting.md#access-policies) before exposing a host beyond loopback.

## Stop and clean

After stopping the development process, use the [current CLI](quickstart.md#using-go) to check what it can remove.

```sh
groot clean --dry-run
groot clean
```

This clears the project's temporary workspace, including local observations. Your service, tracked generator state, pinned runtime and `dist/app/` stay in place. See [project structure](project-layout.md) for the boundary.
