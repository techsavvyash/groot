// Verify the actual output, including the URLs that cross from the homepage to Quartz.
import assert from "node:assert/strict"
import { releaseManifest } from "./release-manifest.mjs"
import { readFileSync, readdirSync, statSync } from "node:fs"
import { createRequire } from "node:module"
import { resolve } from "node:path"

// Use the HTML parser pinned in the Quartz lockfile.
const quartz = createRequire(new URL("../.quartz/package.json", import.meta.url))
const { parse } = quartz("parse5")
const root = resolve(import.meta.dirname, "../.quartz/public")
const origin = "https://groot.techsavvyash.dev"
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
  const html = read(file)
  assert(!html.includes("sourceMappingURL=data:"), file + " contains an inline source map")
  visit(parse(html), file)
}
for (const stylesheet of ["home/home.css", "index.css"]) {
  for (const match of read(stylesheet).matchAll(/url\(["']?([^"')]+)["']?\)/g)) {
    links.push([stylesheet, match[1]])
  }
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

// Match every synopsis in the public CLI, including optional arguments.
// This check also runs on the documentation host without a Go installation.
const source = readFileSync(new URL("../internal/cli/cli.go", import.meta.url), "utf8")
const usage = source.split("const usage = `Usage:\n")[1].split("`")[0]
const commands = usage.trim().split("\n").map(line => line.trim())
const guide = readFileSync(new URL("../docs/cli.md", import.meta.url), "utf8")
const documented = [...guide.matchAll(/^```text\n([\s\S]*?)^```$/gm)]
  .flatMap(match => match[1].trim().split("\n"))
assert.deepEqual(documented.sort(), commands.sort(), "Keep the command reference in sync with groot help")

const home = ids.get("index.html")
assert(home.has("start") && home.has("features"), "Missing homepage")
assert(ids.get("design.html")?.has("groot-system-design"), "Missing design overview")
assert(ids.get("documentation.html")?.has("groot-documentation"), "Missing documentation home")
for (const language of ["go", "typescript"]) {
  assert.equal(text(home.get(language + "-commands")),
    "groot new books --template books --lang " + language + "\ncd books && groot dev")
}
assert.equal(text(home.get("install-script")), "curl -fsSL https://groot.techsavvyash.dev/install.sh | sh")
assert.equal(text(home.get("install-go")), "go install github.com/techsavvyash/groot/cmd/groot@latest")
const attrs = node => Object.fromEntries(node.attrs.map(a => [a.name, a.value]))
const chapters = [...ids.keys()].filter(file => !["index.html", "404.html"].includes(file))
function descendants(node, tag) {
  if (node.tagName === tag) return [node]
  return (node.childNodes ?? []).flatMap(child => descendants(child, tag))
}
const symbols = descendants(parse(read("forest/explorer.svg")), "symbol").map(node => attrs(node).id)
assert.deepEqual(symbols.sort(), ["folder", "folder-open", ...chapters.map(file => file.slice(0, -5))].sort(),
  "Give each chapter its own pixel icon in forest/explorer.svg")
const revision = read("documentation.html").match(/href="\/index\.css\?v=([a-f0-9]{16})"/)?.[1]
assert(revision, "Missing versioned docs stylesheet")
for (const file of [...chapters, "404.html"]) {
  const html = read(file)
  assert(html.includes(`<link href="/index.css?v=${revision}" rel="stylesheet" data-groot-docs/>`),
    file + " must let the router check the stylesheet before persisting it")
  for (const script of ["prescript", "postscript"]) {
    assert(html.includes(`src="/${script}.js?v=${revision}"`), file + " mixed documentation versions")
  }
}
const sprite = "/forest/explorer.svg?v=" + revision + "#"
function checkIcon(node, name, width, height, file) {
  const icons = descendants(node, "svg").map(attrs).filter(icon => icon.class === name)
  assert.equal(icons.length, 1, file + " missing " + name)
  assert.deepEqual([icons[0].width, icons[0].height], [String(width), String(height)],
    file + " needs a compact " + name + " before the stylesheet loads")
}
for (const file of chapters) {
  const elements = ids.get(file)
  for (const id of ["chapter", "chapters", "docs-menu", "docs-theme"]) {
    assert(elements.has(id), file + " missing " + id)
  }
  const folders = descendants(elements.get("chapters"), "details")
  const expanded = folders.filter(folder => "open" in attrs(folder))
  assert.equal(expanded.length, 1, file + " should open one folder on arrival")
  for (const folder of folders) {
    const [summary] = descendants(folder, "summary")
    assert(summary && text(summary).trim(), file + " missing folder label")
    checkIcon(summary, "folder-icon", 24, 22, file)
    assert.deepEqual(descendants(summary, "use").map(node => attrs(node).href),
      [sprite + "folder", sprite + "folder-open"])
  }
  const files = folders.flatMap(folder => descendants(folder, "a"))
  for (const entry of files) {
    checkIcon(entry, "file-icon", 18, 18, file)
    assert.deepEqual(descendants(entry, "use").map(node => attrs(node).href),
      [sprite + attrs(entry).href.slice(1)], file + " incorrect file icon")
  }
  const entries = files.map(attrs)
  assert.equal(entries.filter(a => a["aria-current"] === "page").length, 1, file + " should highlight one chapter")
  const current = descendants(expanded[0], "a").map(attrs).filter(a => a["aria-current"] === "page")
  assert.deepEqual(current.map(a => a.href), ["/" + file.slice(0, -5)], file + " incorrect active chapter")
  const destinations = entries.map(a => a.href.slice(1) + ".html")
  assert.deepEqual(destinations.sort(), [...chapters].sort(), file + " missing or duplicate chapter")
  assert.equal(attrs(elements.get("docs-menu"))["aria-controls"], "chapters")
  assert(read(file).includes(origin + "/" + file.slice(0, -5)), file + " incorrect public page URL")
}
assert(ids.get("quickstart.html").has("upgrade-the-cli"), "Missing upgrade guide")
assert(read("index.css").includes("prefers-reduced-motion"), "Missing reduced motion support")
assert(read("index.html").includes('rel="canonical" href="' + origin + '/"'), "Incorrect homepage canonical URL")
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
const release = releaseManifest(installer)
assert.deepEqual(JSON.parse(read("cli/latest.json")), release, "Release manifest differs from installer")
const search = JSON.parse(read("static/contentIndex.json"))
assert(search.documentation && search.index?.title === "Groot homepage", "Missing search entries")
assert(search.quickstart.content.includes("@" + release.version), "Pin the Go installation example to the published release")
for (const [slug, entry] of Object.entries(search)) {
  assert(!entry.content.includes("cmd/groot@main"), slug + " must use a released CLI")
}
for (const lang of ["go", "typescript"]) {
  const lesson = search["quickstart-" + lang]
  assert(lesson?.content.includes("groot dev") && lesson.content.includes("USD 5.00"), "Incomplete " + lang + " walkthrough")
}
for (const term of ["groot clean", "groot project migrate", ".groot/state.json"]) {
  assert(search.quickstart?.content.includes(term), "Missing project guide search term " + term)
}
// Editors follow the project schema's relative references from the public site.
const project = JSON.parse(read("spec/project/v2/project.schema.json"))
assert.equal(project.$id, origin + "/spec/project/v2/project.schema.json")
for (const { $ref } of Object.values(project.properties.plan.properties)) {
  const target = new URL($ref, project.$id)
  assert.equal(target.origin, origin)
  const schema = JSON.parse(read(target.pathname.slice(1)))
  assert.equal(schema.$id, target.origin + target.pathname)
  const keys = target.hash.slice(2).split("/")
  assert(keys.reduce((value, key) => value?.[key], schema), "Unresolved project schema reference " + $ref)
}
console.log("Verified homepage, release feed, project schemas, " + chapters.length + " chapters and links across " + ids.size + " HTML pages")
