---
title: "04 · Architecture"
---

# Architecture and reliability

For the tested framework boundaries and operational evidence, see [implementation and acceptance](implementation.md).

Groot should let a team write a business operation once, invoke it from different clients, and test it without starting infrastructure. A second service should be able to adopt Groot without importing the first service's models, schema, or policies.

The JBG Books design supplies a demanding example. It does not define the framework's domain or require a particular identity provider, broker, or database. The [storage guide](migrations.md) covers the memory and PostgreSQL adapters for Go and Effect TypeScript.

Start with [feature generation](generation.md). Sections 1–3 describe the boundaries. Sections 4–10 include optional capabilities for services with durable writes, messaging and production infrastructure. A new stateless service needs only the applicable contracts.

## 1. Decide the consistency boundary first

Start with a business sentence, such as “issuing a document must reserve its number, post its voucher and change stock together.” Identify the owner of each fact, the rules that must hold at commit, and which effects can wait. Record the vocabulary and examples in the owning service.

| Concept | Ownership and design rule |
| --- | --- |
| Bounded context | Owns a vocabulary, model, use cases and contracts. A customer in billing can differ from a customer in support. Translate at the boundary. |
| Aggregate | Owns a consistency rule and exposes meaningful state transitions. Persist complete changes through a repository owned by the context. |
| Value object | Encapsulates equality, validation and calculation. Currency and rounding belong to the business model. |
| Domain service | Expresses a rule spanning domain values when no single entity owns it. Receives facts explicitly. |
| Application service | Coordinates one actor intent, obtains facts, invokes rules, controls the transaction and returns a plain result. |
| Deployment | Owns its data and release cycle. Several contexts can share a deployment. Independent services interact through published contracts. |

Prefer one aggregate per command. Document exceptions when several writes must succeed together. Keep those writes in one local transaction, with one designated owner. When two services must coordinate, use an explicit workflow with pending, completed, and failed states. Define compensation and reconciliation before splitting. Groot provides no distributed commit.

**Books example.** Keep issuance, series allocation, required stock movements and ledger postings in the same consistency boundary while atomic issuance is required. Separate packages can own their rules. A PDF renderer can consume an event independently. Moving stock to another database would require a different business process, such as reserving stock before confirming issuance.

## 2. Dependencies and calls

The diagram shows source imports. At runtime the application calls the storage implementation through its own port.

```mermaid
flowchart TD
  Main[Generated composition root] --> In[HTTP, MCP, CLI or worker]
  Main --> Out[SQL, memory or external client]
  Main --> App[Application use cases]
  In --> IP[Application-owned inbound ports]
  IP --> D[Domain]
  Main --> IP
  In --> View[Presenters]
  View --> App
  App --> P[Context-owned outbound ports]
  App --> D
  P --> D
  Out --> P
  Out --> D
  App --> G[Groot application contracts]
  P --> G
  In --> H[Groot transport helpers]
  Out --> S[Groot storage helpers]
```

| Layer | Owns | Keep outside |
| --- | --- | --- |
| Domain | Constructors, transitions, invariants, domain events | Groot, context propagation, I/O, database tags, wire models, system time |
| Application | Commands, queries, authorization decisions, orchestration, results | URLs, SQL, SDK types, serialization, UI labels |
| Ports | Minimum capabilities needed by the consumer | Concrete clients, generic CRUD, global repository registries |
| Inbound adapters | Authentication, decoding, request limits, client-specific service composition, protocol status and cancellation | Business calculations, direct writes |
| Presenters | Client schema, formatting, links, localization | Database access, granting permissions, recalculating totals |
| Outbound adapters | Query plans, locking, persistence mapping, external protocol translation | Choosing business policy |
| Composition root | Configuration, client lifecycle, binding, enabled entry points | Business workflows |

Use constructors and explicit dependencies. Context carries cancellation, deadlines and telemetry. Pass actor, workspace, input and transaction capabilities explicitly. Avoid an ambient transaction or dependency container hidden in context.

