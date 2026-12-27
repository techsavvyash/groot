#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
revision=d25a6eabf96751ffca56f8a8139272def7a65041
mkdir -p .quartz
cd .quartz
if [[ ! -f quartz/bootstrap-cli.mjs ]]; then
  curl -fsSL "https://codeload.github.com/jackyzha0/quartz/tar.gz/$revision" | tar -xz --strip-components=1
fi
if [[ ! -x node_modules/.bin/esbuild ]]; then
  npm ci --no-audit --no-fund
fi
if [[ ! -f quartz/static/mermaid.esm.min.mjs ]]; then
  npm pack mermaid@11.4.0 --silent
  tar -xzf mermaid-11.4.0.tgz -C quartz/static --strip-components=2 package/dist/mermaid.esm.min.mjs package/dist/chunks/mermaid.esm.min
  tar -xOf mermaid-11.4.0.tgz package/LICENSE > quartz/static/mermaid-license.txt
  find quartz/static/chunks -name '*.map' -delete
fi
node ../site/prepare-mermaid.mjs
cp ../site/quartz.*.ts ../site/docs-shell.tsx ../site/docs.inline.ts .
cp ../site/custom.scss quartz/styles/
cp ../site/homepage/art/icon.png quartz/static/icon.png
cp ../site/og-image.png quartz/static/og-image.png
node quartz/bootstrap-cli.mjs build -d ../docs -o public
# Inline Sass maps contain absolute paths from the machine building the site.
node --input-type=module <<'JS'
import { readdirSync, readFileSync, writeFileSync } from "node:fs"
for (const file of readdirSync("public", { recursive: true })) {
  if (!file.endsWith(".html")) continue
  const path = "public/" + file
  const html = readFileSync(path, "utf8")
  const clean = html.replace(/\/\*# sourceMappingURL=data:application\/json;[^*]+\*\//g, "")
  if (clean !== html) writeFileSync(path, clean)
}
JS
cp -R quartz/static/. public/static/
cp LICENSE.txt public/static/quartz-license.txt
# Quartz indexes docs/index.md for search. The same URL serves the interactive homepage.
cp ../site/homepage/index.html public/
cp ../scripts/install-binary.sh public/install.sh
node ../site/release-manifest.mjs public/install.sh public/cli/latest.json
mkdir -p public/home public/forest
cp ../site/forest/*.svg public/forest/
cp -R ../site/homepage/{art,vendor,home.css,home.js} public/home/
for schema in ../spec/*/v*/*.schema.json; do
  out="public/${schema#../}"
  mkdir -p "$(dirname "$out")"
  cp "$schema" "$out"
done
cp ../tests/conformance/{go,typescript}.json public/spec/ir/v1/
cp ../tests/model/{go,typescript}.json public/spec/ir/v2/
node ../site/check.mjs
if [[ "${1:-}" == "--serve" ]]; then
  node -e '
    const serve = require("serve-handler")
    const port = Number(process.env.PORT || 4317)
    require("node:http").createServer((req, res) => serve(req, res, {
      public: "public", directoryListing: false, symlinks: false
    })).listen(port, "127.0.0.1", () => console.log("Groot design at http://127.0.0.1:" + port))
  '
fi
