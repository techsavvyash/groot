---
title: "11 · Provider IR 1.0"
---

# Groot IR 1.0

**Stable contract for explicit provider exports.** This document and the [JSON Schema](https://groot.techsavvyash.dev/spec/ir/v1/application.schema.json) define the first shared interchange format. The [Go example](https://groot.techsavvyash.dev/spec/ir/v1/go.json) and [TypeScript example](https://groot.techsavvyash.dev/spec/ir/v1/typescript.json) describe equivalent architectures.

## Produce a document

In either generated service, run `groot inspect --json`. The TypeScript backend exposes analysis through its workspace API. Both analyze explicit declarations without constructing services, reading deployment values or generating wiring. The document covers declared providers only. A legacy Wire set can exist without appearing here.

```json
{
  "irVersion": "1.0",
  "language": "go",
  "modules": [{
    "id": "module:payments",
    "providers": [{
      "id": "provider:payments/PaymentService",
      "constructor": "example.org/checkout/internal/payments.NewPaymentService",
      "scope": "application",
      "ports": [
        "port:payments/inbound/PaymentCreator",
        "port:payments/inbound/PaymentRefunder"
      ],
      "source": { "file": "internal/payments/module.go", "line": 9 }
    }]
  }]
}
```

These two port entries are bindings to the same provider. Both consumers must observe the same acquired object within a single application graph. A separate graph owns its own lifecycle. Release each successfully acquired resource once, including on downstream startup failure.

## Producer and consumer rules

1. Emit a single UTF-8 JSON object. Use the exact version string `1.0` and language `go` or `typescript`. Every listed field is required. Reject unknown fields, malformed identifiers, null collections and unsupported versions.
2. The module name uses lower-case ASCII words separated by single hyphens. Each word begins with a letter and may include digits. Prefix with `module:`. Example names include `payments` and `tax-v2`.
3. A provider ID is `provider:<module>/<symbol>`. Use the concrete Go type or named TypeScript acquisition symbol. A port ID is `port:<module>/<direction>/<symbol>`. Direction is `inbound` or `outbound`. Symbols start with an ASCII capital and continue with ASCII letters, digits or underscores. The nested module owns every ID in its record.
4. Each provider exports at least one port. Each port has one binding. Reject duplicate IDs, including ports repeated under different providers. Scope must be `application`. Empty module and provider lists are valid.
5. Sort modules and providers by ID and ports by their string value, in strictly increasing ASCII order. JSON property order and whitespace have no semantic meaning. Validate ownership, uniqueness and ordering after structural schema validation.
6. `constructor` is a nonempty native symbol reference without whitespace. Treat it as opaque metadata. `source.file` is a project-relative path with forward slashes, no drive prefix, control characters, colon, empty component or dot segments. `source.line` counts from one at the provider declaration.
7. Compare portable architecture by module ID, provider ID, scope and ordered port IDs. Language, constructor and source are native evidence. Changing a symbol used for identity is a change to that ID. Moving a declaration without renaming it preserves identity.

## Boundaries and compatibility

The document answers which providers export which ports. It makes no claim that constructor requirements, dynamic resource selection, routes, data types or deployment values were analyzed. A missing dependency section must never be interpreted as proof that a service has no dependencies. Native tools continue to check construction and compatibility.

This version is closed. Additional fields or semantics require a new version and fixture set. Readers must explicitly support a version before accepting it. A change in the meaning of an existing field requires a major version. CLI and runtime releases are versioned independently.

Readers expect one UTF-8 JSON document. Use the exact spelling and case of each member. An escaped key and its equivalent unescaped key count as the same member. Duplicate keys, lone UTF-16 surrogates and unknown members fail decoding.

## Conformance

Run `python3 tests/conformance/check.py` from the repository after installing npm workspace dependencies and Python's `jsonschema` package. The suite compares equivalent declarations across languages and exercises invalid documents. Schema validation alone cannot check that two different providers claim the same port.

See [Application IR 2.0](ir-v2.md) for the opt-in extended model and [provider declarations](providers.md) for the implementation patterns.
