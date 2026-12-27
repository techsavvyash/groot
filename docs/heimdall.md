---
title: "08a · Heimdall access"
---

# Protect a service with Heimdall

In Books, a reviewer can preview an invoice and see the available payment plans. They also have the grant for the payment-plan tool. Should that tool appear in the reviewer's MCP client?

**Only if they can split a plan.** The tool calls two services. Groot checks its own permission and both service permissions before advertising it or running it. The HTTP invoice preview stays usable independently.

| Entry point | Permissions needed in this example |
| --- | --- |
| `POST /v1/invoices/preview` | `invoice.preview` |
| `GET /v1/payment-plans` | `plan.list` on the route and the listing service |
| `preview_payment_plan` | `plan.preview`, `invoice.preview` and `plan.split` |

These are example grants from the [Books test manifest](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/manifest.json). Your product owns the vocabulary, roles and memberships. The business code keeps its existing inputs and ports.

## Run the paired example

[Install the current toolkit](quickstart.md) and run the following from a matching Groot checkout. The TypeScript SDK requires Node.js 24 or newer. The exercise also uses Go 1.25+, npm and Python 3.9+.

```sh
python3 tests/heimdall/check.py --cli "$(command -v groot)" --installed
```

The [smoke test](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) creates fresh Go and Effect projects, adds the [official in-memory SDK fixtures](https://heimdall.techsavvyash.dev/sdk/testing) and launches the packaged services outside the source directories. It exercises HTTP, MCP over HTTP and stdio. It also tries a missing permission, a mismatched workspace, two sessions for the same user, and unavailable audit and permission services. To simulate revocation, the fixture allows discovery and then denies `plan.split` on the same MCP connection. The next call fails and the tool disappears from the next listing.

The TypeScript exercise adapts the SDK’s Promise-only test fixture to the scoped Effect interface. It checks that one client serves multiple requests, that shutdown releases it and that a startup failure releases resources without exposing the underlying error. The test needs no live identity system. Labels such as `owner` work only in the test fixtures.

With PostgreSQL server tools on your path, append `--postgres` to the command. This starts a temporary server on a private socket, applies the Books migration and tests each service with a read-only role. When the catalog becomes unavailable, an authorized caller sees `invoices.plan_store_unavailable`. Anonymous callers still receive 401 and callers without the grant still receive 403. The exercise verifies recovery on the same MCP session and removes the temporary database.

## Upgrade an existing application

Generated projects pin their runtime. Before adding the adapter, [update that runtime](quickstart.md#upgrade-a-pinned-runtime) with the current CLI. Review `groot runtime update --dry-run --json` and use the returned plan ID with `groot runtime update --expect ID`. Reinstall TypeScript dependencies with `npm ci`, then run `groot wire` and `groot check`.

If an older Go project constructs `access.Policy` using positional arguments, first change it to `access.Policy{Authenticate: authenticate, Authorize: authorize}`. The new runtime reserves a private field for request-scoped authorization. Existing keyed literals keep their callback behavior.

The runtime upgrade preserves application tests. If you started with an older Books template, compare your tests with the current [Go host test](https://github.com/techsavvyash/groot/blob/main/examples/books/go/cmd/service/books_test.go) or [TypeScript host test](https://github.com/techsavvyash/groot/blob/main/examples/books/typescript/test/host.test.mjs). The Go test must pass the application's access policy when building the host. Both clients need a test identity for protected requests.

## Map your operations

Start in an application directory with current wiring. For a fresh example, run `groot new books --template books --lang go` or use `--lang typescript`, then `cd books`.

```sh
groot wire
groot access heimdall --json
```

This prints a JSON object with an empty value for every operation Groot will check. It reads the native HTTP and MCP registrations and their composed dependencies without calling a sign-in service. An HTTP path, an OpenAPI operation ID and a public tool name can all change independently of a permission key.

Save the reviewed map at the path for your language. Use `internal/bootstrap/heimdall.permissions.json` in Go and `src/bootstrap/heimdall.permissions.json` in TypeScript. Books has five entries for three endpoints.

```json
{
  "operation:invoices/list-plans": "plan.list",
  "operation:invoices/plan-lister": "plan.list",
  "operation:invoices/plan-splitter": "plan.split",
  "operation:invoices/preview": "invoice.preview",
  "operation:invoices/preview-plan": "plan.preview"
}
```

Assign permissions deliberately. An operation with no mapping is denied. If two operations share one grant, both keys still appear in the file.

```sh
# Use src/bootstrap/heimdall.permissions.json for TypeScript.
MAP=internal/bootstrap/heimdall.permissions.json
groot access heimdall --check "$MAP" --json
groot access heimdall --check "$MAP" --manifest path/to/product.json --json
```

The first command checks the inventory, including duplicates, stale entries and invalid permission names. The second also checks membership in the `permissions` array of a Heimdall schema-version-1 product manifest. The SDK validates the rest of the product configuration and deployment binding. A valid mapping confers no grants on its own.

The conventional bootstrap file opts the project into **GRT307**. Groot checks for a recognized Heimdall policy and a complete map before `check`, `test`, `run`, `build` and promotion of a development revision. Use `groot explain GRT307` for the recovery steps. If the graph changed, run `groot wire`, review the inventory, then edit the file. The compiler checks the declaration and the inventory statically. It cannot prove that custom bootstrap code passes the file through unchanged. The examples below use the reviewed file directly.

## Supply the client

Use the [paired Heimdall SDK release](https://github.com/techsavvyash/heimdall/releases/tag/sdk/go/v0.6.1) and follow the [SDK setup guide](https://heimdall.techsavvyash.dev/sdk) to configure [bound sessions](https://heimdall.techsavvyash.dev/identity/sessions). Your product provides the deployment configuration, product manifest, session store and identity settings. It owns its database pool. In Go, initialize the client in your bootstrap package. In Effect, let the Groot host acquire and release the client. Keep provider secrets, session encryption keys and handles outside source control. Configure a trusted client ID and workspace for this policy. Replace `web` and `north` below with the values for your deployment.

For separate MCP credentials, add `MCPClientID: "tools"` in Go or `mcpClientId: "tools"` in TypeScript. This selects a second registered client for MCP over HTTP and stdio. HTTP keeps using `web`. Without the override, both transports use the default client. Groot chooses the client from its transport configuration. A caller cannot switch clients by supplying a header.

### Go

Add the [Go SDK](https://heimdall.techsavvyash.dev/sdk/go) to your service module.

```sh
go get github.com/techsavvyash/heimdall/sdk/go@v0.6.1
```

Create `internal/bootstrap/access.go`. This example assumes the bootstrap package already initializes `client` as a `*heimdall.Client` with bound sessions enabled.

```go
package bootstrap

import (
    _ "embed"
    "encoding/json"

    heimdallaccess "github.com/techsavvyash/groot/runtimes/go/access/heimdall"
)

//go:embed heimdall.permissions.json
var permissionsJSON []byte

func accessOptions() heimdallaccess.Options {
    opts := heimdallaccess.Options{ClientID: "web", Workspace: "north"}
    if err := json.Unmarshal(permissionsJSON, &opts.Permissions); err != nil {
        panic("invalid operation permission map")
    }
    return opts
}

var policy = heimdallaccess.Must(heimdallaccess.New(client, accessOptions()))
```

Add `Access: policy,` to the existing `groot.Application` in `internal/bootstrap/application.go`. Keep its modules and transports. Run `go mod tidy`. Invalid static options stop initialization with a fixed diagnostic. The adapter passes the same private SDK principal from `Authenticate` to each workspace `Require` call. A handler can read the verified subject and workspace through `access.PrincipalFrom(ctx)`.

### Effect TypeScript

Install the [0.6.1 release](https://github.com/techsavvyash/heimdall/releases/tag/sdk/go/v0.6.1) in the service and commit its lockfile. The SDK shares the application's Effect installation. Groot uses 4.2.2, which satisfies the SDK's peer range of `>=4.1.4 <4.3.0`.

```sh
npm install --strict-peer-deps --ignore-scripts https://github.com/techsavvyash/heimdall/releases/download/sdk/go/v0.6.1/techsavvyash-heimdall-sdk-0.6.1.tgz
npm ls effect
```

Enable `"resolveJsonModule": true` under `compilerOptions` in `tsconfig.json`. Have your product's `src/bootstrap/identity.ts` export the deployment and manifest as JSON strings and the [Effect SDK’s](https://heimdall.techsavvyash.dev/sdk/effect) `RuntimeOptions` with bound identity enabled. Keep the SDK and provider configuration in bootstrap.

Create `src/bootstrap/access.ts`.

```ts
import { Access } from "@groot/typescript-runtime"
import { makeHeimdall } from "@techsavvyash/heimdall-sdk/effect"
import { configJSON, manifestJSON, runtimeOptions } from "./identity.js"
import permissions from "./heimdall.permissions.json" with { type: "json" }

export const policy = Access.heimdallEffect(
  makeHeimdall(configJSON, manifestJSON, runtimeOptions),
  { clientId: "web", workspace: "north", permissions },
)
```

In `src/bootstrap/application.ts`, import `{ policy }` from `"./access.js"` and set `access: policy` in `Groot.application({...})`. Handlers can read the verified subject and workspace through `Access.Current`.

`makeHeimdall` describes how to acquire the client. Groot runs it once per host, resolves the configured workspace and shares the client across HTTP and MCP. Each request still checks its own session and permissions. Startup fails before serving if the SDK cannot initialize or has no bound authentication method. On shutdown, Groot closes the client's scope. The stdio host owns its own scope.

**Upgrading an existing application.** If your bootstrap already owns a Promise client, keep `Access.heimdall(client, options)`. It still forwards cancellation to the SDK. To move client ownership to Groot, pass the unexecuted `makeHeimdall(...)` Effect to `Access.heimdallEffect`. The permission map, handlers and business code stay the same.

## Verify before serving

```sh
groot wire
groot contracts export
groot check --json
groot build
```

Check in the bootstrap and mapping changes alongside the refreshed API documents. OpenAPI includes the bearer security scheme and public access errors. A protected host keeps the complete API inventory offline, including in development. Read `api/openapi.json` or run `groot openapi --json`. The static MCP catalog marks tools as requiring authorization. Live discovery filters that catalog for the caller. Contract generation and inspection do not initialize the SDK.

### Test a protected Books starter

Run `groot test` against an isolated test backend after exporting contracts. The starter first verifies that anonymous requests fail. It then uses two environment variables in the **test client**.

| Variable | Test identity |
| --- | --- |
| `BOOKS_TEST_HTTP_SESSION` | A session for the configured HTTP client with permission to preview invoices and list plans |
| `BOOKS_TEST_MCP_SESSION` | A session for the configured MCP client with permission to preview and split plans and preview invoices |

Use short-lived test sessions supplied by your test harness. Keep them out of shell history, committed files and production configuration. For a single client, the same eligible test session can supply both variables. The [paired exercise](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) uses fixture labels, checks the missing-session diagnostic and runs the native test suites before launching the packaged services. No session variables are needed for the default local-only starter.

## What happens on a request?

1. The trusted backend supplies `Authorization: Bearer <opaque Heimdall session handle>` over TLS. Keep browser sessions in the backend or a secure HttpOnly cookie. The Groot adapter reads the authorization header. A browser integration needs a trusted backend to bridge its session to this header. Never put handles in URLs, logs or a checked-in example.
2. Groot authenticates the handle against the configured client on each request. Provider access tokens, ID tokens and MCP session IDs cannot substitute for the handle. The adapter requests no idle renewal. The product owns sign-in, refresh and logout.
3. The configured workspace is authoritative. A conflicting, blank or repeated `X-Groot-Workspace` header is rejected. Heimdall checks [current workspace authority and the client's permissions](https://heimdall.techsavvyash.dev/access/permissions) for each required operation. A workspace grant alone cannot establish access to a particular invoice. Enforce record-specific rules in the relevant application operation.
4. Pass the verified subject and workspace needed for business rules through an application-owned input. The SDK actor and credentials stay private to the adapter.

| Outcome | HTTP response | MCP discovery after admission |
| --- | --- | --- |
| Absent or expired session | 401, `groot.unauthenticated`, bearer challenge | Authentication error |
| Missing grant or unmapped operation | 403, `groot.forbidden` | Tool omitted |
| Verification, audit or authorization unavailable | 503, `groot.access_unavailable` | Internal error, no partial tool list |

MCP calls repeat authorization even when the caller knows the tool name. A rejected tool call carries a bounded `groot.dev/code` in its error result. Go uses stateless MCP over HTTP. Effect binds the server-issued session ID to the original subject, workspace and credential. A different session handle, including one for the same person, must initialize a new MCP session. Unknown and expired IDs return 404. The host retains at most 10,000 bindings with a 30-minute idle limit.

**Stdio requires an explicit trusted credential source.** Supply `Options.StdioSession` in Go or `stdioSession` as an Effect in TypeScript. It resolves a handle per request. Without it, protected tool discovery and calls fail. Never derive that handle from tool arguments.

**Scope.** One policy binds one server-selected workspace and a trusted client per transport. The automatic inventory covers native HTTP and MCP registrations. For a custom transport, supply its operation mappings explicitly through the [access policy](hosting.md) and test its registration separately. The CLI declines to certify an incomplete custom-transport inventory. The adapter verifies existing human sessions. It does not host an OAuth authorization server or provision an identity deployment.

[Host lifecycle](hosting.md) · [Books Preview](books-preview.md) · [Verification](implementation.md)
