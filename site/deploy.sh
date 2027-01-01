#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
scope="${1:?Supply your Vercel scope}"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/groot-docs"
cp -R .quartz/public/. "$stage/groot-docs/"
cd "$stage/groot-docs"
test -f index.html
if [[ -n "$(find . \( -type l -o -name reference -o -name 'groot-chat*' \) -print)" ]]; then
  echo "Unexpected files in site output" >&2
  exit 1
fi
echo '{"cleanUrls":true,"trailingSlash":false,"redirects":[{"source":"/docs","destination":"/documentation","permanent":false}]}' >vercel.json
npx --yes vercel@69.10.0 deploy --prod --yes --scope "$scope"
