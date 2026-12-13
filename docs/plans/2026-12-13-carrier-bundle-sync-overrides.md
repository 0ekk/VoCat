# Keep hand-written carrier rules across the Apple bundle sync

## Design

### Rationale

The `Sync Apple Carrier Bundles` workflow failed on its first recorded run
(run 49103819576) with 10 failing tests in `internal/vowifi`.

`cmd/sync_carrier_bundles` rewrites `internal/vowifi/carrier_profiles.json`
from scratch. After the last bulk import (`ff4c1ab`), ten commits edited 10
rules in that generated file by hand, so every sync deleted them: DITO, VOXI,
SMARTY, CTExcel, Jersey Telecom, giffgaff, 3HK, 1GLOBAL, Red Pocket, and Ultra
Mobile 310/240. `carrier_overrides.json` already exists for such rules.

### Decisions

- Move the 10 rules to `carrier_overrides.json` and restore
  `carrier_profiles.json` to the unmodified generator output of `ff4c1ab`.
- The sync tool does not merge old data into new data. A merge would also keep
  rules that Apple removed.
- Every override is a complete rule. Rules are never merged with each other, and
  the route PLMN falls back to the PLMNs listed in the matched rule, so an
  override that lists only the added selectors changes the route of SIMs that
  match by SPN.
- Order matters in `carrier_overrides.json`: on equal scores the later rule wins.
  Ultra Mobile 310/240 must stay before Ultra Mobile 310/260.
- The 3HK override sets `require_iccid`. Without it, the override would also take
  454-03/454-04 SIMs of other issuers, which resolve to CUniq today.
- The generator writes a `note` into the file metadata that says not to edit the
  file and names `carrier_overrides.json`.
- The workflow tests `./internal/vowifi/...` instead of `./internal/vowifi`. The
  `ims` package also reads the generated data, and only the SSO and release
  workflows ran its tests, after a sync would have been merged.
- `TestOutgoingLocalNumberUsesIMSPhoneContextAndMMTelHeaders` asserts default
  headers but used a real EE identity (234-33). Newer Apple data enables
  P-Access-Network-Info with a country for EE, which breaks the assertion. The
  test now uses the test PLMN 001-01, which has no carrier profile.

### Impact

- SIMs with a known home PLMN resolve to the same profile as before.
- When the home PLMN is unknown and a GID or SPN matches several carriers with
  the same score, the hand-written rule now wins. Before, the order in the
  generated file decided.
- The next sync pull request contains real upstream changes (rules added,
  removed, and P-Access-Network-Info enabled for many carriers). It needs a
  normal review.
- The workflow opens a pull request, which requires the repository setting
  "Allow GitHub Actions to create and approve pull requests".

## Implementation record

### 2026-12-13

- Implemented as described above.
- Confirmed that the 10 rules are the complete set of hand edits: the generator
  from `ff4c1ab`, run on the upstream snapshot of 2026-08-03, reproduces all 651
  rules of that commit.
- Compared old and new profile resolution for 334,151 SIM identities built from
  every selector in both rule sets (845 home PLMNs). There are no differences for
  identities with a home PLMN.
- Ran the sync against the current upstream data and tested the result. Before
  the change, the same 10 tests fail as in CI. After the change,
  `internal/vowifi` passes.
- `go test ./...` has the same failures as the unchanged baseline: packages that
  embed `web/dist` do not build without a web build, and six `internal/vowifi/ims`
  tests time out on the local machine. Those six pass on GitHub runners.
- Not verified: the pull request step of the workflow, which runs only on GitHub.
