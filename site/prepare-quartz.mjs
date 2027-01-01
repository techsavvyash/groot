// Apply these hooks to the pinned Quartz checkout only. A release with
// different hooks should make the build fail so the integration is reviewed.
import { readFileSync, writeFileSync } from "node:fs"

let path = "quartz/components/scripts/mermaid.inline.ts"
let source = readFileSync(path, "utf8")
function replaceOnce(original, updated) {
  if (source.includes(updated)) return
  if (source.split(original).length !== 2) throw new Error("Unexpected " + path + " at " + original)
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
// Without the theme stylesheet, keep the readable diagram source. Mermaid
// rejects empty color variables. Navigation can also cancel the import itself.
replaceOnce("  mermaidImport ||= await import(", `  if (!getComputedStyle(document.documentElement).getPropertyValue("--light").trim()) return
  mermaidImport ||= await import(`)
replaceOnce('    new URL("/static/mermaid.esm.min.mjs", location.origin).href\n  )',
  `    new URL("/static/mermaid.esm.min.mjs", location.origin).href
  ).catch(error => {
    if (!retired) throw error
  })`)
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

// A reader may switch chapters before the shared search index arrives.
// Only the active chapter should attach results and keyboard listeners.
path = "quartz/components/scripts/search.inline.ts"
source = readFileSync(path, "utf8")
replaceOnce("  const data = await fetchData", `  let retired = false
  window.addCleanup(() => { retired = true })
  const data = await fetchData
  if (retired) return`)
replaceOnce(`  searchButton.addEventListener("click", () => showSearch("basic"))
  window.addCleanup(() => searchButton.removeEventListener("click", () => showSearch("basic")))`,
  `  const openSearch = () => showSearch("basic")
  searchButton.addEventListener("click", openSearch)
  window.addCleanup(() => searchButton.removeEventListener("click", openSearch))`)
writeFileSync(path, source)

// Highlighting inserts a space on blank lines to preserve their height.
// Copy real blank lines so pasted Go and TypeScript pass whitespace checks.
path = "quartz/components/scripts/clipboard.inline.ts"
source = readFileSync(path, "utf8")
replaceOnce(').replace(/\\n\\n/g, "\\n")', ').replace(/\\n\\n/g, "\\n").replace(/^ +$/gm, "")')
writeFileSync(path, source)

// A long-lived tab must not morph new navigation markup into an old app.
// Older Quartz routers replace the unmarked stylesheet with the next page's.
// Preserve it only when we know both pages share the same assets.
path = "quartz/components/scripts/spa.inline.ts"
source = readFileSync(path, "utf8")
replaceOnce("  normalizeRelativeURLs(html, url)", `  normalizeRelativeURLs(html, url)
  const active = document.head.querySelector<HTMLLinkElement>("link[data-groot-docs]")
  const next = html.head.querySelector<HTMLLinkElement>("link[data-groot-docs]")
  if (!active || !next || active.href !== next.href) {
    if (isBack) window.location.replace(url)
    else window.location.assign(url)
    return
  }
  active.dataset.persist = next.dataset.persist = "true"`)
writeFileSync(path, source)
