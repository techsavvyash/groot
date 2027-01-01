---
title: "MCP tools"
---

# Expose an MCP tool

An MCP tool gives an assistant a named action with input and output schemas. Use the [shipping quickstart](quickstart-go.md) or its [Effect equivalent](quickstart-typescript.md) to call a real tool without setting up an assistant.

## Register a tool

If you have a `Quote` service but no MCP adapter yet, run these commands. The shipping quickstarts already include this registration.

```sh
groot generate mcp shipping/quote
groot wire
```

Inspect the published name, description and schemas without starting a client.

```sh
groot mcp tools --json
```

Find `shipping_quote`. It accepts an object with a string named `value` and returns an object with a string named `result`. The HTTP URL is independent of this name.

## Call a tool

Start `groot dev` in your shipping project. A Streamable HTTP client connects to `http://127.0.0.1:8080/mcp`. You can also use curl with Bash or Zsh. Keep the following two blocks in the same second terminal.

First initialize a connection. The helper keeps the session header when the host provides one. This example uses the unauthenticated local starter.

```sh
mcp_url=http://127.0.0.1:8080/mcp
groot_mcp_request() {
  curl -fsS "$mcp_url" \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -H 'MCP-Protocol-Version: 2025-06-18' \
    -H "Mcp-Session-Id: $mcp_session" "$@"
}
mcp_session=''
mcp_session=$(groot_mcp_request -D - -o /dev/null \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"quote-demo","version":"1"}}}' \
  | awk 'tolower($1)=="mcp-session-id:" {gsub(/\r/,"",$2); print $2}')
groot_mcp_request -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Then call the quote tool.

```sh
groot_mcp_request \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"shipping_quote","arguments":{"value":"local"}}}'
```

Read `result.structuredContent` in the reply. After the price change in the quickstart it contains the same result as the HTTP endpoint.

```json
{"result":"USD 5.00"}
```

An unedited service returns `{"result":"local"}`. If the server restarts, initialize again before calling another tool. For a running Books project, use [its payment-plan tool](books-preview.md#4-compose-two-services-in-mcp) instead.

## Pick a different public name

Stop the server. Add another tool that depends on `Quote`.

```sh
groot generate mcp shipping/price --uses Quote --name get_shipping_price
groot wire
groot mcp tools --json
```

The operation is `operation:shipping/price`. Clients see `get_shipping_price`. Open `adapters/inbound/mcp/price.go` or `adapters/inbound/mcp/price.ts` inside the shipping module to edit the adapter. You can [compose several services](controllers.md) in one tool.

## Use stdio

For a local client that launches a subprocess, set its working directory to the project root and pass the following command and arguments.

```sh
groot run --transport mcp --mcp-mode stdio
```

The client communicates over standard input and output. Reserve stdout for the protocol. For a hosted assistant, see the [Heimdall guide](heimdall.md#connect-a-hosted-mcp-assistant) before accepting remote requests.
