import assert from "node:assert/strict"
import { test } from "node:test"
import { startupOptions, stdioEnabled } from "../src/project.ts"

test("MCP stdio profile accepts Go boolean flags and validates before startup", () => {
  for (const value of ["1", "t", "T", "true", "True", "TRUE"]) assert.equal(stdioEnabled({ GROOT_MCP_STDIO: value }), true)
  for (const value of ["0", "f", "F", "false", "False", "FALSE"]) assert.equal(stdioEnabled({ GROOT_MCP_STDIO: value, GROOT_MCP_TRANSPORT: "stdio" }), false)
  assert.equal(stdioEnabled({ GROOT_MCP_TRANSPORT: "stdio" }), true)
  assert.throws(() => stdioEnabled({ GROOT_MCP_STDIO: "secret-invalid-value" }), error => error instanceof Error && error.message === "invalid GROOT_MCP_STDIO")
  assert.throws(() => startupOptions("/nonexistent/groot.yaml", { GROOT_MCP_STDIO: "true", GROOT_MCP_ENABLED: "false" }), /MCP transport is disabled/)
  assert.deepEqual(startupOptions("/nonexistent/groot.yaml", { GROOT_MCP_STDIO: "true" }), { http: false, mcp: true, configDirectory: "config" })
  assert.deepEqual(startupOptions("/nonexistent/groot.yaml", { GROOT_HTTP_ENABLED: "f", GROOT_MCP_ENABLED: "1" }), { http: false, mcp: true, configDirectory: "config" })
  assert.throws(() => startupOptions("/nonexistent/groot.yaml", { GROOT_MCP_STDIO: "true", GROOT_HTTP_ENABLED: "invalid" }), /GROOT_HTTP_ENABLED/)
})