## 3. Proposed package boundaries

Logical split for the framework, with optional integrations isolated from core dependencies.

| Package | Public responsibility |
| --- | --- |
| groot | Module declarations, provider bindings, configuration and runtime lifecycle |
| cmd/groot | Project creation, feature generators, dependency graph validation and Go wiring |
| mcpx | MCP host setup, catalog mapping and middleware. The official SDK owns typed registration, schemas and protocol handling. |
| Optional application contracts | Actor identity, access checks, typed operations and classified errors when needed |
| sqluow | Begin, bind transaction-scoped ports, roll back and commit through database/sql |
| httpx | Huma host configuration, public error mapping and middleware. Huma owns decoding, validation and OpenAPI. |
| messaging | Versioned integration envelope, publisher and consumer contracts, relay lifecycle |
| testkit | Conformance tests for transactions, duplicate delivery and transport parity |
| integrations | Optional provider modules for PostgreSQL outbox, identity, limits and queues as needed |

Each service owns its aggregate types, permission names, commands, queries, repository interfaces, event payloads, migrations and wire schemas. Introduce shared abstractions only after a second use case validates their shape. Avoid base entities, a common money model, automatic event dispatch and a generic repository.

Suggested service layout, repeated per context as needed.

```text
cmd/service/                  runtime entry point and generated wiring
internal/ordering/
  module.go                   handlers, imports, exports and catalog
  providers.go                native Wire provider set
  domain/                     model and invariant tests
  app/                        one file per command or query
  ports/inbound/              application operations consumed by transports
  ports/outbound/             repositories, projections and transaction bundle
  adapters/inbound/
    httpapi/  mcp/  worker/   inbound protocol translation
  adapters/outbound/
    postgres/  memory/        storage and mapping
    partners/                 external clients
  presenters/
    data/  screen/  tool/     result transformations
contracts/                    versioned public schemas and examples
migrations/                   service-owned schema changes
tests/                        contracts and end-to-end scenarios
```

The application offers inbound ports and calls outbound ports. An adapter that drives the application implements HTTP, MCP or another protocol and calls an inbound port. A driven adapter implements an outbound port. A port describes a capability, not a protocol. In Go, a method can define that contract implicitly. Groot proposes explicit narrow interfaces for scaffolded boundaries so the CLI can check their use. Concrete services satisfy them structurally and need no inbound import to implement an interface. They may import the contract for declared errors. The composition root binds them. Avoid requiring a central command bus or reflection to invoke a method.

## 4. Boundary contracts

These are behavioral contracts. Exact Go signatures remain open.

| Boundary | Input | Output and guarantee |
| --- | --- | --- |
| Identity | Transport credentials | Verified subject and authorized workspace selection, or rejection. No credentials cross into the use case. |
| Access | Actor, capability, optional resource scope | Allow, deny, or dependency failure. Denial and inability to verify both stop the action. |
| Operation | Context, actor, typed request with optional operation metadata | Plain typed result on success, classified error otherwise |
| Unit of work | Context and callback receiving a service-defined bundle | One transaction per invocation. Report success only after commit succeeds. |
| Repository | Aggregate key and scope, expected version on guarded writes | Reconstituted aggregate, absent, conflict, or storage failure |
| Read model | Authorized scope, typed filters, cursor | Projection suited to the query, with defined ordering and freshness |
| Outbox | Immutable integration event | Durable intent committed with the associated write |
| Presenter | Successful result and presentation preferences | Transport-specific representation without I/O or new access decisions |

The application defines what it needs, such as loading an item for update. The SQL adapter chooses row locking or a conditional write. A memory adapter must provide equivalent observable behavior. The transaction bundle exposes only capabilities required by that command. It cannot escape the callback. Helpers join by receiving those ports explicitly. Only the outer use case owns commit.

Construct new aggregates through validated factories and restore persisted state through an explicit restoration path. Restoration must preserve identity and version without emitting creation events. Supply clocks and ID sources at the application boundary when the rules need deterministic values.

## 5. One durable command, end to end

