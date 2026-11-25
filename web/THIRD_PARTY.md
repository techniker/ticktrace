# Third-party material bundled in the web app

## JetBrains Mono (variable, woff2)

- Files: `src/fonts/jetbrains-mono-latin-wght-normal.woff2` and `src/fonts/jetbrains-mono-greek-wght-normal.woff2` (Latin and Greek subsets, weight axis 100 to 800). The Greek subset carries the symbols used for offsets and deviations (Δ, θ, σ, δ, μ).
- Licence: SIL Open Font License 1.1. The full text is in `public/assets/OFL-JetBrainsMono.txt`; Vite copies it into the build, so it ships inside the binary and is served at `/assets/OFL-JetBrainsMono.txt` next to the font.
- Copyright: 2020 The JetBrains Mono Project Authors.
- Upstream: https://github.com/JetBrains/JetBrainsMono
- Obtained as the subset files of the npm package `@fontsource-variable/jetbrains-mono` 5.3.0 (published 2026-07-19), copied unmodified. These are Fontsource's subset files (Latin and Greek ranges cut from the upstream font), not the full upstream font files.
- SHA-256:
  - `jetbrains-mono-latin-wght-normal.woff2`: `18be452724bfdc236c074ca94a249a7f41a86752c7d04ab258ce9ed5651f6a7e`
  - `jetbrains-mono-greek-wght-normal.woff2`: `ee863198077f3093ffa81c072581cc4bd608a04e60a8a9c0b846396ce4f14109`
- The font is served from the app's own `/assets/` path. The page makes no request to any font CDN.

## uPlot

- Package: npm `uplot`, pinned exactly to 1.6.32 (published 2025-03-14), listed under `dependencies` in `package.json`. Used for the card sparklines; bundled into the app as its own chunk (`assets/uPlot.esm-*.js`, plus its stylesheet in the app CSS) and loaded from the app's own `/assets/` path when a card is shown.
- Licence: MIT. Copyright (c) 2022 Leon Sorokin. The licence text ships in the build at `/assets/licences/uplot-LICENSE.txt` (copied unmodified from `node_modules/uplot/LICENSE` at build time, see below).
- Upstream: https://github.com/leeoniya/uPlot
- Integrity (package-lock.json): `sha512-KIMVnG68zvu5XXUbC4LQEPnhwOxBuLyW1AHtpm6IKTXImkbLgkMy+jabjLgSLMasNuGGzQm/ep3tOkyTxpiQIw==`

## uqr

- Package: npm `uqr`, pinned exactly to 0.1.3 (published 2026-04-03), listed under `dependencies` in `package.json`. It has no dependencies of its own. Used to compute the QR code of the two-factor enrolment address in the browser (`src/admin/otpauth.ts` calls its `encode`; the page draws the modules itself as SVG). Bundled into the admin chunk (`assets/Admin-*.js`), which only the `/admin` pages load.
- Licence: MIT. Copyright (c) Project Nayuki; Copyright (c) 2023 Anthony Fu (the encoder is adapted from Project Nayuki's QR Code generator, as the package's README says; both names are in its licence file). The licence text ships in the build at `/assets/licences/uqr-LICENSE.txt` (copied unmodified from `node_modules/uqr/LICENSE` at build time).
- Upstream: https://github.com/unjs/uqr
- Integrity (package-lock.json): `sha512-0rjE8iEJe4YmT9TOhwsZtqCMRLc5DXZUI2UEYUUg63ikBkqqE5EYWaI0etFe/5KUcmcYwLih2RND1kq+hrUJXA==`

## Svelte runtime

- Package: npm `svelte`, pinned exactly to 5.57.3 in `package.json` (`devDependencies`, as the compiler; its client runtime is compiled into the app bundle `assets/index-*.js`).
- Licence: MIT. Copyright (c) 2016-2025 Svelte Contributors. The licence text ships in the build at `/assets/licences/svelte-LICENSE.txt` (copied unmodified from `node_modules/svelte/LICENSE.md` at build time).
- Upstream: https://github.com/sveltejs/svelte

## clsx

- Package: npm `clsx` 2.1.1 (published 2024-04-23), not listed in `package.json`: a dependency of `svelte` (`"clsx": "^2.1.1"`), resolved in `package-lock.json`. The Svelte runtime uses it to build `class` attribute values; it is compiled into the app bundle with the runtime.
- Licence: MIT. Copyright (c) Luke Edwards. The licence text ships in the build at `/assets/licences/clsx-LICENSE.txt` (copied unmodified from `node_modules/clsx/license` at build time).
- Upstream: https://github.com/lukeed/clsx
- Integrity (package-lock.json): `sha512-eYm0QWBtUrBWZWG0d386OGAw16Z995PiOVo2B7bjWSbHedGl5e0ZWaq65kOGgUSNesEIDkB9ISbTg/JK9dhCZA==`

## How the licence texts get into the build

`scripts/licences.mjs` is a Vite plugin (enabled in `vite.config.ts`). At build time it reads the production bundle, collects every npm package with code in it, and copies each package's licence file unmodified to `assets/licences/<package>-LICENSE.txt`, with `assets/licences/index.txt` listing package, version and licence. The build fails if a bundled package has no licence file. With the pinned versions the bundle contains code from exactly four packages, `svelte`, its dependency `clsx`, `uplot` and `uqr`. The texts are embedded in the binary with the rest of the app and served under `/assets/licences/`.

The other npm packages listed in `package.json` are build-time tools; none of them is shipped.
