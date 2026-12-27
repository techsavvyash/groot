// Apply these hooks to the pinned Quartz checkout only. A release with
// different hooks should make the build fail so the integration is reviewed.
import { readFileSync, writeFileSync } from "node:fs"

const path = "quartz/components/scripts/mermaid.inline.ts"
let source = readFileSync(path, "utf8")
function replaceOnce(original, updated) {
  if (source.includes(updated)) return
  if (source.split(original).length !== 2) throw new Error("Unexpected Quartz Mermaid source at " + original)
  source = source.replace(original, updated)
}

replaceOnce(
  '"https://cdnjs.cloudflare.com/ajax/libs/mermaid/11.4.0/mermaid.esm.min.mjs"',
  'new URL("/static/mermaid.esm.min.mjs", location.origin).href',
)

// The router removes the old article while a diagram may still be loading
// or measuring nodes. Only abandon a render that belongs to a retired page.
replaceOnce("  if (nodes.length === 0) return", `  if (nodes.length === 0) return
  let retired = false
  window.addCleanup(() => { retired = true })`)
replaceOnce("  const mermaid = mermaidImport.default", `  if (retired) return
  const mermaid = mermaidImport.default`)
replaceOnce("    await mermaid.run({ nodes })", `    try {
      await mermaid.run({ nodes })
    } catch (error) {
      if (!retired) throw error
    }`)
replaceOnce("  await renderMermaid()", `  await renderMermaid()
  if (retired) return`)

writeFileSync(path, source)
