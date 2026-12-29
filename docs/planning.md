---
title: "03 · Plan from YAML"
---

# Create a service from a reviewed plan

Write one file, inspect the proposed changes and apply the exact plan you reviewed. Groot uses the same native generators as the individual CLI commands. It generates runnable starter code for you to edit. Your business rules belong in the generated service and domain packages.

## Start in an empty directory

Install [the CLI](quickstart.md). Save this [tested example](https://github.com/techsavvyash/groot/blob/main/tests/planning/payments.yaml) as `application.yaml`. To generate Go, change `language` to `go`. You can also give the Go project an import path by adding `module: example.org/payments` under `application`.

```yaml
version: 1
application:
  name: payments
  language: typescript
modules:
  - name: payments
    services:
      - name: create
        requires: [payment-store]
    ports:
      outbound:
        - name: payment-store
    adapters:
      - name: memory
        implements: payment-store
    transports:
      http:
        - operation: create
          method: POST
          path: /v1/payments
      mcp:
        - operation: create
          name: create_payment
```

The CLI stages a new project in a temporary directory. It creates the module, generates an outbound port, binds a memory adapter and injects that port into the service. It then registers independent HTTP and MCP handlers. The initial handler echoes the input through the service. Implement the payment rules and storage calls before using it to process real payments.

```sh
groot plan application.yaml
```

Review the plan ID and files. For machine review, `groot plan application.yaml --json` returns the steps, file hashes, provider graphs and digests of the full architecture before and after generation. The first plan has `createsProject: true`. There is still no `payments/` directory.

```sh
groot apply application.yaml --expect PLAN_ID
groot plan application.yaml
cd payments
groot inspect --full --json
groot routes
groot mcp tools
groot test
groot build
groot dev
```

Replace `PLAN_ID` with the reviewed ID. Creating a project requires `--expect`. Groot re-creates the plan, verifies the original YAML and publishes the staged directory in one atomic rename on Linux and macOS. It refuses to replace an existing directory, file or symlink. The generated project includes the pinned runtime, native lockfiles, configuration schema, project README and a language-specific guide for coding agents. The original intent stays in its parent. Repeating the plan there checks that the existing project's name, language and any requested Go module path match. An unchanged project reports `No changes`.

Try the declared route in another shell.

```sh
curl -fsS http://127.0.0.1:8080/v1/payments \
  -H 'Content-Type: application/json' -d '{"value":"example"}'
```

Look for `result` equal to `example`. The same service is available through the `create_payment` tool. See [hosting](hosting.md) to select a single transport or run MCP over stdio.

## Reuse one declaration in Go and TypeScript

The [Go declaration](https://github.com/techsavvyash/groot/blob/main/examples/books-go/application.yaml) and [TypeScript declaration](https://github.com/techsavvyash/groot/blob/main/examples/books-ts/application.yaml) specify `application.template: books`. They describe the same modules, providers and operations. The installed toolkit supplies the source files, business rules, tests and contracts for the selected language. Run `groot templates --json` to list the bundled choices. A project without a template uses the ordinary generators.

Save either declaration as `application.yaml` in a new parent directory. Review each result separately. Replace `GO_ID` and `TS_ID` with the respective plan IDs.

```sh
groot plan application.yaml --project books-go --lang go --module example.org/books --json
groot apply application.yaml --project books-go --lang go --module example.org/books --expect GO_ID
groot plan application.yaml --project books-ts --lang typescript --json
groot apply application.yaml --project books-ts --lang typescript --expect TS_ID
```

The overrides apply to project creation. `--project` sets the destination and service identity. `--lang` chooses the target backend. `--module` sets the Go import path. Repeat the same values on apply. Changing the target or inputs requires a new review. Groot leaves the shared YAML in the parent directory unchanged and puts each resolved declaration in its project.

Run `groot plan --json` from each new project to check for an empty file list. You can add a service or operation to the declaration before the first review. Rerunning a plan keeps authored logic intact. [Try it with both Books hosts](books-preview.md).

## Add to an existing project

Inside an existing service, put `application.yaml` next to `groot.yaml`. You can omit the `application` header. Here the second service stays private.

```yaml
version: 1
modules:
  - name: shipping
    services:
      - name: quote
        transports: [http, mcp]
      - name: calculate-tax
```

Run `groot plan --json`, review the proposed graph, then run `groot apply --expect PLAN_ID`. An existing project also accepts `groot apply` if you intend to accept the current plan. A one-off preview uses the same analysis.

```sh
groot generate service shipping/estimate --dry-run --json
```

## What the declaration controls

The [version 1 schema](https://groot.techsavvyash.dev/spec/application/v1/application.schema.json) is embedded in the CLI. A declaration is a single YAML document with ordinary JSON-compatible values. Unknown fields, aliases and duplicate steps fail validation.

| Declaration | Effect |
| --- | --- |
| `application.template` | Choose a named bundled starter during creation, such as `books`. |
| `modules[].layout` | Choose `compact` or `split` for the one module entry point. Use the refactor command to move an existing declaration. |
| `ports.outbound` and `services[].requires` | Declare a storage or external capability, then inject it into a service using the native type system. |
| `ports.inbound` | Add named application ports. With `implementation: create` an additional port uses the existing provider. |
| `adapters[].implements` | Name a port or a list of ports. A standalone adapter binds by default. Use `bind: false` to generate an unbound implementation. |
| `adapters[].family` | Group alternatives for the same ports. Declare the default candidate first with `default: true`. All ports in the group share the selected instance. Set `driver: postgres` on a SQL candidate. |
| `services[].transports` | Register conventional HTTP and MCP handlers for the named service. |
| `transports.http` and `transports.mcp` | Choose independent operation names, `uses` lists and optional `controller` groups. HTTP accepts a literal `path` and `method`. MCP accepts a tool `name`. |
| `generate` | Append explicit native generator steps with `kind`, `target` and an optional `args` list. For a port or adapter the first argument is the direction. |

Use lower-case kebab-case names of at most 64 characters in the structured fields. For example, `payment-store` resolves to the native symbol `PaymentStore`. The starter accepts POST, PUT and PATCH JSON bodies and GET and DELETE query parameters. Choose a literal path of at most 512 characters outside the [reserved host paths](hosting.md). Path segments allow letters, digits, periods, underscores, tildes and hyphens. A segment cannot be `.` or `..`. Use native DTOs for richer inputs and [typed configuration](configuration.md) for deployment-specific addresses.

A family can replace the single adapter declaration in the example. The [complete split-module example](https://github.com/techsavvyash/groot/blob/main/tests/planning/repository.yaml) adds a second outbound port, a second inbound port on the same service, a GET route and a composed MCP tool.

```yaml
adapters:
  - {name: memory, implements: payment-store, family: repository, default: true}
  - {name: postgres, implements: payment-store, family: repository, driver: postgres}
```

Choose the family before creating the project. Changing a live binding requires a reviewed source edit. See [provider selection](providers.md) and [database migrations](migrations.md). A new adapter does not copy existing data.

## Review conflicts

Planning is additive. Removing a step leaves its code in place. Existing implementations and edited handlers remain authoritative. If the requested dependency, controller, port, HTTP method, route, tool name or driver differs from the native declaration, Groot reports a conflict. Review the change in source and generate a fresh plan. A changed template, lockfile or source graph can invalidate an earlier ID.

Keep the parent writable for staging. Install native dependencies before planning inside an existing project. Planning invokes native build tools and may resolve packages. Use a trusted checkout and keep secrets out of source files. Store tooling preferences in `groot.yaml` and operator values in [deployment configuration](configuration.md).

For older Go projects without `groot.yaml`, Groot uses the project directory name as the application name. Inspection, planning, Wire generation and development reloads keep that name across temporary copies. Applying a plan leaves the project manifest-free. To compare a change against a Git revision that lacks a manifest, [save an IR snapshot](queries.md) at the baseline revision.

The [bootstrap tests](https://github.com/techsavvyash/groot/blob/main/tests/planning/bootstrap.py) exercise stale IDs, collisions and repeat application. The [declaration tests](https://github.com/techsavvyash/groot/blob/main/tests/planning/declarative.py) compare actual injection, contract output and conflict handling in both languages. The [editing tests](https://github.com/techsavvyash/groot/blob/main/tests/planning/intent.py) cover controller and provider changes.

[Quickstart](quickstart.md) · [Generators](generation.md) · [Compiler](compiler.md)
