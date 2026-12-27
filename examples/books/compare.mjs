#!/usr/bin/env node
// Compare two already-running Books Preview servers using only their public APIs.
import { isDeepStrictEqual } from 'node:util'

const args = process.argv.slice(2)
if (args.length > 2 || args.some((port) => !/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535)) {
  console.error('Usage: node examples/books/compare.mjs [go-port] [effect-port]')
  process.exit(1)
}

const ports = [args[0] ?? '8080', args[1] ?? '8081']
const toolName = 'preview_payment_plan'
const amount = (paise) => `₹${(paise / 100).toFixed(2)}`

async function eventJSON(response) {
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let pending = ''
  try {
    while (true) {
      const { value, done } = await reader.read()
      pending += decoder.decode(value, { stream: !done })
      let newline
      while ((newline = pending.indexOf('\n')) !== -1) {
        const line = pending.slice(0, newline).trimEnd()
        pending = pending.slice(newline + 1)
        if (line.startsWith('data:') && line.slice(5).trim()) return JSON.parse(line.slice(5).trim())
      }
      if (done) throw new Error('MCP event stream ended without a response')
    }
  } finally {
    await reader.cancel()
  }
}

async function inspect(label, port) {
  const base = `http://127.0.0.1:${port}`
  let session
  let protocol
  let id = 0
  async function request(path, body, headers = {}) {
    const response = await fetch(base + path, {
      redirect: 'error',
      method: body === undefined ? 'GET' : 'POST',
      headers: { ...(body === undefined ? {} : { 'content-type': 'application/json' }), ...headers },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(10000),
    })
    if (!response.ok) throw new Error(`${path} returned HTTP ${response.status}`)
    session = response.headers.get('mcp-session-id') ?? session
    if (response.status === 202 || response.status === 204) return undefined
    return response.headers.get('content-type')?.includes('text/event-stream')
      ? eventJSON(response) : response.json()
  }
  async function rpc(method, params = {}, notification = false) {
    const message = { jsonrpc: '2.0', method, params, ...(!notification && { id: ++id }) }
    const reply = await request('/mcp', message, {
      accept: 'application/json, text/event-stream',
      ...(session && { 'mcp-session-id': session }),
      ...(protocol && { 'mcp-protocol-version': protocol }),
    })
    if (notification) return
    if (reply?.error || reply?.id !== id || !reply?.result) throw new Error(`MCP ${method} failed`)
    return reply.result
  }

  const preview = await request('/v1/invoices/preview', { quantity: 12, unit_price_paise: 10000 })
  const plans = await request('/v1/payment-plans')
  const initialized = await rpc('initialize', {
    protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'books-compare', version: '1' },
  })
  protocol = initialized.protocolVersion
  await rpc('notifications/initialized', {}, true)
  const { tools } = await rpc('tools/list')
  const tool = tools.find((item) => item.name === toolName)
  if (!tool) throw new Error(`MCP tool ${toolName} is missing`)
  const result = await rpc('tools/call', { name: toolName, arguments: { units: 12, price_paise: 10000, payments: 3 } })
  if (result.isError || !result.structuredContent) throw new Error(`MCP tool ${toolName} failed`)
  const plan = result.structuredContent
  const parts = plan.instalments_paise
  if (!Array.isArray(plans.counts) || !Array.isArray(parts) || parts.length !== 3 ||
      ![preview.subtotal_paise, preview.discount_paise, preview.total_paise, ...parts].every(Number.isSafeInteger) ||
      preview.subtotal_paise - preview.discount_paise !== preview.total_paise ||
      preview.total_paise !== plan.total_paise || parts.reduce((a, b) => a + b, 0) !== plan.total_paise) {
    throw new Error(`${label} HTTP and MCP results do not reconcile`)
  }
  console.log(`\n${label} (127.0.0.1:${port})`)
  console.log(`  POST /v1/invoices/preview: ${amount(preview.subtotal_paise)} − ${amount(preview.discount_paise)} discount = ${amount(preview.total_paise)}`)
  console.log(`  GET /v1/payment-plans: ${plans.counts.join(', ')} payments`)
  console.log(`  MCP ${tool.name}: ${plan.instalments_paise.map(amount).join(' + ')} = ${amount(plan.total_paise)}`)
  if (tool._meta?.['groot.dev/operationId']) console.log(`  Tool operation: ${tool._meta['groot.dev/operationId']}`)
  return { preview, plans, plan }
}

try {
  const go = await inspect('Go', ports[0])
  const effect = await inspect('Effect', ports[1])
  const same = isDeepStrictEqual(go, effect)
  console.log(`\nParity: ${same ? 'matching results' : 'results differ'}`)
  if (!same) process.exitCode = 1
} catch (error) {
  console.error(`\nComparison failed: ${error.message}. Start both Books servers on 127.0.0.1:${ports[0]} and 127.0.0.1:${ports[1]}, then try again.`)
  process.exitCode = 1
}
