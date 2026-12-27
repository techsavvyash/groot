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
python3 tests/heimdall/check.py --cli "$(command -v groot)" --installed --transport-options
```

The [smoke test](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) creates fresh Go and Effect projects, adds the [official in-memory SDK fixtures](https://heimdall.techsavvyash.dev/sdk/testing) and launches the packaged services outside the source directories. It exercises HTTP, MCP over HTTP and stdio. It also tries a missing permission, a mismatched workspace, two sessions for the same user, and unavailable audit and permission services. To simulate revocation, the fixture allows discovery and then denies `plan.split` on the same MCP connection. The next call fails and the tool disappears from the next listing.

The `--transport-options` pass adds a public preview, a protected composed route, a browser cookie, two workspaces and an MCP resource on one listener. A [local HTTPS test server](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/testdata/introspect.go) answers introspection requests from the same verifier used in production. One grant is deliberately narrower than the account’s workspace role. The test also revokes a token on an open MCP connection while the linked Heimdall session remains active.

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

This prints a JSON object with an empty value for every operation Groot will check. It reads native HTTP and MCP registrations, their composed dependencies and supported custom route declarations without calling a sign-in service. An HTTP path, an OpenAPI operation ID and a public tool name can all change independently of a permission key.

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

The first command checks the inventory, including duplicates, stale entries and invalid permission names. The second also checks every real permission name against the `permissions` array of a Heimdall schema-version-1 product manifest. The reserved `@public` value is exempt from this membership check. The SDK validates the rest of the product configuration and deployment binding. A valid mapping confers no grants on its own.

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

Add `Access: policy,` to the existing `groot.Application` in `internal/bootstrap/application.go`. Keep its modules and transports. Run `go mod tidy`. Invalid static options stop initialization with a fixed diagnostic. The adapter passes the same request-scoped SDK principal from `Authenticate` to each workspace `Require` call. A handler can read the verified subject and workspace through `access.PrincipalFrom(ctx)`.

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

## Let an operation run without a session

Use `@public` in the reviewed permission map. Keep the usual permission names on protected operations. Here is an excerpt for a Books service with a browser UI, shared invoices and a custom webhook.

```json
{
  "operation:identity/sign-in": "@public",
  "operation:identity/refresh": "@public",
  "operation:invoices/open-share": "@public",
  "operation:events/whatsapp": "@public",
  "operation:invoices/edit": "invoice.edit"
}
```

The CLI prints empty placeholders for new operations. An empty value fails review. The literal `public` is an ordinary permission name. Only `@public` bypasses the session requirement. In code, use `heimdallaccess.Public` or `Access.Public`.

An HTTP route or MCP tool is anonymous only when **its own operation and every dependency it uses** are public. If `preview-plan` is public and `plan-splitter` requires `plan.split`, Groot still checks the caller before entering that handler. Two transports can compose different dependencies. Give two entry points distinct operation IDs when they need different grants for the same underlying logic.

Public handlers receive no actor, even when called by a signed-in user. A public route still has an application-level contract. Validate the share token and its expiry, verify the webhook signature over the original bytes, and enforce replay protection before processing an event. A [custom transport](hosting.md) can expose the raw request for signature verification. Use a literal operation ID on Go `host.Handle` calls or Effect `Custom.authorized` routes so the CLI can check coverage without running the mount.

## Configure browser and hosted MCP access

The default policy accepts a bearer session for a fixed workspace. Add `heimdall.transport.json` beside `heimdall.permissions.json` in `internal/bootstrap` (Go) or `src/bootstrap` (Effect). This example turns on all three options. Omit any unused section. Keep client secrets, bearer tokens and session handles out of both files.

```json
{
  "sessionCookie": {
    "name": "__Host-books",
    "origins": ["https://books.example.test"]
  },
  "workspaceFromRequest": true,
  "mcpResource": {
    "resource": "https://books.example.test/mcp",
    "authorizationServers": ["https://identity.example.test"],
    "scopesSupported": ["books.read", "books.split"]
  }
}
```

The CLI reads these public settings during contract export. Your bootstrap loads the same file into the policy. For cookies and workspace selection alone, omit `mcpResource` and the token verifier.

In Go, add a second embedded variable in `access.go` and call `configureTransport(&opts)` before returning `opts` in `accessOptions`. This example assumes an application function called `verifyMCPToken`, described below.

```go
//go:embed heimdall.transport.json
var transportJSON []byte

