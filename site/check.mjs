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
assert.equal(text(home.get("install-script")), "curl -fsSL https://groot-docs.vercel.app/install.sh | sh")
assert.equal(text(home.get("install-go")), "go install github.com/techsavvyash/groot/cmd/groot@latest")
const attrs = node => Object.fromEntries(node.attrs.map(a => [a.name, a.value]))
const tabs = [...home.values()].filter(node => attrs(node).role === "tab")
assert.deepEqual(tabs.map(text), ["curl", "go install", "Go", "Effect TypeScript"])
for (const [index, tab] of tabs.entries()) {
  const { id, "aria-controls": panelId, "aria-selected": selected, tabindex } = attrs(tab)
  const panel = attrs(home.get(panelId))
  assert.equal(selected, String(index === 0))
  assert.equal(tabindex ?? "0", index === 0 ? "0" : "-1")
  assert.equal(panel.role, "tabpanel")
  assert.equal(panel["aria-labelledby"], id)
  assert.equal("hidden" in panel, index !== 0)
}
const installer = read("install.sh")
assert.equal(installer, readFileSync(new URL("../scripts/install-binary.sh", import.meta.url), "utf8"))
assert.match(installer, /^version=v\d+\.\d+\.\d+$/m)
const platforms = [...installer.matchAll(/platform=([\w-]+); expected='[0-9a-f]{64}'/g)].map(match => match[1])
assert.deepEqual(platforms.sort(), ["darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"])
const search = JSON.parse(read("static/contentIndex.json"))
assert(search.documentation && search.index?.title === "Groot homepage", "Missing search entries")
console.log("Verified homepage commands and links across " + ids.size + " HTML pages")
