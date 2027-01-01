# Four-hour improvement plan

Follow-up implemented 1 January 2027 on `fix/moltenpour-improvements`, based on `df2ffba`.
The four-hour follow-up below builds on the work delivered on 15 November 2026
and the December fixes for quick release, saved pours, decorative rendering,
and collection pagination.

## Four-hour follow-up

### Hour 1 — Ask for tilt permission only when requested

- Replace the window-wide first-click prompt in [PourScreen](../app/ceremony/PourScreen.tsx)
  with a keyboard-accessible **Enable tilt steering** action in the active
  ceremony on browsers that require permission. Invoke the platform method
  directly from the action's click handler. Disable the action while the
  request is pending and attach one listener on grant. Keep pointer steering
  available on denial, failure, or unsupported devices. Continue attaching
  directly on platforms that provide orientation events without a prompt.
- Mock the permission API in the browser journey. Require zero requests on
  load, Skip intro, navigation, and a pour gesture. Require one request from
  the action with user activation, one listener on grant, and a working
  pointer pour after denial. A production-build Chromium run with a mocked
  API reproduced the current prompt on Skip intro.

### Hour 2 — Avoid decorative WebGL downloads on fallback paths

- Use a shared WebGL2 capability check for the intro scene and
  [App's decorative ground](../app/App.tsx) before either lazy import. Reuse
  the intro's throwaway-canvas probe and release its context. Use the existing
  static ground when WebGL2 is unavailable or reduced motion is enabled.
  Observe motion preference changes while the page is open. Keep automatic
  ground loading after dismissal and on eligible returning sessions.
- Verify a clean-cache production build. A first eligible visit requests Three.js
  for the intro and reuses it for the ground. A returning eligible visit requests
  the ground and Three.js and skips the intro scene. Under reduced motion or
  without WebGL2, assert that both the intro and homepage use their static
  fallbacks without fetching a graphics chunk. Include a browser case that exposes
  WebGL1 only. Verify that changing the motion preference swaps the ground
  without replaying the intro. Preserve focus handoff and certificate behavior.

### Hour 3 — Isolate the local API smoke test

- Update [smoke.sh](../scripts/smoke.sh) to start both local test servers on
  loopback with OS-assigned ports. Read each child's successful-bind log
  before polling its readiness, following the [restore rehearsal](../scripts/restore-rehearsal.sh).
  Clean up both children on exit. Preserve the explicit URL mode.
- Capture the audit output and require both a zero exit status and a report
  with zero pours. Verify that two local smoke runs can execute concurrently
  and that a failed child or audit fails the run.

### Hour 4 — Verify the changes together

- Run `npm run build`, `npm test`, `npm run verify:intro`, `npm run verify:journeys`,
  `go vet ./api/...`, `go test -race ./api/...`, and the local smoke test.
  In the browser, recheck the same-tab saved pour, the 1,000-record collection,
  and the production-build network cases from Hour 2.
- On a physical iPhone in Safari, check Skip intro, tilt grant and denial,
  pointer steering, and a quick release. Record the model, iOS version, and
  results. Leave physical-device verification open if a device is unavailable.
  Record the production bundle sizes and request timing alongside the results.

The follow-up targets ceremony input, the decorative background, and smoke-test
reliability. Checkout, ledger contracts, and artifact generation are outside
this timebox.

### Follow-up verification

- The production build, all 83 frontend tests, Go vet and race tests, Chromium
  journeys, intro verification, and certificate print checks passed.
- The entry and shared JavaScript total 195.64 kB (63.57 kB gzip). An eligible
  first visit requests the 531.65 kB Three.js chunk (132.23 kB gzip) when the
  intro starts and reuses it after dismissal. An eligible returning visit
  requests it when the ground mounts. Reduced-motion, no-WebGL, and WebGL1-only
  runs fetched no Three.js, intro scene, or ground chunk. Changing the motion
  preference unmounted and restored the ground without replaying the intro.
- Two local smoke runs passed concurrently, and explicit URL mode passed. The
  script failed as expected for an early child exit, a nonzero audit exit with
  a zero-pour report, and a successful audit that reported a nonzero count.
- Physical iPhone Safari verification remains open. Chromium exercised
  permission grant, denial, and rejection with a mocked orientation API.

## Delivered 15 November 2026

The original pass delivered four one-hour blocks, with the opening intro
sequence shipped in the same pass as additional work.

### Block 1 — ceremony correctness

- **Orientation permission handling is implemented.** `app/ceremony/PourScreen.tsx`
  checks for sensor API support, requests `DeviceOrientationEvent.requestPermission()`
  on the first click (after touch activation), and attaches on grant. Platforms
  without a permission method attach immediately. Unsupported or denied sensors
  retain pointer steering. Physical iOS verification remains in the backlog.
- **A lapsed pour is now told to begin again.** `api/pour` gains `ErrClockSkew`;
  `handleMint` returns 400 with a machine-readable `code:"expired"`; the client
  maps it to `ApiError.code === "expired"`, renders a plain explanation, and resets
  the retained draft to idle instead of offering a seal that can never succeed.
- **A negative `MOLTENPOUR_MAX_TIER` can no longer brick the free tier.**
  `api/cmd/server` floors the ceiling to `[0, MaxTierIndex]` via `clampTierCeiling`.

### Block 2 — the accepted-risk review is now runnable

- `api/pour/audit.go` adds a read-only `Audit` that aggregates the two escalation
  triggers in `app/sigil/telemetry.ts`: telemetry overclaims on >2% of pours, and
  Singular share on tiers 3–5 above twice the corpus's modeled rate
  (`ModeledSingularShare345 = 4/150`, pinned to the corpus by a test).
- `go run ./api/cmd/server -audit <db>` prints the table and exits 1 on alarm;
  `scripts/ledger-audit.sh` wraps it. The smoke test now exercises the flag.
  On the local dev ledger it correctly flags 1 overclaim of 11 pours (9.09%).

### Block 3 — hardening

- `app/ErrorBoundary.tsx` turns a render error into an on-brand recovery panel +
  reload instead of a white screen; mounted in `app/main.tsx`.
- `handleMint` requires a second decode to return `io.EOF`, rejecting trailing
  JSON, malformed delimiters, and body-limit errors while accepting whitespace
  within the request limit.
- The gallery initially renders 60 tiles and offers **Show more**. The
  December pagination change also bounds the initial API read to one page.

### Block 4 — shipping weight and ops

- The collection, certificate, and decorative ground are lazy-loaded. At
  `df2ffba`, the production build reports **195 kB (63 kB gzip)** for the
  entry and its shared JavaScript. The intro scene and ground share a
  **532 kB (132 kB gzip)** Three.js chunk that can load without user input.
  The ground unmounts on the certificate view.
- `scripts/restore-rehearsal.sh` verifies a snapshot, boots a server on a
  disposable copy, mints once, and asserts the new
  position is one past the snapshot's maximum. It defaults to an OS-assigned
  port, requires the child's successful-bind log before polling readiness, and
  refuses an occupied requested port before minting. Failed runs retain their
  disposable copy and logs for inspection.

### Block 5 — the opening ceremony (additional work)

The tracked [intro component](../app/intro/Intro.tsx) and
[browser verification](../scripts/verify-intro.ts) document the implemented behavior.

- **The first eligible visit in a session plays a roughly four-second sequence
  over the homepage.** Gold pours, pools, and forms a sigil before the title
  appears. The overlay fades into the ceremony and supports Skip intro and Esc.
- **Gating is decided before first paint.** `introInitial()` reads
  `sessionStorage['molten-pour:intro-seen']` synchronously, so the homepage
  never flashes underneath; the key is written when the intro starts, so a
  reload mid-intro does not replay it. Reduced-motion, no-WebGL and slow-load
  visitors (a `INTRO_LOAD_BUDGET_MS` budget on the scene module) get a static
  fallback instead of a blank stage.
- **The intro imports its scene on demand.** Returning sessions skip that
  import and automatically load the decorative ground, which uses Three.js.
  In the verified build, the ground also requests Three.js after the static
  reduced-motion fallback.
- The scene draws the ring using mulberry32 with the fixed seed `0x4d50`, so
  the intro shows the same sigil geometry on every visit.
- **The overlay's type is HTML over the canvas** — crisp, self-hosted Bodoni,
  and free to load independently of the GPU scene. `onBusyChange` lets the shell
  pause its own WebGL rig while the intro runs; focus returns to the nav on
  dismissal, and interaction stays blocked until the overlay is gone.
- The decorative ground mounts automatically after the intro fades or
  immediately when the session skips the intro. It dims while a pour is in
  flight.
- `scripts/verify-intro.ts` (`npm run verify:intro`) drives the real component
  in a browser. It verifies advancing frames, WebGL and listener cleanup, and
  the delayed ground mount.

## Verified baseline at `df2ffba`

- `npm run build` passed, including typechecking. `npm test` passed all 83
  tests across 7 files. Go vet and all Go race tests passed.
- The Chromium intro and journey suites passed at desktop and phone widths.
  They covered static fallbacks, automatic ground loading, mocked orientation
  permission, saved-pour recovery, and cursor pagination for a 1,000-record
  collection.
- The API smoke test passed. The local ledger audit reported 1 overclaim in
  11 pours and exited 1 as expected. The restore rehearsal minted position 12
  on a disposable copy of a snapshot whose maximum was 11.
- In temporary copies, Node 22 regenerated the corpus byte for byte and Node
  24 changed only the engine stamp. CI checks the committed corpus using Node 22.

## Deferred work

- **Unfinished and longer-lived drafts.** Settled pours already survive a
  same-tab reload within the seal window. Recovering an unfinished pour or
  extending the seal window needs a separate design for server-issued drafts.
- **Commerce.** Stripe Checkout and paid redemption are present on the
  inspected `origin/main` ref at `5803ae0`. Use the checkout implementation and
  monetization guide from the integration branch for any follow-up there.
- **PDF delivery and account claiming.** Server-rendered PDFs and claiming an
  anonymous collection remain separate projects.