func configureTransport(opts *heimdallaccess.Options) {
    if err := json.Unmarshal(transportJSON, opts); err != nil {
        panic("invalid Heimdall transport options")
    }
    if opts.MCPResource != nil {
        opts.MCPClientID = "tools"
        opts.VerifyMCPToken = verifyMCPToken
    }
}
```

In TypeScript, extend the options passed to `Access.heimdallEffect`. The example assumes the same `makeHeimdall` and `permissions` imports as the minimal setup.

```ts
import transport from "./heimdall.transport.json" with { type: "json" }
import { verifyMcpToken } from "./oauth.js"

export const policy = Access.heimdallEffect(
  makeHeimdall(configJSON, manifestJSON, runtimeOptions),
  { clientId: "web", mcpClientId: "tools", workspace: "north",
    permissions, ...transport, verifyMcpToken },
)
```

### Sign in, refresh and log out

The HTTP adapter accepts one named cookie or one bearer credential. Both use the same bound-session checks. A duplicate session cookie or a cookie plus an authorization header returns 401. Browser cookies never authenticate `/mcp`.

For a web app at `https://books.example.test` and an API at `https://api.example.test`, enable [host CORS](hosting.md#use-a-separate-browser-origin) with the front-end origin and credentials. Keep that origin in `sessionCookie.origins` too. The browser can then send the host-only cookie to the API with `credentials: "include"` and read authentication errors. CORS and session validation are separate checks.

The helpers set a host-only `HttpOnly`, `Secure` cookie with `SameSite=Lax` and `Path=/`. Cookie writes and unsafe cookie-authenticated requests require an exact configured HTTPS `Origin`. A missing origin is accepted for read-only requests. Cross-site fetches with cookies are rejected. Use [OWASP’s CSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html) when designing the rest of your browser flow.

| Handler step | Go | Effect TypeScript |
| --- | --- | --- |
| Read a presented handle for refresh or logout | `handle, ok := access.SessionCookieHandle(ctx)` | `const handle = yield* Access.sessionCookieHandle` |
| Set the handle issued after successful sign-in or rotation | `cookie, err := access.NewSessionCookie(ctx, handle)` | `yield* Access.setSessionCookie(handle)` |
| Clear the browser cookie after server-side logout | `cookie, err := access.NewSessionCookie(ctx, "")` | `yield* Access.setSessionCookie("")` |

In a Go Huma output struct, declare a string field with the tag `header:"Set-Cookie"` and assign `cookie.String()` after checking the error. For a raw HTTP response, use `http.SetCookie(w, cookie)`. Effect adds the response header on success. A handle presented on a public refresh route is **unverified**. Validate and rotate it through your session service. A cleared browser cookie alone leaves a server-side session active.

### Select a workspace per request

With `workspaceFromRequest` enabled, a caller can select a workspace with `X-Groot-Workspace: south`. Heimdall still checks the bound actor’s grant in `south`. The configured workspace is the default when the header is absent. Omit that default to require an explicit selection. In this mode a verified MCP grant can supply its linked workspace for an assistant that sends no workspace header.

With the option disabled, a conflicting header is forbidden. Blank, repeated or malformed workspace selections fail on protected requests. An OAuth caller cannot switch away from the linked workspace. Scope repository queries, cache keys and record ownership checks to the **verified** workspace. Tenant membership alone never establishes authority over an individual invoice.

### Call Heimdall as the signed-in person

Use the original SDK principal and its issuing client inside the inbound adapter. Reading a principal performs no second authentication. For example, a screen-permission endpoint can request the caller’s current permissions.

```go
func screenPermissions(ctx context.Context, client *heimdall.Client) ([]string, error) {
    actor, ok := heimdallaccess.PrincipalFrom(ctx)
    if !ok {
        return nil, access.ErrUnauthenticated
    }
    principal, _ := access.PrincipalFrom(ctx)
    return client.Tenant(principal.Workspace).Permissions(ctx, actor)
}
```

