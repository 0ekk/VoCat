# npm lockfile registry URLs

## Plan

### Rationale

`web/package-lock.json` resolved three packages to `registry.npmmirror.com`
instead of `registry.npmjs.org`:

- `node_modules/@playwright/test` (1.62.1)
- `node_modules/playwright` (1.62.1)
- `node_modules/playwright/node_modules/fsevents` (2.3.2)

They came in with commit `fb59ba6` (SSO login). npm 12 defaults to
`allow-remote=none` for lockfile entries outside the configured registry, so
`npm ci` fails with `EALLOWREMOTE` on a default npm 12 install. The
`Dockerfile` and the `web`, `release` and `auto-release` workflows all run
`npm ci`, so they break as soon as they move to npm 12. A mixed-registry
lockfile also sends some downloads to a third-party mirror without anyone
choosing that.

### Decisions

- Point the three `resolved` URLs at `https://registry.npmjs.org/`, the
  registry every other entry already uses. The tarball path is the same on
  both registries.
- Keep the `integrity` hashes unchanged. npm checks the downloaded tarball
  against them, so a mirror that served different bytes would fail the install.
- No `.npmrc` and no change to package versions. Developers who want a mirror
  can still set one in their own npm config.

### Impact

- `npm ci` works on npm 12 defaults; no change for older npm.
- Installed package contents are the same (same versions, same hashes).

## Implementation record

### 2026-12-18: rewrite the three resolved URLs

- Changed three `resolved` lines in `web/package-lock.json`; nothing else in
  the file changed (`git diff --stat`: 3 insertions, 3 deletions).
- Verified with `npm view <name>@<version> dist --json` that, for each of the
  three entries, the npmjs `dist.tarball` equals the new `resolved` URL and
  `dist.integrity` equals the lockfile `integrity`.
- `npm ci` on npm 12.2.3 with default settings: pass (164 packages added). It
  left the lockfile unchanged. fsevents is macOS-only, so this Linux install
  did not download it; its hash was checked only through `npm view`.
- After the reinstall: `npm test` 61 pass, `npm run build` pass,
  `npx playwright test` 36 pass.