```mermaid
sequenceDiagram
  participant C as Client
  participant A as Inbound adapter
  participant U as Use case
  participant D as Domain
  participant T as Transaction ports
  participant W as Relay and worker
  C->>A: Intent, credentials, retry key
  A->>A: Bound request, authenticate, decode
  A->>U: Actor and command
  U->>U: Require capability and scope
  U->>T: Begin and claim scoped retry key
  alt Already committed with same input
    T-->>U: Stored outcome
  else New command
    U->>T: Load protected state and limits
    U->>D: Apply transition using facts
    D-->>U: New state and domain events
    U->>T: Save state, audit, integration events and outcome
  end
  U->>T: Commit
  T-->>U: Commit confirmed
  U-->>A: Authorized result
  A-->>C: Presented response
  W->>T: Claim committed outbox work asynchronously
```

1. Apply coarse request limits before expensive work. Verify identity and workspace membership. Apply actor limits, decode the wire model and validate its shape. Never accept an actor ID from the request body as proof of identity.
2. Require the operation's permission for every entry point. Restrict which operations are registered per channel. A tool may expose drafting while issuance remains absent. If the channel itself is a security condition, enforce that in application policy using trusted origin metadata.
3. For retryable writes, claim a unique key scoped by workspace, actor, operation and client key. Compare a digest of canonical typed input including operation version. A different payload conflicts. Concurrent identical requests wait within a deadline or receive a retryable busy response.
4. Recheck resource scope before returning a replay. Store stable outcome data and recompute current permitted actions. Avoid replaying stale permissions or client-specific response bytes.
5. Load current state, enforce resource ownership and business limits, invoke the aggregate, persist guarded changes and translate selected facts into versioned integration events. Include required audit records in the same commit. No network side effects inside the callback.
6. A callback error, panic or cancellation before commit triggers rollback. Propagate panics to the outer recovery boundary. A lost commit acknowledgement leaves the outcome uncertain. Resolve with the same key against durable state. Never blindly rerun the command.
7. Return the committed result to a presenter. A disconnect or formatting failure after commit leaves the write intact. Clients retry with the original key. Define retention against the longest supported retry window and enforce permanent uniqueness separately where business rules require it.

**Deliberate departure from the reference.** Keep correctness-critical retry records in the transactional database. A Redis-only key written after commit leaves a crash window for duplicate writes. Redis can accelerate lookups without owning correctness.

## 6. Reads and presentation

A query authenticates and authorizes like a command. The application asks a scoped read port for a projection. Simple reads need no aggregate hydration. Use one snapshot when multiple reads must agree. Specify which endpoints require read-after-write consistency and which can tolerate stale projections.

For a document query, return the number, exact amount, currency, review status and currently allowed actions. A data presenter emits machine-readable fields. A screen presenter formats the amount and selects controls. A tool presenter returns a concise structured result. All three see the same authorized facts. A hidden control never substitutes for authorization on a later command.

Caches sit around read adapters. Include workspace, visibility scope, filters and data version in keys. Skip caching sensitive or immediately consistent reads by default. Invalidate via committed events and bound staleness with expiry. Bypass an unavailable cache.

## 7. Asynchronous work and service contracts

A domain event is a fact in the model. An integration event is a published contract. Map between them in the application to avoid exposing aggregate internals. A job requests a specific action and has one responsible handler. An event may have several independent subscribers.

| Durable record | Key and essential fields | Lifecycle |
| --- | --- | --- |
| Command receipt | Unique scoped retry key, input digest, outcome, expiry | Claimed and completed within the business transaction. Rollback removes the claim. |
| Outbox | Event ID, type, schema version, workspace, aggregate ID and version, occurrence time, correlation and causation IDs, payload | Pending → leased → published. Lease expiry permits reclaim. Track attempts and next eligible time. |
| Inbox | Unique consumer name and event ID, processed time | Insert atomically with the consumer's local change. Duplicate delivery acknowledges the prior success. |
| External job | Stable effect ID, provider reference, status, attempt count, next attempt | Pending → running → succeeded, retryable, uncertain or permanently failed |