Here `client` is the same `*heimdall.Client` used in `heimdallaccess.New`. Import `access` from `github.com/techsavvyash/groot/runtimes/go/access` and the SDK from `github.com/techsavvyash/heimdall/sdk/go`.

```ts
import { Effect } from "effect"
import { Access } from "@groot/typescript-runtime"
import type { EffectHeimdall, Principal } from "@techsavvyash/heimdall-sdk/effect"

export const screenPermissions = Effect.gen(function* () {
  const { actor, client, workspace } =
    yield* Access.currentHeimdall<Principal, EffectHeimdall>()
  const tenant = yield* client.tenant(workspace)
  return yield* tenant.permissions(actor)
})
```

Keep the SDK actor inside the request that established it. Pass only the identifiers and business inputs needed by the application. In a public operation the Go lookup reports `false` and the Effect lookup fails with `Access.Unauthenticated`.

## Connect a hosted MCP assistant

A hosted client first needs to find the authorization server. With `mcpResource` configured, Groot answers an unauthenticated request for protected MCP access with the following challenge.

```http
HTTP/1.1 401 Unauthorized
WWW-Authenticate: Bearer resource_metadata="https://books.example.test/.well-known/oauth-protected-resource/mcp"
```

The public metadata endpoint advertises the configured resource, authorization servers, supported scopes and the header bearer method. It supports `GET` and `OPTIONS`. Neither `Host` nor proxy headers determine the metadata URL. With a mix of public and protected tools an anonymous caller can discover the public subset. A direct call to a protected tool still receives the challenge.

