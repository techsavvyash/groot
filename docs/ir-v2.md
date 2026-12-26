---
title: "14 · Application IR 2.0"
---

# Application IR 2.0

Use [IR 1.0](ir-v1.md) for clients that read provider exports. Use 2.0 for questions that involve bindings, delivery contracts and storage. A 1.0 reader must reject a 2.0 document. The two formats have different shapes.

The [JSON Schema](https://groot-docs.vercel.app/spec/ir/v2/application.schema.json) defines the serialized shape. The [Go](https://groot-docs.vercel.app/spec/ir/v2/go.json) and [TypeScript](https://groot-docs.vercel.app/spec/ir/v2/typescript.json) files are **illustrative conformance fixtures**. They describe the same charge operation. They include explicit design assertions such as transaction boundaries that a native compiler cannot infer from the method name.

## Interpreting a snapshot

Each section is an array. Inspect `incomplete` before using an empty array to infer absence. If `links` is incomplete, an empty `links` section gives no assurance that the service has no remote callers. `diagnostics` records detected issues. A producer that cannot establish a required construction dependency must fail the check.

| Question | How to answer it |
| --- | --- |
| Who owns an interface? | Find its `port` by ID, follow `moduleId` and inspect the module's exports. Other modules must explicitly import its owner. |
| Who constructs it? | Trace the consumer's `requirement` to a `binding`. The target is a provider or a family. |
| Which repository runs? | The family names its selector and every candidate. Startup resolves the deployment value. The model contains configuration definitions and stays independent of the selected environment. |
| What can call this operation? | Follow each route or tool to its host and operation. Check permissions, error IDs and each transport's input and output types separately. |
| Is a change safe? | Compare the same semantic IDs across snapshots. A move changes evidence. A change in a required request field changes a contract. Check incompleteness on both sides. |

### Identity and evidence

Use `module:payments`, `port:payments/outbound/Journal` and `family:payments/journal` as stable references. A candidate such as `provider:payments/journal/memory` is distinct from the family. A requirement has one binding even when that family has several candidates. Two ports on the same family share the selected object.

IDs must be unique. Resolve local references in the same document. A workspace resolves the remote end of a `link` by service and target ID. Sort section entries by semantic ID, bindings by requirement ID, and definitions by key. Preserve meaningful order in field lists, workflow edges, middleware and index columns. Paths are project-relative with forward slashes. Locations count lines and columns from one. Native symbols, file positions and language provide evidence for diagnostics.

### Values

A route path or tool name may be a literal, a configuration reference, a concatenation, an unresolved expression or an invalid expression. A dynamic path can be recorded without loading a secret or starting the service.

```json
{
  "kind": "concat",
  "parts": [
    { "kind": "config", "key": "payments.route_prefix" },
    { "kind": "literal", "value": "/payments" }
  ]
}
```

Use `unresolved` when the analyzer lacks evidence. Use `invalid` when the expression violates a rule. Distinguish these cases from an empty string. Retain only a safe reason. Reject secret references in public routes.

### Business, transport and storage types

A payment amount can be an exact signed 64-bit integer in the domain, a decimal string on the wire and a PostgreSQL `BIGINT` in storage. Model those as three types. The `space` field distinguishes them. A record field stores both `optional` and `nullable`. Omission and explicit null have separate compatibility consequences. Preserve collection elements, alias targets, union members, generic arguments, opaque values and constraints even when native language names differ.

### Evidence for behavior

Workflow steps describe transactions, writes, compensation, branches, joins and retries. An enqueue inside a business transaction represents writing a durable outbox entry. Publishing that entry to a broker requires a committed transaction. An inferred workflow is incomplete. A declared workflow is a reviewable claim that still needs runtime tests.

Storage connects an outbound port to the logical guarantees a service requires. Its implementations describe physical tables or collections, indexes and migration history. A schema change can leave the transport compatible while making a rollback impossible. Links record downstream deadlines, retries and queue relationships. Telemetry records bounded instrument definitions. Keep payloads, credentials, runtime traces and per-user labels out of snapshots.

## Verify the public contract

```sh
python3 tests/conformance/check.py
python3 tests/model/contract.py
```

The first command protects the existing public format. The second checks 102 valid and invalid cases across the richer fixtures and compares their portable facts. Semantic validation and inspection of generated projects are additional acceptance steps.

[Compiler](compiler.md) · [Typed configuration](configuration.md) · [Verification](implementation.md)
