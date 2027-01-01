# books-go agent guide

- This is a read-only invoice preview. Keep prices in integer paise. Change pricing in `internal/invoices/domain/price.go` and test HTTP and MCP for the same total.
- Preserve `api/openapi.json` and `api/mcp.json` as reviewable snapshots. After deliberate contract changes run `groot wire` and `groot contracts export`, inspect the diff and run `groot contracts check`.
- Add workflow evidence in the invoices module's `groot.model.yaml` when exposing a new operation. Confirm coverage with `groot inspect --full --json`.
- Run Groot commands from the project root and read `groot.yaml` for project settings.
- Put domain rules, application services and ports under `internal/<module>`. Keep inbound and outbound adapters separate and respect module imports and exports.
- Keep domain, application and ports independent of Groot, transport, storage drivers and OpenTelemetry. Put I/O in adapters.
- Declare providers and bindings in the module and bootstrap packages. Pass context through operations and release acquired resources.
- Preview a change with `groot generate service tracking/lookup --dry-run`, using an unused module and operation name. When `groot.yaml` contains a `plan`, preview it with `groot plan`.
- Commit `.groot/state.json` and any pinned `.groot/runtime/` with generated code. Leave them under Groot's control. Use `groot clean` to clear only `.groot/tmp/`.
- Declare typed module configuration and run `groot config sync`. Keep secrets in the environment and local overrides in `config/local.yaml`.
- For projects using Heimdall, compare `groot access heimdall --json` with the reviewed permission map after wiring changes. Keep the SDK in bootstrap and resolve new grants against the product manifest.
- Run `groot wire` after changing declarations or the provider graph. Run `groot check`, `groot test`, `groot build` and `groot doctor` before delivery. The native test command is `go test ./...`.
- If a check fails, read its diagnostic and use `groot explain GRTNNN`. Run `groot wire` after declaration changes and `groot config validate` for settings failures. Leave generated wiring under Groot's control.
