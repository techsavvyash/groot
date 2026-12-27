---
title: "08 · Host a service"
---

# Host access and lifecycle

The [quickstart](quickstart.md) creates an application with a shared service graph and declared HTTP and MCP transports. The deployment profile in `groot.yaml` can disable a declared transport. `GROOT_HTTP_ENABLED` and `GROOT_MCP_ENABLED` override those settings for a launched process. The runtime validates settings before it acquires providers. Enabling a transport absent from the application declaration fails startup. Groot constructs the providers reachable from active hosts and resolves their registrations.

```sh
groot wire
groot check
groot run --transport http,mcp
groot run --transport mcp --mcp-mode stdio
```

`groot dev` accepts the same transport and MCP mode flags. Stdio uses newline-delimited MCP messages on standard input and output. It does not start the HTTP listener. For a directly launched artifact, `GROOT_MCP_STDIO=true` selects stdio and requires MCP to be enabled. Use `GROOT_ADDR=127.0.0.1:8080` to select a listener address for HTTP mode. The [launch tests](https://github.com/techsavvyash/groot/blob/main/internal/cli/launch_test.go) cover the CLI overrides and the [live acceptance tests](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/live_test.go) exercise stdio.

## Access policies

For first-party authentication and authorization, [connect Heimdall](heimdall.md). The paired Books walkthrough shows which operations need grants, how to bind a verified session and how to check the permission map before deploying. The callback API below also supports other identity providers.

The Heimdall permission map covers HTTP, MCP and custom routes. To expose an anonymous operation, give that operation and each dependency it calls an explicit [`@public` mapping](heimdall.md#let-an-operation-run-without-a-session). For a custom route, register the operation with a literal ID in Go `host.Handle` or TypeScript `Custom.authorized`. Inspect the resulting inventory with `groot access heimdall --json`. Use the [transport settings](heimdall.md#configure-browser-and-hosted-mcp-access) to opt into cookie sessions, request-selected workspaces or hosted MCP authorization.

Without an access policy, the hosts accept direct loopback traffic under their local request checks. A wildcard or non-loopback listener requires a policy. Forwarding headers do not establish identity. An authenticator must verify the requested workspace before returning it as part of a principal. Authorizers receive stable IDs such as `operation:shipping/quote`.

A composed handler needs permission for its own operation and for every service operation it uses. Suppose `shipping/preview` is another port implemented by `Quote`. A handler using `Preview` must still check `operation:shipping/quote`. An explicit alias such as `type Preview interface { Quote }` in Go follows the underlying operation. Two independently declared capabilities can have separate permissions even when one provider implements both. The generated registration deduplicates repeated checks. In Go, retain `groot.dev/operationId` and the inline `groot.dev/uses` list when editing protected registrations. `groot explain GRT305` describes a missing or unverifiable dependency. The [acceptance test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/access_test.go) tries identities with different grants against the same handlers.

In Go, add the application-owned callbacks to `internal/bootstrap/application.go` and retain the generated module and transport declarations. The callback signatures are defined by [access.Policy](https://github.com/techsavvyash/groot/blob/main/runtimes/go/access/access.go).

```go
var policy = access.Policy{
    Authenticate: authenticate,
    Authorize: authorize,
}

var Application = groot.Application{
    Name: "shipping",
    Modules: groot.Modules(shipping.Module),
    Transports: Transports,
    Access: &policy,
}
```

`authenticate` returns a verified `access.Principal`, `access.ErrUnauthenticated` for rejected credentials, or another error for an unavailable verifier. `authorize` returns a boolean and an error. Obtain the verified principal in an adapter with `access.PrincipalFrom(ctx)` and pass the relevant identity into the application input.

In TypeScript, add the policy to `src/bootstrap/application.ts` and keep the generated imports and module list. The application supplies `authenticate` and `authorize` as functions returning Effects.

```ts
import { Groot } from "@groot/typescript-runtime"
import { authenticate, authorize } from "./access.js"
import { Transports } from "./transports.js"
import { Module as ShippingModule } from "../modules/shipping/module.js"

export const Application = Groot.application({
  name: "shipping",
  modules: [ShippingModule],
  transports: Transports,
  access: { authenticate, authorize },
})
```

The [TypeScript policy interface](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/src/access.ts) defines the credential and principal types. An invalid identity produces `groot.unauthenticated`, a denied operation produces `groot.forbidden`, and an unavailable policy produces `groot.access_unavailable`. Responses do not include credential values or callback errors.

MCP discovery filters tools by operation permission. A composed operation also checks its declared inbound dependencies, so access to a comparison does not implicitly grant access to its underlying capabilities. Stdio passes an empty credential envelope with transport `mcp-stdio`. A policy can authenticate that transport using application-owned configuration. Handlers can use the verified subject and workspace in both request and stdio modes. The [access acceptance test](https://github.com/techsavvyash/groot/blob/main/tests/acceptance/access_test.go) exercises HTTP, MCP discovery, direct calls to hidden tools and verification failures.

## Use a separate browser origin

Suppose `https://books.example.test` calls `https://api.example.test`. Enable CORS in the application bootstrap and keep the existing access policy. Groot handles preflight before authentication and capacity checks. A browser on the allowed origin can read the response to a failed request, including the host's `401`, `403`, `413` and `429`. Preflight still works when every request slot is busy.

These examples also install a small response-header middleware. That part is optional. Omit the middleware field if you only need CORS.

### Go

Import `net/http` and `time` in `internal/bootstrap/application.go`. Keep the service's name, modules, transports and access policy. Add these fields to its `groot.Application` literal.

```go
CORS: &groot.CORS{
    AllowedOrigins:   []string{"https://books.example.test"},
    AllowedMethods:   []string{"GET", "POST"},
    ExposedHeaders:   []string{"WWW-Authenticate", "X-Books-Host"},
    AllowCredentials: true,
    MaxAge:           10 * time.Minute,
},
HTTPMiddleware: []func(http.Handler) http.Handler{
    func(next http.Handler) http.Handler {
        return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
            w.Header().Set("X-Books-Host", "active")
            next.ServeHTTP(w, r)
        })
    },
},
```

### Effect TypeScript

In `src/bootstrap/application.ts`, add the following declarations. Pass `cors` and `httpMiddleware` alongside the existing fields of `Groot.application({ … })`.

```ts
import { Effect } from "effect"
import { HttpMiddleware, HttpServerResponse } from "effect/http"

const cors = {
  allowedOrigins: ["https://books.example.test"],
  allowedMethods: ["GET", "POST"],
  exposedHeaders: ["WWW-Authenticate", "X-Books-Host"],
  allowCredentials: true,
  maxAgeSeconds: 600,
}

const httpMiddleware = [
  HttpMiddleware.make(app => Effect.map(app, response =>
    HttpServerResponse.setHeader(response, "x-books-host", "active")
  )),
]
```

Run `groot wire`, `groot check` and `groot run`. For a Books service with the settings above, send a preflight without any session.

```sh
curl -i -X OPTIONS http://127.0.0.1:8080/v1/invoices/preview \
  -H 'Origin: https://books.example.test' \
  -H 'Access-Control-Request-Method: POST' \
  -H 'Access-Control-Request-Headers: content-type,authorization'
```

Expect `204` with the exact origin, allowed method and requested headers. An unlisted origin, method or header fails the preflight with `403` and no permission to read the response. The [Books host test](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) exercises this with both generated applications.

### Browser and middleware behavior

- CORS is off by default. List exact HTTPS origins without a path or trailing slash. Wildcards are rejected. Outside production you may also list an HTTP loopback origin such as `http://localhost:5173`. The development proxy switches the origin list when a healthy revision takes over. Its listener stays on loopback.
- The default methods are `GET`, `HEAD`, `POST`, `PUT`, `PATCH` and `DELETE`. The default request headers are `Authorization`, `Content-Type` and `X-Groot-Workspace`. `AllowedHeaders` or `allowedHeaders` replaces this list. An empty list permits no extra request headers. The optional preflight cache duration is at most 24 hours.
- Browser credentials are off by default. For a [Heimdall cookie](heimdall.md#sign-in-refresh-and-log-out), also list the front end under `sessionCookie.origins` and send `credentials: "include"` in `fetch`. The cookie rules still reject cross-site requests. The two HTTPS subdomains above are different origins on the same site. See the [Fetch standard on CORS credentials](https://fetch.spec.whatwg.org/#cors-protocol-and-credentials).
- The built-in policy handles registered HTTP and custom routes. Use `Custom.authorized` for a declared Effect route. An opaque custom layer supplies no route inventory. Management endpoints and MCP keep their own behavior, including public, credential-free OAuth discovery.
- Built-in CORS runs first and answers preflight directly. For ordinary requests, the first middleware listed wraps the rest, followed by host admission, authentication and the handler. Use middleware for work such as tracing or response headers. Keep it lightweight, and leave authorization and body parsing to the host and adapters. A middleware that ends a request itself is responsible for that response.

## Set limits per route

A bill attachment can have a larger request body and a longer deadline while ordinary JSON requests keep tighter budgets. Add `Limits` to the Go application or `limits` to the Effect application. Use the exact HTTP method and registered path template. The examples assume you have already registered the attachment endpoint.

```go
Limits: groot.Limits{
    BodyBytes:      256 << 10,
    RequestTimeout: 5 * time.Second,
    HTTPRoutes: map[string]groot.RequestLimits{
        "POST /v1/bills/{id}/attachments": {
            BodyBytes:      8 << 20,
            RequestTimeout: 45 * time.Second,
        },
    },
},
```

```ts
const limits = {
  bodyBytes: 256 << 10,
  requestTimeoutMs: 5_000,
  httpRoutes: {
    "POST /v1/bills/:id/attachments": {
      bodyBytes: 8 << 20,
      requestTimeoutMs: 45_000,
    },
  },
}
```

By default the host admits up to 1 MiB per request and sets a 30-second deadline. A route inherits every omitted field. Go also treats a zero field as inherited. In TypeScript, supply a positive integer or omit the field. Each body limit includes the exact boundary and applies to chunked uploads too. A multipart request includes its envelope. Allow space for that overhead.

With HTTP enabled, a key that matches no registered route stops startup. A literal path, a path with parameters and another method on the same path can have distinct budgets. Query strings and user-supplied IDs never become configuration keys. Concurrency stays service-wide. The web overrides leave MCP limits unchanged.

Groot buffers admitted bodies, so consider upload concurrency when choosing a limit. In Go, propagate the request context to work that must stop at the deadline. Effect interrupts timed-out work. A client sending a stalled upload can see a closed connection. For a manually grouped Huma operation, set its native `MaxBodyBytes` above the inclusive Groot limit if the group would cap it. Groot reports that conflict at startup. Generated Go routes need only the Groot setting.

## Readiness and shutdown

`GET /healthz` reports liveness. `GET /readyz` reports readiness and returns 503 while draining or when a readiness check fails. These GET probes do not require business authentication. The host reserves `/healthz`, `/readyz`, `/docs`, `/openapi.json`, `/mcp` and their subpaths. Choose a separate business path if `groot check` reports `GRT306`.

For HTTP development, `groot dev` keeps the previous process serving requests while it checks and builds the next revision. The proxy switches only after the candidate returns 200 from `/readyz`. A failed build, a startup error or a failed readiness check leaves the previous process in service.

Go applications set `Readiness` to `[]groot.ReadyCheck` and configure `groot.Limits` on `Application`. The limits include `BodyBytes`, `Concurrent`, `RequestTimeout`, `ReadyTimeout` and `DrainTimeout`. TypeScript applications set `readiness` to Effect checks and use `limits` with `bodyBytes`, `concurrent`, `requestTimeoutMs`, `readyTimeoutMs` and `drainTimeoutMs`. Readiness responses omit underlying dependency errors. See the [Go limits](https://github.com/techsavvyash/groot/blob/main/runtimes/go/admission.go) and [TypeScript limits](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/src/access.ts).

On termination, the host begins draining and gives active operations the configured grace period. Remaining requests are cancelled at the deadline. Propagate the request context or Effect interruption through database and client calls. The [TypeScript host tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/host.test.ts) cover a completing write and an operation that exceeds the drain window.

Production mode disables the built-in HTTP schema endpoint. The Go host also disables documentation endpoints when an access policy is installed. Export contracts offline when live documentation is unavailable. See [contracts and telemetry](contracts.md).

## Additional transports

Go applications declare custom hosts in `internal/bootstrap/transports.go`. A custom route supplies its operation ID and handler. A lifecycle callback can acquire resources and return cleanup. Retain the application's existing HTTP and MCP declarations when adding the custom transport.

```go
var Transports = groot.Transports(
    httpx.Transport(),
    mcpx.Transport(),
    transport.Custom("events", mountEvents).WithLifecycle(startEvents),
)

func mountEvents(host transport.Host) error {
    return host.Handle("GET /events", "operation:shipping/events", eventsHandler)
}

func startEvents(ctx context.Context) (func(), error) {
    return openEventResources(ctx)
}
```

The application supplies `eventsHandler` and `openEventResources`. The [custom transport generator test](https://github.com/techsavvyash/groot/blob/main/backends/go/generators/custom_transport_test.go) contains a complete runnable example.

TypeScript applications can use `Custom.authorized` in `src/bootstrap/transports.ts`. Each route declares its operation ID and any dependent operation IDs. Its handler returns an Effect of an HTTP response. Supply the generated registration arrays alongside the custom declaration.

```ts
import { Effect } from "effect"
import { HttpServerResponse } from "effect/http"
import { Custom, Groot, Http, Mcp } from "@groot/typescript-runtime"

export const Transports = Groot.transports(
  Http.transport(),
  Mcp.transport(),
  Custom.authorized("events", [{
    method: "GET",
    path: "/events",
    operation: "operation:shipping/events",
    handler: Effect.succeed(HttpServerResponse.text("ready")),
  }]),
)
```

An application that already declares HTTP or MCP registrations must preserve them in `Http.transport(...)` and `Mcp.transport(...)`. A raw custom Effect layer cannot participate in a configured access policy. See the [custom transport API](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/src/transports.ts) and [access tests](https://github.com/techsavvyash/groot/blob/main/runtimes/typescript/test/access.test.ts).

[Configuration](configuration.md) · [Contracts and telemetry](contracts.md) · [Implementation evidence](implementation.md)
