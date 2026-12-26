---
title: "15 · Preview and apply generation"
---

# Preview an architectural change

From a new Groot project, ask the CLI to preview a single operation. Run this from the directory containing `groot.yaml`.

```sh
groot generate service shipping/quote --dry-run --json
```

The response includes the project, language, steps, a content-based plan ID, file paths and hashes, and the provider graph before and after generation. No project file is written during preview. Give an agent this result to review without including the contents of configuration files.

## Plan a service

Create `application.yaml` next to `groot.yaml`. The [version 1 schema](https://groot-docs.vercel.app/spec/application/v1/application.schema.json) describes an additive request. Removing an item from this file leaves existing code in place.

```yaml
version: 1
modules:
  - name: shipping
    services:
      - name: quote
        transports: [http, mcp]
      - name: calculate-tax
```

Here `quote` is exposed through two transports. The second service stays private. The desired architecture goes in `application.yaml`, project settings go in `groot.yaml`, and operators keep deployment values in [configuration](configuration.md).

```sh
groot plan --json
groot apply --expect PLAN_ID
groot plan
groot check
groot test
```

Replace `PLAN_ID` with the reviewed `id`. Use `groot apply` without the flag only when you intend to accept the current plan. A second plan should say `No changes`. Edit the generated business logic and run the plan again. Existing implementations are preserved.

Existing filenames alone cannot satisfy a plan. If an existing tool uses Quote and the requested `--uses` now names Estimate, Groot reports a conflict and leaves the handler unchanged. Review that behavior change in source before reapplying the plan. The same check applies to controller ownership. See the [intent tests](https://github.com/techsavvyash/groot/blob/main/tests/planning/intent.py).

### Why a plan may change

Groot stages an isolated source tree next to the project to preserve relative dependency paths. It checks the current graph, runs the native generators, verifies wiring or TypeScript compilation and reanalyzes the result. It refuses removal or replacement of an existing provider. The CLI compares the plan identifier and checks the original files again before publishing the staged edits. Updating a template can change the result even when the specification has stayed the same. Regenerate and review the plan after a mismatch.

Keep the project parent writable and install native dependencies before planning. The staging directory is temporary. Keep `.env`, local overrides and credentials outside application source. Native build tools run during planning. Use a trusted checkout.

The [end-to-end test](https://github.com/techsavvyash/groot/blob/main/tests/planning/check.py) exercises both languages with dry runs, rejected IDs, handwritten edits, malformed requests and a second empty plan.

[Quickstart](quickstart.md) · [Compiler](compiler.md)
