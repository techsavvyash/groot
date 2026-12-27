# Groot website

Run `./site/build.sh --serve` from the repository root. The preview at [127.0.0.1:4317](http://127.0.0.1:4317/) uses the same static output as [groot.techsavvyash.dev](https://groot.techsavvyash.dev/). Run `./site/build.sh` again after a change and refresh the browser.

The homepage lives in `homepage/`. Its four keyboard-accessible tabs switch between two install commands and the Go and Effect TypeScript starters. The copy button copies the selected command without shell prompts. The installer and `/cli/latest.json` use the same version and checksums from `scripts/install-binary.sh`.

Quartz indexes `docs/index.md` for search. The build replaces the rendered root with the homepage and keeps the original design overview at [documentation](../docs/documentation.md). Links between chapters use the Quartz router. A link back to the homepage loads a fresh document so the scripts and styles are independent.

## Documentation

- Keep the content in `docs/`. For a new page, add its slug to the chapter groups in `docs-shell.tsx` and draw a 16×16 pixel icon in `forest/explorer.svg` with the slug as its symbol ID. The explorer and previous and next links use the chapter order. Titles come from Markdown front matter.
- The explorer opens the current chapter's folder and remembers other folders for the browser tab. Use the up and down arrows to move through visible rows, left and right to close or open folders, and Home or End to jump to the first or last row.
- `quartz.layout.ts` composes the navigation and reading view. `quartz.config.ts` sets the colors for Quartz, code and diagrams. `custom.scss` handles layout, the local Inter font and the small forest interactions. The initial theme is dark unless the reader saved a preference.
- `docs.inline.ts` wires up keyboard, theme and navigation controls per chapter. The fireflies respond to a click or keyboard activation. Reduced-motion mode shows them without animation. `prepare-mermaid.mjs` uses the local Mermaid bundle and cancels work for chapters the reader has left.

Each build runs `node site/check.mjs` against the output. It checks local assets, page and section links, the chapter list, current-page highlighting, command tabs, search entries and release metadata. See [release instructions](../README.md#read-and-publish-the-design) for deployment.

## Assets

The background and sprites are exports of the selected pixel art. The social preview is `og-image.png`. Replace the mascot in `homepage/art/icon.png` to update the favicon, masthead and documentation together. `forest/` contains the pixel branch and leaf SVGs. The guide shares the homepage artwork, fonts and icons.

- [Inter](https://rsms.me/inter/) comes from `@fontsource-variable/inter` 6.0.1, Latin variable weight. See the [font license](homepage/vendor/inter-license.txt).
- The toolbar and navigation icons come from [GitHub Octicons](https://github.com/primer/octicons) 19.44.0. See the [icon license](homepage/vendor/octicons/license.txt).
