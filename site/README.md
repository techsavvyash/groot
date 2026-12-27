# Groot website

Run `./site/build.sh --serve` from the repository root. The preview at [127.0.0.1:4317](http://127.0.0.1:4317/) uses the same static output as Vercel. Run `./site/build.sh` again after a change and refresh the browser.

The homepage lives in `homepage/`. Its HTML contains both runnable Books examples. Native radio inputs switch between them, and the copy button copies the selected code without shell prompts. Artwork, fonts and icons are served locally.

Quartz indexes `docs/index.md` for search. The build replaces the rendered root with the homepage and keeps the original design overview at [documentation](../docs/documentation.md). Links between chapters use the Quartz router. A link back to the homepage loads a fresh document so the scripts and styles are independent.

Each build runs `node site/check.mjs` against the published files, checking local URLs, fragments, example commands and search entries. See [release instructions](../README.md#read-and-publish-the-design) for deployment.

## Assets

The background and sprites are exports of the selected pixel art. The social preview is `og-image.png`. Replace the mascot in `homepage/art/icon.png` to update the favicon, masthead and documentation together.

- [Inter](https://rsms.me/inter/) comes from `@fontsource-variable/inter` 6.0.1, Latin variable weight. See the [font license](homepage/vendor/inter-license.txt).
- The toolbar and navigation icons come from [GitHub Octicons](https://github.com/primer/octicons) 19.44.0. See the [icon license](homepage/vendor/octicons/license.txt).
