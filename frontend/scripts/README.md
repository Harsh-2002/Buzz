# Build scripts

## App icon and launch screen (`build-icons.mjs`)

The mark is a pair of **beamed eighth notes**: the universally understood
music glyph, drawn as one bold filled silhouette (a slanted beam, two stems and
two note heads) with softly rounded corners, on a solid rounded-square tile. The
same geometry is used for the favicon, the Home Screen icon, the maskable PWA
icon, the boot shell, and every iOS launch screen. There are no hairlines, no
gradients and no bitmap-only details: at 16 px the beam, both heads and both
stems still read.

- **Tile:** the palette accent token; **mark:** the palette accent-ink token
  (at least 3:1 in all eight Day/Night variants).
- **Launch screen:** the palette canvas with the accent mark.
- **Source of truth:** `src/lib/state/theme-palettes.ts` for colours,
  `src/lib/state/app-icon-spec.ts` for the glyph path, tile radius, app name and
  launch-screen devices, and this script for the layout and files. The boot
  shell in `src/app.html` copies the path verbatim (it cannot import);
  `tests/app-icons.unit.ts` fails if the two drift apart.
- **Optical sizes:** 16/32 px favicons and 180 px touch icons use the same
  geometry. The touch icon insets the mark by 8%; the maskable icon scales it to
  82% so every glyph pixel stays inside the 80% safe circle.

Run it offline from `frontend/`:

```sh
npm run build:icons
```

It renders with the Playwright Chromium already installed in `node_modules`.
The command writes the default Classic-night assets, all four palettes in day
and night variants, eight web app manifests, and portrait/landscape iOS launch
images for current iPhones and iPads. The default set is precached; per-palette
assets are fetched on demand by the service worker.

Generated assets are source for static hosting and are committed. Do not edit
the PNGs, ICO, or manifests by hand; change the geometry or copy here and run
the command again. `tests/app-icons.unit.ts` checks the generated dimensions,
manifest names, mark contrast, glyph centring and the maskable safe zone.
