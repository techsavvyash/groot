---
title: "Build and deploy"
---

# Package a microservice

`groot build` runs the selected language's build tools and prepares a self-contained application directory for your target platform. Go produces a service executable. Effect TypeScript produces a Node.js entry point with its runtime dependencies.

## Build from a checkout

Use the project's required toolchain. In TypeScript, run `npm ci` first on a fresh checkout. Keep the [pinned runtime and generator state](project-layout.md#what-belongs-in-git) in the repository.

```sh
groot check
groot test
groot build
groot doctor --json
```

The doctor report should say `"valid": true`. If the check fails, review the diagnostic before regenerating anything. The [troubleshooting guide](troubleshooting.md) covers common failures.

## Inspect the artifact

| Location | Contents |
| --- | --- |
| `dist/app/` | Launchable project with a transport profile and runtime dependencies |
| `dist/contracts/` | Exported contract artifacts |
| `dist/groot/manifest.json` | Entrypoint, versions, file hashes, source fingerprint and provider choices |
| `dist/groot/ir.json` | Application model for review and comparison |
| `dist/groot/errors.json` | Public error definitions |

A TypeScript project may also have a native `dist/index.js`. The portable package starts at `dist/app/index.js`. Keep **all** of `dist/app/` together.

## Run the package

Stop `groot dev`. Start from your project root and choose the matching commands.

### Go

```sh
cd dist/app
GROOT_ADDR=127.0.0.1:8080 ./service
```

### Effect TypeScript

```sh
cd dist/app
GROOT_ADDR=127.0.0.1:8080 node index.js
```

No Groot CLI is needed in the launch directory. The Go binary must match the target OS and CPU. TypeScript needs a compatible Node.js runtime.

From another terminal, check readiness and call a route you know. For shipping, try the following.

```sh
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/shipping/quote \
  -H 'Content-Type: application/json' \
  -d '{"value":"local"}'
```

## Choose a deployment policy

- Use `GROOT_ENV=production` and supply [configuration](configuration.md) and secrets at deployment. The version 2 profile in the package excludes the generation plan.
- Use a configurable build to choose adapters at startup, or [pin one at build time](provider-switching.md#choose-at-build-time).
- Configure [access policies](hosting.md#access-policies) for external listeners and check [readiness and shutdown](hosting.md#readiness-and-shutdown).
- Before a schema change, [review the migration and rollback window](migrations.md#keep-a-rollback-window). Keep the previous application artifact available during the transition.
