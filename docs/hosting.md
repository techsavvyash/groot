---
title: "18 · Host a service"
---

# Configure access and lifecycle

Start with the [shipping service](quickstart.md). A new service listens on loopback. HTTP, MCP and any additional hosts share one application graph. The application chooses which hosts can run. Deployment settings can then turn a declared host off.

## Go application

Edit `internal/bootstrap/application.go`. Keep the existing name, module imports and declarations. Add policy callbacks and dependency checks in the bootstrap package. Import the runtime as `groot`, its `access` subpackage and `time`.

```go
var policy = access.Policy{
    Authenticate: authenticate,
    Authorize:    authorize,
}

var Application = groot.Application{
    Name:       "shipping",
    Modules:    groot.Modules(shipping.Module),
    Transports: Transports,
    Access:     &policy,
    Readiness:  []groot.ReadyCheck{checkDependencies},
    Limits: groot.Limits{
        BodyBytes:      1 << 20,
        Concurrent:     128,
        RequestTimeout: 30 * time.Second,
        ReadyTimeout:   time.Second,
        DrainTimeout:   10 * time.Second,
    },
}
```

This template names three functions the application supplies. The values shown for the limits are also the defaults. Zero selects a default. Negative limits fail at startup.

| Callback signature | Responsibility |
| --- | --- |
| `authenticate(context.Context, access.Credentials) (access.Principal, error)` | Verify credentials and the requested workspace. Return a verified subject and workspace, `access.ErrUnauthenticated` for invalid credentials or another error when verification is unavailable. |
| `authorize(context.Context, access.Principal, string) (bool, error)` | Evaluate one stable operation ID. A denial returns false. An unavailable policy dependency returns an error. |
| `checkDependencies(context.Context) error` | Probe a dependency required for active traffic. Honor the supplied deadline. |

The runtime requires both policy functions when `Access` is set. The default without a policy accepts direct local requests only. A non-loopback listener requires a policy. The development proxy reserves its loopback address before starting the service and rejects requests with forwarding headers. Production mode disables interactive docs and the HTTP schema. A Go service with an explicit access policy also disables those routes. Use `groot contracts export` to review the full contract offline.

Use `access.PrincipalFrom(ctx)` in the inbound adapter and pass the verified identity into the application's input type. Treat the workspace in credentials as a request to verify. The application must decide whether that identity may act on the specific record, including when replaying a previous command. Keep credentials and runtime types out of domain packages.

## Protect a composed operation

```sh
groot generate service shipping/tax
groot generate http shipping/compare --uses Quote,Tax
groot generate mcp shipping/compare --uses Quote,Tax
groot wire
groot check
groot build
```

A caller needs access to the comparison operation and both underlying capabilities. The public comparison route and tool do not create a public tax endpoint.

| Permission set | HTTP quote | HTTP compare | MCP discovery and call |
| --- | --- | --- | --- |
| Missing identity | 401 | 401 | Authentication required |
| Quote and Compare | 200 | 403 | Quote visible, Compare hidden and denied on direct call |
| Quote, Compare and Tax | 200 | 200 | Both tools visible and callable |

The [generated application test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/access_test.go) builds the service and runs the packaged binary with a test-only policy. It exercises both clients, an outage in identity verification, direct invocation of a hidden tool and the production documentation defaults.

## Readiness and shutdown

Use `GET /healthz` to check that the process is serving. Use `GET /readyz` to decide whether to send traffic to this instance. These GET probes bypass the business access policy. Readiness returns 503 while draining or when a check fails. Neither endpoint returns the underlying dependency error.

On shutdown the server stops accepting new work and gives active operations a grace period. An operation should propagate its context to every query and downstream call. At the drain deadline the runtime cancels remaining requests. Release acquired resources on the generated cleanup path. See the [operation telemetry guide](contracts.md) for metric and span behavior.

## Add an HTTP-based transport in Go

Use a named declaration in `internal/bootstrap/transports.go`. This example adds a third protocol over the same listener. The operation ID participates in authorization and telemetry. Supply the adapter's handler and a startup callback in the bootstrap package.

```go
var Transports = groot.Transports(
    httpx.Transport(),
    mcpx.Transport(),
    transport.Custom("events", mountEvents).WithLifecycle(startEvents),
)

func mountEvents(host transport.Host) error {
    return host.Handle("POST /events", "operation:shipping/events", eventsHandler)
}

func startEvents(ctx context.Context) (func(), error) {
    return openEventResources(ctx)
}
```

The mount hook registers handlers. The lifecycle hook returns cleanup for the resources it acquires. The [custom transport test](https://github.com/techsavvyash/groot/blob/main/backends/go/generators/custom_transport_test.go) runs the third transport by itself and verifies cleanup on termination. Custom registrations can contain arbitrary Go code. The compiler marks their native route analysis incomplete. A custom route needs its own protocol documentation.

[Generate a feature](generation.md) · [Configuration](configuration.md) · [Acceptance checklist](implementation.md)