The [MCP authorization flow](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization) uses [RFC 9728 discovery](https://www.rfc-editor.org/rfc/rfc9728.html). Your authorization server handles interactive sign-in, consent and token issuance. Configure `mcpResource` and a verifier together. Groot rejects an incomplete pair at startup.

### Use token introspection

For providers that support [RFC 7662](https://www.rfc-editor.org/rfc/rfc7662.html), use the built-in introspector. Give it a trusted HTTPS endpoint, the resource server’s Basic credentials, the OAuth client IDs allowed to call Books and an explicit scope-to-permission mapping. Load credentials from your deployment’s secret store.

In Go, replace the `opts.VerifyMCPToken = verifyMCPToken` assignment in `configureTransport` with the following. The resource client credentials and `linkAccount` are application inputs.

```go
verify, err := heimdallaccess.NewMCPIntrospector(*opts.MCPResource,
    heimdallaccess.MCPIntrospection{
        Issuer: "https://identity.example.test",
        Endpoint: "https://identity.example.test/introspect",
        ClientID: resourceClientID, ClientSecret: resourceClientSecret,
        AllowedClients: []string{"books-assistant"},
        ScopePermissions: map[string][]string{
            "books.read": {"invoice.preview", "plan.preview", "plan.list"},
            "books.split": {"plan.split"},
        },
    }, linkAccount)
if err != nil {
    panic("invalid MCP introspection configuration")
}
opts.VerifyMCPToken = verify
```

In Effect, create `src/bootstrap/oauth.ts` with the same mapping.

```ts
import { Access } from "@groot/typescript-runtime"
import settings from "./heimdall.transport.json" with { type: "json" }
import { linkAccount, resourceClientId, resourceClientSecret } from "./identity.js"

export const verifyMcpToken = Access.mcpIntrospector(settings.mcpResource, {
  issuer: "https://identity.example.test",
  endpoint: "https://identity.example.test/introspect",
  clientId: resourceClientId,
  clientSecret: resourceClientSecret,
  allowedClients: ["books-assistant"],
  scopePermissions: {
    "books.read": ["invoice.preview", "plan.preview", "plan.list"],
    "books.split": ["plan.split"],
  },
}, linkAccount)
```

Groot checks the token on every request. This integration requires `active: true`, the expected `iss`, an `aud` containing the exact resource URL, a nonempty `sub`, an allowed `client_id`, `token_type: Bearer` and a future integer `exp`. It also checks `iat` and `nbf` if supplied. This profile rejects sender-constrained tokens and non-access `token_use` values. It follows no redirects and bounds the introspection response to 64 KiB with a five-second timeout.

**Your application owns the account link.** Resolve the verified OAuth identity to an explicitly linked, live Heimdall session for the MCP client. Use the external issuer, subject and client ID to look up the link and recheck that it is active.

| Language | Account lookup |
| --- | --- |
| Go | `func(context.Context, heimdallaccess.OAuthIdentity) (heimdallaccess.LinkedSession, error)` |
| Effect | `(identity: Access.OAuthIdentity) => Effect.Effect<Access.LinkedSession, unknown>` |

Return the linked Heimdall session handle, issuer, subject and workspace. A missing link should fail with `access.ErrUnauthenticated` or `new Access.Unauthenticated()`. The bound SDK then verifies the session, the issuing account and the client. Each protected operation requires both a permission from the external grant and live authorization in that workspace. An assistant with only `books.read` cannot run the payment split, even if the account belongs to an owner.

If the provider uses another token format, implement `VerifyMCPToken` or `verifyMcpToken` directly. Verify the grant’s issuer, audience, authorized client, lifetime, revocation state and scopes, then return an `MCPGrant` with the linked account and the permissions those scopes allow. Never pass the external token through as the session handle. The bound Heimdall 0.6.1 SDK requires a separate session. [Heimdall #102](https://github.com/techsavvyash/heimdall/issues/102) tracks native delegated-token support.

## Verify before serving

```sh
groot wire
groot contracts export
groot check --json
groot build
```

Commit the reviewed bootstrap declarations with the regenerated API documents. OpenAPI shows `security: []` on a public operation. Protected HTTP operations advertise a bearer scheme and, if configured, a cookie alternative. The static MCP catalog exposes `groot.dev/access` with the public or protected policy and the discovery URL for protected OAuth tools. Live discovery filters the catalog for the caller. The exports omit the permission names, credentials and trusted browser origins.

Protected hosts keep the complete API inventory offline, including in development. Inspect `api/openapi.json` or run `groot openapi --json`. Generation and inspection do not initialize the SDK. Check that custom bootstrap code actually passes the reviewed options to the host.

### Test a protected Books starter

Run `groot test` against an isolated test backend after exporting contracts. The starter first verifies that anonymous requests fail. It then uses two environment variables in the **test client**.

| Variable | Test identity |
| --- | --- |
| `BOOKS_TEST_HTTP_SESSION` | A session for the configured HTTP client with permission to preview invoices and list plans |
| `BOOKS_TEST_MCP_SESSION` | A session for the configured MCP client with permission to preview and split plans and preview invoices |

Use short-lived test sessions supplied by your test harness. Keep them out of shell history, committed files and production configuration. For a single client, the same eligible test session can supply both variables. The [paired exercise](https://github.com/techsavvyash/groot/blob/main/tests/heimdall/check.py) uses fixture labels, checks the missing-session diagnostic and runs the native test suites before launching the packaged services. No session variables are needed for the default local-only starter.

## Diagnose access failures

| Condition | Protected HTTP or hosted OAuth call | Discovery |
| --- | --- | --- |
| Missing, invalid or expired credentials | 401, `groot.unauthenticated` with a bearer challenge | Anonymous callers on a mixed host see public tools only |
| Missing permission or wrong workspace | 403, `groot.forbidden` | Unauthorized tools are omitted |
| Insufficient OAuth grant on a tool call | 403 with `error="insufficient_scope"` and the resource metadata URL | Tool omitted |
| Verification, audit or authorization unavailable | 503, `groot.access_unavailable` | Error, no partial list |

For bearer session mode without OAuth metadata, a rejected tool call can return an MCP error result with `groot.dev/code`. Each call checks authorization again, even when a client knows the tool name. The adapter requests no idle renewal.

Go uses stateless MCP over HTTP. Effect binds a server-issued MCP session ID to the original subject, workspace and credential. A credential change, including another session for the same person, requires initialization of a new MCP session. Unknown or expired IDs return 404. The host retains up to 10,000 bindings with a 30-minute idle limit.

For protected **stdio** tools, supply `Options.StdioSession` in Go or `stdioSession` as an Effect in TypeScript. Use a trusted source for the bound handle. Without it a mixed host exposes only public tools. Never derive identity or workspace authority from tool arguments.

[Host lifecycle](hosting.md) · [Books Preview](books-preview.md) · [Verification](implementation.md)
