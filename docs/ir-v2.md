---
title: "12 · Application IR 2.0"
---

# Application IR 2.0

Use [IR 1.0](ir-v1.md) for clients that read provider exports. Use 2.0 for questions that involve bindings, delivery contracts and storage. A 1.0 reader must reject a 2.0 document. The two formats have different shapes.

The [JSON Schema](https://groot.techsavvyash.dev/spec/ir/v2/application.schema.json) defines the serialized shape. The [Go](https://groot.techsavvyash.dev/spec/ir/v2/go.json) and [TypeScript](https://groot.techsavvyash.dev/spec/ir/v2/typescript.json) files are **illustrative conformance fixtures**. They describe the same charge operation. They include explicit design assertions such as transaction boundaries that a native compiler cannot infer from the method name.

## Inspect a service

Run these commands from either generated service. The short form requests the latest supported full model. Select a version explicitly in integrations.

```sh
groot inspect --ir-version 2.0 --json
groot inspect --full --json
groot inspect --ir-version 1.0 --json
```

The compiler inspects source and declarations without running the application or loading deployment values. It needs installed native dependencies. Keep Go modules tidy and run `npm ci` after a TypeScript checkout.

For a generated `shipping/quote` service, follow each HTTP or MCP operation's `inputTypeId` and `outputTypeId` into `types`. Both transports accept a required string named `value` and return a required string named `result`. A Huma handler's `Body` wrapper belongs to Go. Sending a JSON object with a top-level `Body` field would be incorrect. Separately, the inbound `Quote` port describes the application's method and its domain types. The [native projection test](https://github.com/techsavvyash/groot/blob/main/tests/model/native.py) checks both views for Go and Effect.

### Dependencies with the same name

Each native requirement identifies the consumer kind and the port's module, direction and name. A shipping estimate can depend on both `port:pricing/inbound/Quote` and `port:insurance/inbound/Quote`. They produce two requirements and two bindings even with local import aliases. Resolve a binding by joining its `requirementId` to the requirement's `id`. Use `consumerId` and `portId` from that row instead of parsing the identifier.

Early Go 2.0 snapshots used a short requirement ID that could collide. Refresh that baseline using the same Groot revision on both sides before reviewing changes. The 1.0 format is unchanged.

### Describe a rule the compiler cannot see

Associate the [module declaration schema](https://groot.techsavvyash.dev/spec/ir/v2/module.schema.json) with `**/groot.model.yaml` in your editor. The [snapshot schema](https://groot.techsavvyash.dev/spec/ir/v2/application.schema.json) defines the complete emitted document. Groot supplies source locations, records evidence and resolves cross-references during inspection.

After generating the Shipping example, add `internal/shipping/groot.model.yaml` in Go or `src/modules/shipping/groot.model.yaml` in TypeScript. The following declares an operation deadline and workflow. It adds evidence for analysis. Implement and test the behavior in application code.

```yaml
version: 2
operations:
  - id: operation:shipping/quote
    timeoutMs: 800
    permissions: [shipping.read]
workflows:
  - id: workflow:shipping/quote
    moduleId: module:shipping
    operationId: operation:shipping/quote
    complete: true
    steps:
      - {id: step:quote/start, kind: authorize}
      - {id: step:quote/end, kind: end}
    edges:
      - {from: step:quote/start, to: step:quote/end, on: success}
```

An operation can gain missing information. Conflicts with native facts, foreign ownership, fabricated source positions and unknown targets fail inspection. The compiler records the source location itself.

### Check a condition against real fields and settings

A workflow can declare a typed `guard` on an edge. In the [Shipping example](https://github.com/techsavvyash/groot/blob/main/tests/model/shipping.guard.yaml), the dispatch operation has a parcel input whose weight is a signed integer. Declare a public reloadable `shipping.weight_limit` integer in [module configuration](configuration.md), then save the linked example as the module's `groot.model.yaml`. If you already have a model, merge the declarations by ID.

```yaml
edges:
  - from: step:dispatch/check
    to: step:dispatch/accept
    on: condition
    guard:
      kind: op
      op: lte
      args:
        - {kind: field, path: weight}
        - {kind: config, key: shipping.weight_limit}
```

```sh
groot inspect workflow shipping/dispatch --json
groot impact config:shipping.weight_limit --json
```

Inspection emits `(input.weight <= config("shipping.weight_limit"))` in the existing IR 2.0 `condition` string. The second command shows the dependent workflow. The check reads the setting's declaration. It does not load a deployment value, run a predicate, or remove a path from transaction checks. Implement the actual rule in the business code.

| Expression | Supported declaration |
| --- | --- |
| Field or setting | Use a dotted input field `path` or a known nonsecret configuration `key`. A workflow can refer to reloadable settings. Public transport addresses require startup settings. |
| Literal or list | Use `{kind: literal, value: 50}` for a string, integer or boolean. A `list` has 1–32 scalar `items` of the same type for membership tests. |
| Comparison | `eq`, `ne`, `lt`, `lte`, `gt` and `gte` take two compatible operands. |
| Arithmetic and text | `add`, `sub`, `mul`, `div`, `concat`, `startsWith` and `contains` take two operands. `length` takes a string. |
| Logic | `and` and `or` take two booleans. `not` takes one. `if` takes a boolean and two alternatives of the same scalar type. |

The result must be boolean. Limit a guard to 16 levels and 128 nodes. For an opaque rule keep a plain `condition` string on the edge. Supply either `guard` or `condition`. The [native inspection test](https://github.com/techsavvyash/groot/blob/main/tests/model/native.py) uses the same file in Go and Effect and rejects missing fields and secret settings.

## Interpreting a snapshot

Each section is an array. Inspect `incomplete` before using an empty array to infer absence. If `links` is incomplete, an empty `links` section gives no assurance that the service has no remote callers. `diagnostics` records detected issues. A producer that cannot establish a required construction dependency must fail the check.

| Question | How to answer it |
| --- | --- |
| Who owns an interface? | Find its `port` by ID, follow `moduleId` and inspect the module's exports. Other modules must explicitly import its owner. |
| Who constructs it? | Trace the consumer's `requirement` to a `binding`. The target is a provider or a family. |
| Which repository runs? | The family names its selector and every candidate. Startup resolves the deployment value. The model contains configuration definitions and stays independent of the selected environment. |
| What can call this operation? | Follow each route or tool to its host and operation. Check permissions, error IDs and each transport's input and output types separately. |
| Is a change safe? | Compare the same semantic IDs across snapshots. A move changes evidence. A change in a required request field changes a contract. Check incompleteness on both sides. |

### Read and validate a snapshot

Groot accepts one UTF-8 JSON document per snapshot. Duplicate object members, invalid Unicode, unknown fields and mis-cased envelope keys fail validation. The reader limits nested JSON containers and authored YAML collections to 256 levels. Type references are IDs, so recursive types do not require nested copies of their definitions.

Native backends may omit the application name, language, IR version and configuration. If supplied, these must match the project, IR 2.0 and the configuration reader's declarations. A backend may omit an unknown inventory, while an explicit `null` section fails inspection. The TypeScript startup check validates graph diagnostics against the same schema as full inspection, including when it uses the combined contract review.

Every requirement in a complete binding inventory needs one binding or a diagnostic explaining its failure. An unrelated diagnostic cannot account for a missing binding. A port may have distinct overloads. Repeating the same signature is an error. An `atomicWith` reference must name another store, an operation or an event in the same application.

### Declare which sections are complete

A native module's `groot.model.yaml` may include `covers`. It is a source-level claim, so consumers of IR 2.0 still read the standard `incomplete` list. The following module explicitly declares that it publishes no events, depends on no remote links and adds no application-specific telemetry.

```yaml
version: 2
covers: [events, links, telemetry]
events: []
links: []
telemetry: []
```

Each claimed section needs its own array. Every discovered module must participate before Groot can clear that section. The two additional names are `workflows` and `storage`. Workflow coverage requires every exposed operation to have a workflow. Storage coverage checks outbound ports, implementation bindings and providers. Unknown operations, unresolved references or an incomplete module inventory keep the affected sections incomplete. Adding a route does not inherit an old workflow claim.

The [Go declaration](https://github.com/techsavvyash/groot/blob/main/examples/books/go/internal/invoices/groot.model.yaml) and [Effect declaration](https://github.com/techsavvyash/groot/blob/main/examples/books/typescript/src/modules/invoices/groot.model.yaml) cover all five. In Effect, the compiler checks that the active entry point loads the composition, the typed module imports resolve and the registered dependencies match the actual handlers. A private provider without a transport contributes no public operation.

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

The [shared type example](https://github.com/techsavvyash/groot/blob/main/tests/model/shapes.py) passes the same 26 records through both language backends. Use `kind` to select a shape. Use a domain type for a calculation and a separate wire type for each public encoding.

| Kind | Type-specific information |
| --- | --- |
| `scalar`, `opaque` | Use `representation` and `format` to distinguish an integer, timestamp, UUID or a custom value. |
| `record` | Fields carry a type ID and independent flags for omission and nullability. |
| `alias`, `reference` | Supply `baseTypeId`. Recursive records can reference another named type. |
| `list`, `set`, `stream`, `map` | Supply `elementTypeId`. A map also needs `keyTypeId`. |
| `tuple` | Keep member types in order. A pair of amounts can list the same type twice. |
| `union`, `intersection`, `discriminatedUnion` | Supply unique `memberTypeIds`. A tagged union also names its `discriminator`. |
| `literal`, `enum` | Supply one literal or a nonempty set of distinct values. |
| `parameter`, `generic`, `instance` | Name type parameters and reference them through `argumentTypeIds`. A concrete instance supplies a base and arguments. |
| `result` | Reference the success type and error type separately through `successTypeId` and `errorTypeId`. |
| `unknown` | Record a safe `reason` for missing information. |

Use quoted decimal strings for `min` and `max` constraints requiring more precision than a JSON client supports. For example, write `min: "0.10000000000000001"` in `groot.model.yaml`. Groot preserves whole numbers in the signed 64-bit range, including `9007199254740993.0`. Other numeric tokens must retain their decimal value when serialized. A lossy value fails inspection. Go HTTP bounds can preserve the exact source tag in the IR even when Huma rounds its runtime representation. TypeScript schema and configuration declarations must use portable JavaScript numbers. A domain literal that the TypeScript checker reports as non-finite or an unsafe integer is recorded as unknown. An authored type adds a reviewable assertion. It does not change native serialization.

### Public error details

An entry in `errors` may declare a `details` object, for example `{"limit":"integer"}` on `invoices.discount_limit`. Each key names a required public response field. Use 1 to 16 keys with scalar types `string`, `boolean`, `number` or `integer`. Omit `details` when the code has no extra fields. Snapshots store types only. A particular customer’s limit belongs in the [runtime response](contracts.md#public-failures).

Changing the detail shape of an existing code is a breaking contract change. Use `groot diff --base main --fail-on breaking` to review it before publishing.

### Evidence for behavior

Workflow steps describe transactions, writes, compensation, branches, joins and retries. An enqueue inside a business transaction represents writing a durable outbox entry. Publishing that entry to a broker requires a committed transaction. An inferred workflow is incomplete. A declared workflow is a reviewable claim that still needs runtime tests.

For a complete flow, every incoming path to a tagged read, write or enqueue must have opened that transaction. The failure or timeout edge from a step carries its input state. A failed begin therefore cannot authorize a write, and a failed commit cannot authorize publication. Groot assigns the source lines for workflow steps and record fields. A migration's source names its SQL file and remains part of the declaration.

For registered HTTP and MCP operations the compiler projects two [OpenTelemetry instruments](contracts.md). Each instrument covers the same operation IDs. A route and a tool calling the same operation contribute one ID.

| IR identifier | Runtime name | Meaning |
| --- | --- | --- |
| `telemetry:duration` | `groot.operation.duration` | A histogram of completed operation durations in seconds |
| `telemetry:operation-span` | `groot.operation` | One span for the operation, including its internal retries |

Both report `transport`, `operation.id` and `outcome`. The optional `error.code` identifies a public failure or rejection. Failures also carry `error.type`. Explicit declarations of these instruments must match the runtime. Older snapshots containing only the histogram remain valid. Other application instruments may remain unknown. The [live summary](queries.md) keeps runtime measurements separate from these definitions.

Storage connects an outbound port to the logical guarantees a service requires. Its implementations describe physical tables or collections, indexes and migration history. A schema change can leave the transport compatible while making a rollback impossible. Links record downstream deadlines, retries and queue relationships. Telemetry records bounded instrument definitions. Keep payloads, credentials, runtime traces and per-user labels out of snapshots.

## Verify the public contract

```sh
python3 tests/conformance/check.py
python3 tests/model/contract.py
python3 tests/model/native.py
```

The first command protects the existing public format. The second checks the richer fixtures against the schema and compiler and compares their portable facts. See [IR fuzzing](implementation.md#run-ir-fuzzing) for mutation and round-trip tests. The third generates two real services, checks both projections, and rejects conflicts and dangling references. It includes deployment YAML and initialization code that would fail if executed.

[Compiler](compiler.md) · [Typed configuration](configuration.md) · [Verification](implementation.md)
