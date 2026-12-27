// Verify the actual output, including the URLs that cross from the homepage to Quartz.
import assert from "node:assert/strict"
import { readFileSync, readdirSync, statSync } from "node:fs"
import { createRequire } from "node:module"
import { resolve } from "node:path"

// Use the HTML parser pinned in the Quartz lockfile.
const quartz = createRequire(new URL("../.quartz/package.json", import.meta.url))
const { parse } = quartz("parse5")
const root = resolve(import.meta.dirname, "../.quartz/public")
const origin = "https://groot-docs.vercel.app"
const read = path => readFileSync(resolve(root, path), "utf8")
const ids = new Map()
const links = []

function text(node) {
  return node.value ?? (node.childNodes ?? []).map(text).join("")
}

function visit(node, file) {
  const attrs = Object.fromEntries((node.attrs ?? []).map(a => [a.name, a.value]))
  if (attrs.id) ids.get(file).set(attrs.id, node)
  const url = attrs.href ?? attrs.src ?? (attrs.property === "og:image" && attrs.content)
  if (url) links.push([file, url])
  for (const child of node.childNodes ?? []) visit(child, file)
}

for (const file of readdirSync(root, { recursive: true })) {
  if (!file.endsWith(".html")) continue
  ids.set(file, new Map())
  visit(parse(read(file)), file)
}
for (const match of read("home/home.css").matchAll(/url\(["']?([^"')]+)["']?\)/g)) {
  links.push(["home/home.css", match[1]])
}
for (const [file, target] of links) {
  const url = new URL(target, origin + "/" + file)
  if (url.origin !== origin) continue
  const path = decodeURIComponent(url.pathname.slice(1)) || "index"
  const output = ids.has(path + ".html") ? path + ".html" : path
  const reason = file + " links to " + target
  assert(statSync(resolve(root, output), { throwIfNoEntry: false })?.isFile(), reason)
  if (url.hash && ids.has(output)) {
    assert(ids.get(output).has(decodeURIComponent(url.hash.slice(1))), reason)
  }
}

const home = ids.get("index.html")
assert(home.has("start") && home.has("features"), "Missing homepage")
assert(ids.get("documentation.html")?.has("groot-system-design"), "Missing design overview")
for (const language of ["go", "typescript"]) {
  assert.equal(text(home.get(language + "-commands")),
    "groot new books --template books --lang " + language + "\ncd books && groot dev")
}
const search = JSON.parse(read("static/contentIndex.json"))
assert(search.documentation && search.index?.title === "Groot homepage", "Missing search entries")
console.log("Verified homepage commands and links across " + ids.size + " HTML pages")
