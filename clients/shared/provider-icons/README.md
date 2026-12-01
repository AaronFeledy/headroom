# Provider marks

Bundled on 2026-09-07 from the providers' own sites. These assets identify the
services; their respective owners retain rights to their trademarks. They are
not covered by this repository's MIT license. No endorsement is implied.

| File | Original source |
| --- | --- |
| `claude.svg` | https://claude.ai/favicon.svg |
| `codex.svg` | https://chatgpt.com/unauth-mweb/images/favicon.svg (ChatGPT favicon, refreshed 2026-09-08) |
| `cursor.svg` | https://cursor.com/marketing-static/favicon.svg (dark appearance) |
| `grok.svg` | https://grok.com/images/favicon.svg |
| `opencodego.svg` | https://opencode.ai/favicon.svg (OpenCode favicon, added 2026-11-13) |
| `antigravity.svg` | https://antigravity.google/favicon.svg (Antigravity favicon, added 2026-11-30) |
| `muse.svg` | https://muse.ai/images/favicon/app-squiggle.svg (Muse favicon, added 2026-12-01) |

ChatGPT uses the favicon’s official dark-mode white fill explicitly because Qt
SVG does not evaluate its browser color-scheme media query. Its path geometry is
unchanged; the filename remains `codex` for compatibility with the API provider
key. OpenCode Go drops the favicon’s wrapper `<svg>` and its no-op color-scheme
`<style>` block; its shapes and fills are unchanged, and the filename matches the
API provider key `OpenCodeGo`. Antigravity drops the favicon’s color-scheme
`<style>` block and keeps its explicit white background fill; its mask uses a
white luminance shape instead of `mask-type:alpha`, which Qt SVG and librsvg
ignore. Its shapes, gradients, and colors are otherwise unchanged. Muse Code has
no bundled mark: https://dev.meta.ai publishes only a raster `.ico` favicon
(checked 2026-11-30), so its card and key show no provider icon. Muse drops the favicon’s gradient-stop
`style` attributes, which only repeat its sRGB `stop-color` attributes as
`color(display-p3 …)` CSS values; its path and gradient are otherwise unchanged. Other SVGs are the original downloaded assets. PNGs are 128 × 128 rasterizations for
WinForms, generated with `rsvg-convert -w 128 -h 128 -o NAME.png NAME.svg`
(`opencodego.png` with ImageMagick `convert -sample 128x128`; its shapes are
pixel-aligned at that size; `antigravity.png` with `@resvg/resvg-js` 2.6.2 at
128 px width, the same renderer family, because `rsvg-convert` was unavailable; `muse.png` the same way).
Neither client downloads icons at runtime. Linux embeds SVGs; Windows embeds PNGs.
