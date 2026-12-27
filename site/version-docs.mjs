import { createHash } from "node:crypto"
import { readdirSync, readFileSync, writeFileSync } from "node:fs"

// A single revision keeps the chapter markup, styles, scripts and icons together.
// Root-relative URLs retain their query when Quartz rebases links during navigation.
const hash = createHash("sha256")
for (const input of ["docs-shell.tsx", "quartz/components/scripts/mermaid.inline.ts",
  "public/index.css", "public/prescript.js",
  "public/postscript.js", "public/forest/explorer.svg"]) {
  hash.update(readFileSync(input))
}
const version = hash.digest("hex").slice(0, 16)
for (const file of readdirSync("public", { recursive: true })) {
  if (!file.endsWith(".html") || file === "index.html") continue
  const path = "public/" + file
  const html = readFileSync(path, "utf8")
    // Inline Sass maps contain absolute paths from the machine building the site.
    .replace(/\/\*# sourceMappingURL=data:application\/json;[^*]+\*\//g, "")
    .replace(/<link href="\.?\/index\.css" rel="stylesheet" type="text\/css" data-persist="true"\/>/,
      `<link href="/index.css?v=${version}" rel="stylesheet" data-groot-docs/>`)
    .replace(/<script src="\.?\/((?:pre|post)script\.js)"/g, `<script src="/$1?v=${version}"`)
    .replaceAll('href="/forest/explorer.svg#', `href="/forest/explorer.svg?v=${version}#`)
  writeFileSync(path, html)
}
