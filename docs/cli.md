---
title: "CLI reference"
---

# Groot CLI reference

Use `groot help` for the commands in your installed version. This page follows [the development CLI](quickstart.md#using-go). Work from the project directory unless creating a project, managing the installed CLI or inspecting a workspace.

Each section starts with a concrete example and ends with the accepted syntax. In the syntax, square brackets indicate optional values, `|` separates choices and `...` means repeatable. Replace `FEATURE` with a module name such as `shipping`. Use `shipping/quote` for a module and operation together.

## Start a project

List the installed templates or create a service. [Run Books](quickstart.md#run-a-complete-example) for a working example, or start empty in [Go](quickstart-go.md) or [TypeScript](quickstart-typescript.md).

```sh
groot new shipping-go --lang go
```

```text
groot templates [--json]
groot new [--lang go|typescript] [--template NAME] [--framework dir] [--module path] [--pin-runtime] name
```

## Generate code

Generate a [feature](generation.md) or reorganize [module declarations](modules.md). `--requires` injects outbound ports into a service. `--uses` selects the inbound ports an adapter can call. Preview a generator before writing files.

```sh
groot generate service shipping/quote --dry-run --json
```

```text
groot generate service feature/name [--requires PORT[,PORT]]
groot generate http feature/name [--uses PORT[,PORT]] [--controller NAME] [--method METHOD] [--path PATH]
groot generate mcp feature/name [--uses PORT[,PORT]] [--controller NAME] [--name TOOL]
groot generate module FEATURE [--layout compact|split]
groot generate port inbound feature/name [--implementation SERVICE]
groot generate port outbound feature/name
groot generate adapter outbound feature/name --implements PORT[,PORT] [--bind] [--driver postgres]
groot generate adapter outbound feature/name --family NAME [--implements PORT[,PORT]] [--default] [--driver postgres]
groot generate config FEATURE
groot generate errors FEATURE
groot generate error FEATURE/name --kind invalid|not_found|conflict|precondition_failed|unavailable [--detail name:type]...
groot generate ... --dry-run [--json]
groot refactor module FEATURE --layout compact|split
```

## Plan and apply

Review a [declarative plan](planning.md) and copy its `id` into `--expect`. Creating a project through a plan requires that ID. Repeat the same language and project overrides on apply.

```sh
groot plan --json
```

```text
groot plan [groot.yaml] [--lang go|typescript] [--project NAME] [--module PATH] [--json]
groot apply [groot.yaml] [--lang go|typescript] [--project NAME] [--module PATH] [--expect ID] [--json]
```

## Wire and check

Regenerate the composition after provider changes. Run `check` against the committed project to catch stale code or architecture violations. Use the rule number from the diagnostic.

```sh
groot check --json
groot explain GRT101
```

```text
groot wire
groot check [--json]
groot explain GRTNNN [--json]
```

## Run a service

Choose [development reloads](development.md) or a single process. Without a flag the enabled transport profile applies. For a local subprocess select [MCP over stdio](mcp.md#use-stdio).

```sh
groot dev --transport http,mcp
```

```text
groot dev [--transport http|mcp|http,mcp] [--mcp-mode http|stdio]
groot run [--transport http|mcp|http,mcp] [--mcp-mode http|stdio]
```

## Inspect and compare

Inspect the service, trace its dependencies, [review impact](queries.md) or observe [recent traffic](telemetry.md). Copy a canonical ID from the model when a short name is ambiguous.

```sh
groot inspect --full --json
groot inspect service operation:shipping/quote
groot impact port:shipping/inbound/Quote
```

```text
groot inspect [--ir-version 1.0|2.0 | --full] [--env ENV] [--json]
groot inspect module|service|provider|providers|workflow|errors|config [ID] [--json]
groot inspect service ID --live [--json]
groot inspect providers [--env ENV] [--json]
groot graph [workflow ID] [--json|--mermaid] [--env ENV]
groot impact [application|port] ID
groot context ID
groot diff [--workspace] --base FILE_OR_GITREF [--json] [--fail-on breaking]
```

## Review a workspace

Inspect [relationships across services](queries.md#inspect-several-applications-together) from the workspace root. Use the registered service name for impact queries.

```sh
groot workspace check
```

```text
groot workspace inspect|graph|check
groot workspace impact SERVICE[/ID] [--json]
```

## Inspect HTTP and MCP

Review [registered HTTP paths](http.md) and [MCP tools](mcp.md). Export reviewed [API contracts](openapi.md) once before checking them for drift.

```sh
groot routes
groot openapi --json
groot mcp tools --json
```

```text
groot routes [--env ENV] [--json]
groot openapi [--env ENV] [--json]
groot mcp tools|export [--env ENV] [--json]
groot contracts export|check [--json]
```

## Configure a service

Use `sync` to update configuration files. Use `validate` to check one environment without rewriting them. The [configuration guide](configuration.md) covers precedence, secrets and live updates.

```sh
groot config list
groot config validate --env test
```

```text
groot config list|schema|sync|validate|explain KEY|diff ENV ENV [--json] [--env ENV]
```

## Review access

Export the operation inventory or verify an access map against a [Heimdall](heimdall.md) manifest. Run this inside a project with declared operations.

```sh
groot access heimdall --json
```

```text
groot access heimdall [--json]
groot access heimdall --check FILE [--manifest FILE] [--json]
```

## Manage the database

Check storage contracts or review [SQL migrations](migrations.md). Plan first. Supply the reviewed ID when applying a schema change. For the format of `groot.yaml` use [project migration](#manage-project-files).

```sh
groot migrate plan --schema public --json
```

```text
groot storage check [ID]
groot migrate plan|status|verify [--schema NAME] [--json]
groot migrate apply [--schema NAME] [--expect ID] [--allow-destructive] [--json]
```

## Test and package

Run a [provider test](testing.md), create a [portable application](build.md) and inspect the finished artifact. A build with no provider flags resolves configured choices on startup.

```sh
groot test
groot build
groot doctor --json
```

```text
groot test [--provider FAMILY=CANDIDATE | --all-providers]
groot build [--provider MODULE/FAMILY=CANDIDATE ...]
groot doctor [--json]
```

## Manage project files

[Migrate legacy files](quickstart.md#upgrade-an-existing-project) to `groot.yaml` and `.groot/state.json`. `clean` removes only `.groot/tmp/`. Stop `groot dev` first.

```sh
groot project migrate --dry-run
groot clean --dry-run
```

```text
groot project migrate [--dry-run] [--json]
groot clean [--dry-run] [--json]
```

## Upgrade tooling

`upgrade` checks or updates the installed binary. [Runtime update](quickstart.md#upgrade-a-pinned-runtime) changes a project's pinned runtime after review. These are independent operations.

```sh
groot version --json
groot upgrade --check
groot runtime update --dry-run --json
```

```text
groot version [--json]
groot upgrade [--check | --dry-run] [--json]
groot runtime update [--dry-run] [--expect ID] [--json]
```
