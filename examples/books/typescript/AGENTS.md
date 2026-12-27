# books agent guide

- Run Groot commands from the project root and read `groot.yaml` for project settings.
- Put domain rules, application services and ports under `src/modules/<module>`. Keep inbound and outbound adapters separate and respect module imports and exports.
- Keep domain, application and ports independent of `@groot`, Node I/O, transport, storage drivers and OpenTelemetry. Put I/O in adapters.
- Return Effects from application services. Avoid `Effect.run*`, unmanaged promises and async I/O in core. Use Context service tags and scoped Layers at composition, and release resources through Effect scope.
- Edit native module and bootstrap declarations. Leave `src/bootstrap/composition.generated.ts` generated.
- Preview a change with `groot generate service tracking/lookup --dry-run`, using an unused module and operation name. When an `application.yaml` is present, use `groot plan` to preview it.
- Declare typed module configuration and run `groot config sync`. Keep secrets in the environment and local overrides in `config/local.yaml`.
- Run `groot wire` after changing declarations or the provider graph. Run `groot check`, `groot test`, `groot build` and `groot doctor` before delivery. The native test command is `npm test`.
- If a check fails, read its diagnostic and use `groot explain GRTNNN`. Run `groot wire` after declaration changes and `groot config validate` for settings failures. Leave generated wiring under Groot's control.