**Relay.** Claim a bounded batch in a short transaction. Publish outside the transaction. Mark published only after durable acknowledgement and only if the lease token still matches. A crash between publication and marking can duplicate delivery. A broker without durable acknowledgement needs a durable job ledger and reconciliation. Retain enough history to replay missed work.

**Consumer.** Validate the envelope and supported schema. Resolve an explicit execution principal and workspace. For delegated actions, recheck current permission. For obligations created by a committed action, use a narrowly scoped internal handler with the initiating actor recorded for audit. Never store a person's bearer token in a job. Commit the inbox and local effects together before acknowledging.

**External effect.** Stage a durable job locally. Send a stable provider idempotency key when supported. If a timeout leaves success uncertain, query provider status or route to reconciliation before another attempt. A local lock alone cannot guarantee one external effect.

**Delivery.** Assume at-least-once delivery. Use bounded exponential backoff with jitter for transient failures. Quarantine exhausted attempts and invalid messages with a reason and replay procedure. Preserve event IDs on replay. Where ordering matters, partition by aggregate and detect sequence gaps using a stream sequence, since some aggregate versions may emit no event. Define per-consumer retention longer than the replay horizon.

**Evolution.** Publish schemas and representative fixtures with the service. Prefer additive optional fields. Introduce a new contract version for incompatible semantics. Deploy tolerant consumers first, migrate producers, monitor old traffic, then retire old versions. Independent services never import another service's internal packages or query its tables.

## 8. Errors and failure policy

Applications classify failures once. Each transport maps them to a stable public code and safe message. Keep internal causes in restricted logs. Include a correlation ID. The following mappings are proposed defaults.

| Condition | HTTP | Worker or caller behavior |
| --- | --- | --- |
| Invalid request or rule violation | 400 or 422 | Correct input before retry |
| Missing or invalid identity | 401 | Reauthenticate |
| Permission denied | 403 | Stop. Use 404 where existence must be concealed. |
| Missing resource | 404 | Stop unless a known ordering gap exists |
| Version or retry-key conflict | 409 | Refresh state or correct the request |
| Rate limit | 429 with Retry-After | Wait before retry |
| Required dependency unavailable | 503 | Retry within budget for safe operations |
| Deadline exceeded | 504 for upstream timeout | Resolve possible commit with original key |
| Unexpected fault | 500 | Record cause and investigate |

Do not translate an identity outage into a permission grant or a bad-password response. Treat rate-limit outages according to endpoint risk. Default to refusing unauthenticated high-risk operations when limits cannot be enforced. Require explicit policy for other endpoints. A broker outage leaves committed events pending. Monitor backlog and apply admission control before storage exhaustion.

## 9. Running a service

**Build and configure.** Pin module versions. Build one binary with explicit API, worker and relay modes when they share a release cycle. Allow independent replicas. Load typed configuration, validate required values per mode, and obtain secrets from the deployment environment. Reject missing policies and accidental use of development identities in production.

**Start.** Initialize telemetry, pools and clients. Verify schema compatibility. Construct outbound adapters, then use cases, presenters and inbound adapters. Register only enabled operations. Start listeners or consumers and signal readiness. Run migrations separately under a single owner.

**Serve.** Bound body sizes, deadlines, connection pools, concurrency and queue depth. Propagate cancellation to database and network calls. Establish a single retry budget per operation. Log structured request IDs, operation, duration and outcome. Exclude credentials and raw sensitive payloads. Keep actor and resource identifiers out of metric labels.

**Observe.** Track operation latency and errors, pool saturation, transaction conflicts, duplicate hits, oldest pending event, worker lag, retries and quarantined jobs. Trace command to event to consumer through correlation IDs. Separate durable business audit from operational logging. Define retention and access controls per service.

**Health and shutdown.** Liveness reports process health. Readiness checks dependencies required by that mode. An optional cache outage should not evict healthy API replicas. On shutdown clear readiness, stop accepting work, drain requests and leases to a deadline, cancel remaining work, close clients and flush telemetry. Leave unfinished jobs reclaimable.

