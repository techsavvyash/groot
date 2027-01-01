---
title: "Troubleshooting"
---

# Troubleshoot a project

Run the failing command in the directory with `groot.yaml`. Start with the first diagnostic. Check the CLI version and the project before editing generated files.

```sh
command -v groot
groot version --json
groot check --json
```

If a diagnostic includes a rule number, pass it to `groot explain`. For example, `groot explain GRT101` explains the [architecture rule](domain.md#see-the-boundary-check-fail) and how to repair it.

## Command not found or wrong version

For a Go install, check `go env GOBIN`. If it is empty, look in the first GOPATH entry's `bin` directory. For the curl installer, use the directory the installer printed. `type -a groot` in Bash or Zsh lists additional copies that might be winning on your PATH.

If `groot help` lacks `clean`, `project migrate` or build-time provider flags, use the [development installation](quickstart.md#using-go). `groot upgrade` follows published binary releases. An application runtime update is a [separate operation](quickstart.md#upgrade-a-pinned-runtime).

## A new project will not start

- **Target directory exists.** Choose a new project name or open the project already there. Check the contents before moving anything.
- **Missing dependencies.** For a fresh TypeScript checkout, run `npm ci`. For Go, run `go mod download`. Verify the runtime under `.groot/runtime/` is present for a pinned project.
- **Port occupied.** Start `GROOT_ADDR=127.0.0.1:8081 groot dev` and use 8081 in the request.
- **Unknown module.** Create the owning module before generating a standalone port. For shipping, use `groot generate module shipping --layout compact` once.
- **Project is busy.** Stop `groot dev` and wait for active commands before cleanup or migration.

## A route or tool is missing

```sh
groot routes
groot mcp tools --json
groot inspect providers --json
```

A service needs an inbound adapter to appear in either inventory. Verify the module is registered by the [application root](project-layout.md#open-the-application). Check the selected launch mode and transport settings. For MCP, confirm you are calling the tool's public name, such as `shipping_quote`. Stdio launches no HTTP listener.

## My edit is not visible

Look for the last successful activation in the `groot dev` terminal. An unsuccessful reload leaves the old process serving traffic. Fix the compiler or readiness error and try the [same request](development.md#edit-and-reload) again.

After changing dependencies or registrations, run `groot wire` and `groot check`. If the generated service test still expects its original input, replace the echo assertion with [a test of the new rule](testing.md).

## Generated file modified

Review `git status --short` and the named file's diff. Move deliberate business edits into application-owned source. Recover the original generated file and `.groot/state.json` from the same known-good revision before regenerating. Never paste a new checksum over an ownership warning.

If two plans or legacy records conflict, use [project migration](quickstart.md#upgrade-an-existing-project) in dry-run mode first. `groot clean` cannot repair edited source or state.

## Unsupported native schema check

Check the TypeScript handler at the reported location. Use a [supported schema constraint](validation.md#set-input-constraints) for input validation. Keep rules that need application state or a lookup in the service. Run `groot wire` and review the contract again.

## A contract is missing or stale

Run `groot openapi --json` and `groot mcp tools --json` to inspect the proposed public surface. If the change is intended, [export and review both snapshots](openapi.md#track-a-contract). Otherwise fix the route or schema and run `groot contracts check` again.

## A database check fails

Check which provider the current environment selects with `groot inspect providers --env test --json`. For a local shipping exercise, select memory. For PostgreSQL, verify that the service and [migration role](migrations.md#review-and-apply-migrations) target the same database and schema. Keep connection strings out of logs and issue reports.

## A browser request fails

Try the [preflight example](middleware.md#send-a-preflight). If the preflight succeeds and the actual request returns 401, check the [access configuration](heimdall.md#diagnose-access-failures). For a request body rejection, inspect [field errors](validation.md) or [route limits](hosting.md#set-limits-per-route).

## Report a reproducible problem

Include the CLI version, language and runtime versions, the smallest relevant command sequence, expected result and redacted diagnostic in a [Groot issue](https://github.com/techsavvyash/groot/issues). Remove private headers, connection strings and business data.
