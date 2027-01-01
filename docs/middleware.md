---
title: "Middleware and CORS"
---

# Accept browser requests

A browser on `http://localhost:5173` calls a shipping API at `http://127.0.0.1:8080`. A JSON POST can send an OPTIONS preflight before the real request. Configure CORS on the host so it can answer that preflight before a route handler runs.

## Allow a local origin

Use one of the shipping quickstarts. Stop the server before editing the application declaration. Keep the existing module and transport fields.

### Go

In `internal/bootstrap/application.go`, add this field inside the existing `groot.Application{...}` value.

```go
CORS: &groot.CORS{
	AllowedOrigins: []string{"http://localhost:5173"},
	AllowedMethods: []string{"POST"},
},
```

### Effect TypeScript

In `src/bootstrap/application.ts`, add this field to the object passed to `Groot.application`.

```typescript
cors: {
  allowedOrigins: ["http://localhost:5173"],
  allowedMethods: ["POST"]
},
```

Use the local origin only for development. For a production origin use the full HTTPS origin with no path or trailing slash. The host requires explicit allowed origins.

## Send a preflight

```sh
groot wire
groot check
groot run
```

In another terminal, include the request method and headers the browser will use.

```sh
curl -i -X OPTIONS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Origin: http://localhost:5173' \
  -H 'Access-Control-Request-Method: POST' \
  -H 'Access-Control-Request-Headers: content-type'
```

Expect **204** and `Access-Control-Allow-Origin: http://localhost:5173`. Change the origin to `http://localhost:5174`. With only the first origin allowed, this preflight returns **403**. A preflight does not invoke the quote service.

## Choose the right boundary

The built-in CORS layer handles the preflight first. For an ordinary request the first configured host middleware wraps subsequent middleware, admission checks, authentication and the handler. Use this layer for a response header that should also appear on host-generated 401 and 429 responses. A route-only change cannot reach those earlier responses.

- In Go, add `HTTPMiddleware` functions to the application.
- In TypeScript, add `httpMiddleware` using Effect's HTTP middleware.
- For browser sessions, configure credentialed CORS **and** the [session cookie policy](heimdall.md#sign-in-refresh-and-log-out). CORS alone grants no operation permissions.

The [hosting guide](hosting.md#use-a-separate-browser-origin) includes complete header middleware examples. See [per-route limits](hosting.md#set-limits-per-route) for upload sizes and request deadlines.