**Deploy and recover.** Expand schemas, deploy compatible readers and writers, backfill, then remove obsolete fields in a later release. Keep the previous binary compatible through the rollback window. Test restoring backups and reconciling receipts, outbox rows and external provider results before resuming delivery. Give operators a way to inspect, pause and replay jobs with an audit trail.

## 10. Developer workflow and verification

1. Write the context vocabulary, owner, commands, queries, invariants and unacceptable partial outcomes.
2. Specify success and failure examples for one operation. Identify authorization, scope, consistency, idempotency and audit requirements.
3. Model transitions and results. Define only the outbound capabilities needed for this operation.
4. Exercise the application with memory adapters. Add a durable adapter and run the same behavior suite against both.
5. Declare controllers and providers in the module. Verify generated wiring and transport behavior. For stateless services, skip storage tests.
6. Publish contracts, run migration and failure tests, and validate telemetry and recovery before deployment.

| Test level | Evidence required |
| --- | --- |
| Architecture | Import graph rejects domain dependencies on Groot or infrastructure, application dependencies on adapters, and framework dependencies on service code. |
| Domain | Boundary values, invalid transitions, restoration and invariant properties run without I/O. |
| Application | Denial causes no writes. A failed save or outbox append leaves no partial outcome. No result escapes a failed commit. |
| Storage | Memory and real PostgreSQL pass common tests for scope isolation, conflicts, cancellation and rollback. Concurrent writes cannot violate the invariant. |
| Transport | Equivalent authorized operations produce the same business outcome. Malformed input never reaches the use case. Sensitive fields stay hidden. |
| Reliability | Simulate a lost response, concurrent key reuse, relay crash, broker outage, duplicate delivery, expired leases and uncertain provider results. |
| Deployment | Verify readiness, drain during a write, upgrade from previous schema, restore and replay without duplicate local effects. |

## 11. Map these guarantees to an application

A service owns its commands, policies and schema. The [inventory fixture](https://github.com/techsavvyash/groot/tree/main/tests/storage) demonstrates the framework primitives independently of Books. It has a Go writer, an Effect writer and independent SQL assertions. Both runtimes can read the same committed state.

| Operation in Books | Boundary to implement | Evidence available in Groot |
| --- | --- | --- |
| Issue a sales document | Verify the actor and workspace, validate the draft and version, then allocate a number, post entries and record stock movements in one database transaction. Persist the retry receipt, audit entry and event in that transaction. | [Concurrent and duplicate writes](https://github.com/techsavvyash/groot/blob/main/tests/storage/cross.py) verify one committed result, reject changed intent, roll back injected failures and reauthorize receipt replay. |
| Render the document | Publish the committed event after the transaction. Make consumers deduplicate by event ID. Reconcile a renderer that may have acted before a timeout. | [Delivery tests](https://github.com/techsavvyash/groot/blob/main/tests/storage/go/inventory/delivery_test.go) cover lease fencing, quarantine, reconciliation and local inbox transactions. |
| Show an invoice list | Authorize the requested view before reading. Bind the cursor and cache key to visibility scope and projection version. Return a page of permitted facts, then format that page separately for data, screen and tool clients. | [Go readers](https://github.com/techsavvyash/groot/tree/main/tests/storage/go/inventory) and [Effect readers](https://github.com/techsavvyash/groot/tree/main/tests/storage/typescript) agree on scope, freshness, ordering and presentations. |

The Books mapping describes application work. The inventory suite proves the shared transaction and delivery behavior. It cannot certify accounting rules, numbering policy or legal requirements for another service.

Version public Go packages separately from service contracts. Start with an experimental API and publish a compatibility policy before a stable release. Generators own wiring and insert initial module declarations. The service team owns its business logic and transport contracts.

---

[Design overview](documentation.md) · [Previous chapter](framework.md) · [Next chapter](books-preview.md)
