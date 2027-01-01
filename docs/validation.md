---
title: "Validation"
---

# Report invalid fields

Validate the request shape at the transport boundary. Check business constraints in the service. This lets a form highlight the right input while keeping the pricing rule usable from both HTTP and MCP.

## Trigger a field error

Start `groot dev` in your [Go](quickstart-go.md) or [TypeScript](quickstart-typescript.md) shipping project. Send a boolean where the operation expects a string. Leave curl's fail option off so you can read the error body.

```sh
curl -isS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":false}'
```

```json
{
  "code": "groot.invalid_request",
  "message": "Invalid request",
  "fields": [{"path": "value", "message": "Invalid value"}]
}
```

The default Go Huma route returns **422** for this request. The default Effect route returns **400**. Both report the same path. Use `fields[].path` to locate the input and handle errors without a field list at the form level. Nested errors can identify a path such as `items[0].price`.

## Set input constraints

Choose constraints that Groot can include in the [exported contract](openapi.md). The Go column shows tags on Huma input fields. The TypeScript column shows checks to pass to `.check(...)` on an Effect schema.

| Requirement | Go | Effect TypeScript |
| --- | --- | --- |
| Integer at least 1 | `minimum:"1"` | `Schema.isGreaterThanOrEqualTo(1)` |
| Integer at most 100 | `maximum:"100"` | `Schema.isLessThanOrEqualTo(100)` |
| String at least 3 characters | `minLength:"3"` | `Schema.isMinLength(3)` |
| String at most 40 characters | `maxLength:"40"` | `Schema.isMaxLength(40)` |
| Three uppercase letters | `pattern:"^[A-Z]{3}$"` | `Schema.isPattern(/^[A-Z]{3}$/)` |

Groot reads the TypeScript schema from source. Use literal bounds and regular expressions without flags. For a positive integer, use `Schema.Int.check(Schema.isGreaterThanOrEqualTo(1))`. Other Effect predicates such as `Schema.isGreaterThan(0)` can produce an `unsupported native schema check` diagnostic.

The [parcel example](errors.md#apply-a-parcel-limit) uses both kinds of check. A weight of 0 is invalid input. A weight of 20 kg is valid input that exceeds this carrier's 15 kg limit.

## Choose a validation status

To give the [custom HTTP route](http.md#choose-another-path) the same validation status in both languages, open `src/modules/shipping/adapters/inbound/http/price.ts` in the TypeScript project. Replace its `Metadata` export. Keep the existing schemas and handler.

```typescript
export const Metadata = {
  method: "POST",
  path: "/v2/shipping/price",
  strictInput: true,
  validationStatus: 422
} as const
```

Run `groot wire`, refresh any [tracked contracts](openapi.md#track-a-contract), then restart the server. Repeat the invalid request at `/v2/shipping/price`. With this policy a schema mismatch returns 422 and malformed JSON returns 400. `strictInput` also rejects undeclared fields.

Books demonstrates this policy in its [Effect handler](https://github.com/techsavvyash/groot/blob/main/examples/books-ts/src/modules/invoices/adapters/inbound/http/preview.ts). In Go the Huma input struct defines the body and validation tags. See [typed HTTP operations](contracts.md#typed-http-and-mcp-operations) for numeric and nested shapes.

## Read a tool failure

A tool argument validation failure has `isError: true`. Look for `groot.invalid_request` and the field list in `_meta["groot.dev/fields"]`. A malformed JSON-RPC envelope is a protocol error. Use a [catalogued error](errors.md) for business conditions such as a price exceeding an account limit.
