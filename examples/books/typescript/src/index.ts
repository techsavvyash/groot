if (process.env.GROOT_MCP_STDIO === "1" || /^[tT](?:rue|RUE)?$/.test(process.env.GROOT_MCP_STDIO ?? "") || (!process.env.GROOT_MCP_STDIO && process.env.GROOT_MCP_TRANSPORT === "stdio")) console.log = (...values: unknown[]) => console.error(...values)
await import("./bootstrap/composition.generated.js")
