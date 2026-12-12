# Monetizing MoltenPour

How the Office charges for a pour, what each tier costs, and what has to exist
before any of it can be taken.

**Status.** The schedule below is what the code sells: `AMOUNT_CENTS` in
`app/ceremony/tiers.ts` and `amountCents` in `api/pour/pour.go`, pinned to each
other by `api/pour/prices_test.go`. The reach figures are live too — tier 0's
0.50 reach is what makes the sample a Common in every case.

**What does not exist yet is the receipt.** `handleMint` has a stub where payment
belongs (`api/httpapi/server.go`), so a deployment that cannot charge refuses the
paid tiers: `MOLTENPOUR_MAX_TIER=0` in `fly.toml`, and the schedule renders its
paid rows as Withdrawn. Until phase 3 below lands, the free tier is the whole
product.

## The model

One-off purchase, per pour. Not a subscription, not a wallet, not a paywall on
the collection.

The product's register is one irreversible disbursement that yields three
artifacts — the sigil, the Certificate of Waste, the collection entry. A
subscription would bill the same person repeatedly for a ceremony whose entire
premise is that the metal is gone. Sell pours; keep the free one as the sample.

## The schedule

| # | Tier | Price | Net after card fees* | Ceiling | Flow (drops/s) | Metal at a full pour |
| --- | --- | --- | --- | --- | --- | --- |
| 01 | Sample | Free — 1 per owner | — | to Common | 10 | 568 g |
| 02 | Measure | USD 2.99 | 2.60 (87.1%) | to Uncommon | 16 | 910 g |
| 03 | Draught | USD 12.99 | 12.31 (94.8%) | to Rare | 20 | 1,137 g |
| 04 | Vessel | USD 29.99 | 28.82 (96.1%) | to Singular | 24 | 1,364 g |
| 05 | Crucible | USD 59.99 | 57.95 (96.6%) | to Singular | 28 | 1,592 g |
| 06 | Full Pour | USD 149.00 | 144.38 (96.9%) | to Singular | 34 | 1,933 g |

\* Stripe's standard US card rate, 2.9% + $0.30 (list rate; confirm at launch).
Stripe Tax adds 0.5% per transaction. Metal is `droplets × 3.79 g` at the 15 s
ceremony hard stop, and the certificate prints it as MASS RENDERED IRRECOVERABLE.

### Why these numbers

- **USD 2.99 is an acquisition price, not a margin price.** The fixed 30¢ alone
  is 10% of it; processing takes 12.9% of the rung and 3.1% of the anchor. Its
  job is a first purchase and a collection, not profit. This is a deliberate
  trade, stated here so nobody later "fixes" it by raising the entry rung.
- **USD 12.99 / 29.99 / 59.99 are the ladder people actually climb** — 4.3×, then
  2.3×, then 2.0×. Vessel is the intended purchase: the middle of the sheet, and
  the first rung that can reach Singular.
- **USD 149.00 is the anchor**, a deliberate 2.5× jump. It exists so that
  USD 29.99 reads as the considered line, and it is a flat number rather than
  `149.99` on purpose: charm pricing on the rungs people buy, an exact figure on
  the one they do not.
- **No rung below USD 2.50.** Below that the fixed fee eats the product; at
  USD 1.99 it is 15% on its own.
- At a fixed sales mix of 40/30/17/9/4 across the five paid rungs, average order
  value is **USD 21.55** against **USD 16.94** on the previous schedule — +27%
  gross per sale before conversion changes. Conversion is the unknown; the
  experiment worth running is on the entry rung alone (2.99 vs 3.99), never on
  the whole ladder at once.

## What a price buys, and what it does not

Reach is the share of the achievable score a tier can attain: 0.50 at tier 0
rising in steps of 0.10 to 1.00 at tier 5 (`app/sigil/rarity.ts`,
`api/sigil/rarity.go`). With the thresholds at 533 / 665 / 771, that is one
ceiling per rung for the first four, and then a shared one.

| Tier | Reach | Ceiling |
| --- | --- | --- |
| Sample | 0.50 | Common |
| Measure | 0.60 | Uncommon |
| Draught | 0.70 | Rare |
| Vessel | 0.80 | Singular |
| Crucible | 0.90 | Singular |
| Full Pour | 1.00 | Singular |

Two consequences, both stated to the buyer rather than buried:

- **The sample is a Common in every case.** Tier 0's 0.50 sits below the Uncommon
  threshold. Before this change the free and cheapest paid tiers reached the same
  ceiling, which left nothing to sell at the entry rung. The certificate's layout
  is identical across classifications, so this costs the buyer ornament, not
  dignity.
- **Vessel, Crucible and Full Pour all top out at Singular.** What the upper
  rungs add is *ease* — a higher score for the same pour — and spectacle: flow
  24 → 28 → 34, iridescence 0.25 → 0.75 → 1.00, a visibly thicker stream. They do
  not buy a higher classification, and the copy must not imply that they do.
  Fixing that would mean a fifth rarity, a fifth accent pair and a new corpus;
  it is a separate product decision, not part of a reprice.

## The free tier: one per owner

Today the free tier is unlimited. Anyone can mint free certificates at real
ledger positions indefinitely, which makes the sample a perfect substitute for
the entry tier and makes the register's one claim — a continuous sequence that
cost something — untrue.

**One free pour per owner**, enforced server-side:

- `SELECT COUNT(*) FROM pours WHERE owner_id = ? AND tier_index = 0` before the
  mint, inside the same critical section as the append.
- `freePoursPerOwner: 1` in `/api/config`, so the ceremony can say so up front
  instead of after a fifteen-second hold. The client already lists its own pours
  and can count its own Samples.
- Clearing cookies resets the allowance. That is accepted, and it is the same
  limitation as ownership itself; the existing per-IP mint limiter
  (`api/httpapi/limiter.go`, burst 5, refill 6 s) is what stops the cheap form of
  abuse, and it stays.

## Other revenue lines

| Line | Price | Decision |
| --- | --- | --- |
| **Remittance** — buy a pour for someone else | Tier price, **no markup**, delivered as a one-time claim link | Phase 4. The artifact is giftable, and this reaches buyers who would not buy for themselves |
| **Commemorative print** — A3 archival sheet, print-on-demand | **USD 65** against roughly USD 18 vendor cost | Deferred. It needs a shipping address, and that breaks the product's cleanest property: no PII at all |
| **Standing Order** (subscription) | — | Rejected for now. It undercuts the one-off premise and cannibalises the top tiers. Revisit only on repeat-purchase data; if ever, ~USD 29/month for two Vessel-class pours |
| **Auctioned low serials** | — | Rejected. Selling a chosen folio number breaks the continuous register the whole conceit rests on |

## Unit economics

Fixed cost is small and known: Fly `shared-cpu-1x` at 512 MB is $3.69/month, a
1 GB volume $0.15/month, and snapshot storage falls under the free 10 GB. Call it
**$3.85/month**, optionally plus $2/month for a dedicated IPv4.

**Break-even is two Measure pours, or one Draught.** Everything above that is
margin, which is why the real risk here is conversion, not cost.

Worked example, explicitly hypothetical — 100 paid pours at 40/30/17/9/4:

| Line | Amount |
| --- | --- |
| Gross | $2,155.04 |
| Card fees | −$92.50 |
| Stripe Tax at 0.5% | −$10.78 |
| Hosting | −$3.85 |
| **Net** | **≈ $2,048/month** |

That is ~95% of gross, before support, disputes and refunds. Watch the last two:
a single lost dispute costs the chargeback fee plus the pour, so a handful of
disputes at the entry rung can erase a day of Measure sales.

# What has to be built

The priced schedule, order API, Checkout, and receipt redemption are in place.
The production launch depends on verified live Stripe settings and tax registrations.

## Phase 1 — one price authority

Done: the schedule, the reach change, and `api/pour/prices_test.go`, which pins
the Go price table to the corpus generated from TypeScript.

Remaining: `/api/config` currently returns only `{maxTierIndex}`
(`api/httpapi/server.go`), so the client's copy of the names and prices is the
only thing the picker shows. Have it return the priced schedule as well:

```
{ maxTierIndex, pricesVersion, freePoursPerOwner,
  tiers: [{ index, name, amountCents, forSale }] }
```

The client hydrates from it and keeps its own table as the first-paint fallback —
the schedule is on screen before the config answers, and that should stay true.

## Phase 2 — orders and a processor

The Go API creates one server-priced order and a card-only Stripe Checkout
Session in USD. SQLite stores the price snapshot, owner, provider IDs, and
payment status. Stripe receives the order ID as its client reference and
idempotency key. A verified webhook can move a pending order to paid or expired,
or record a successful full refund. An event and its state change commit
together. Redeeming a paid order changes its public status to consumed.

| Route | Contract |
| --- | --- |
| `GET /api/orders` | Establishes the signed owner cookie and lists up to 50 of that owner's orders, newest first. Send `nextBefore` back as `?before=`. |
| `POST /api/orders` | Requires the owner cookie, a random version 4 UUID in `Idempotency-Key`, and JSON `{"tierIndex":1}`. Returns the order and, while open, its `checkoutUrl`. |
| `GET /api/orders/{id}` | Reads an order for the signed owner. Returns 404 for an unknown order or a different owner. |
| `POST /api/stripe/webhook` | Accepts signed sandbox events independently of the owner cookie and the mint rate limiter. |

A new Checkout returns 201. A replay of the same owner, key, and tier returns 200
with the existing order. Keep the key after a network or provider failure. The
server reuses the frozen request for up to one hour if the session was never
saved. Changing the tier with an existing key returns 409. Use the same browser
or cookie jar when reading the order. The Checkout redirect carries the order ID
for the future ceremony UI. Payment status comes from the webhook.

### Run a sandbox check

Use a separate Stripe sandbox and SQLite file. The public Fly application keeps
payments off and the mint ceiling at 0. Run the app at the same origin as the
orders API. For local testing, build the frontend and start the Stripe listener
in a separate terminal using sandbox credentials.

```sh
stripe listen --latest \
  --events checkout.session.completed,checkout.session.expired,refund.created,refund.updated \
  --forward-to http://127.0.0.1:8787/api/stripe/webhook
```

Set `STRIPE_SECRET_KEY` to the sandbox API key and `STRIPE_WEBHOOK_SECRET` to the
listener's signing secret in the server environment. For a registered sandbox
endpoint, use snapshot events at API version `2026-11-18.endive`. A restricted
key needs Checkout Sessions write access and PaymentIntents read access.

```sh
npm run build
MOLTENPOUR_PAYMENTS_PROVIDER=stripe \
MOLTENPOUR_CHECKOUT_MAX_TIER=2 \
MOLTENPOUR_MAX_TIER=0 \
MOLTENPOUR_PUBLIC_ORIGIN=http://127.0.0.1:8787 \
MOLTENPOUR_SECRET="$(openssl rand -hex 32)" \
go run ./api/cmd/server -addr 127.0.0.1:8787 -db ./sandbox.db -static dist
```

Reuse the owner signing secret across sandbox restarts to preserve access to
test orders. Sandbox settings are explicit. Provider `off` and checkout ceiling
0 are the defaults. Provider `fake` returns deterministic URLs for offline tests.
To pause new sessions while allowing existing sessions and webhook deliveries,
keep the configured provider and set `MOLTENPOUR_CHECKOUT_MAX_TIER=0`.

Create a Measure (index 1) with a cookie jar and a new request key.

```sh
cookie_jar=$(mktemp)
curl -fsS -c "$cookie_jar" http://127.0.0.1:8787/api/orders
request_key=$(python3 -c 'import uuid; print(uuid.uuid4())')
curl -fsS -b "$cookie_jar" -H "Idempotency-Key: $request_key" \
  -H 'Content-Type: application/json' -d '{"tierIndex":1}' \
  http://127.0.0.1:8787/api/orders
```

Repeat with a new key and index 2 for Draught. Open each checkout URL and
complete it with a Stripe test card in a sandbox you can access from the Stripe
Dashboard. Check for `paid` through the owner API. In Stripe, expire a separate
unpaid session and fully refund a paid PaymentIntent. The statuses should become
`expired` and `refunded`. Retry a create with the original request key and
confirm it returns the same order. Partial refunds are logged for review and
leave the order status alone. See the [Stripe test cards](https://docs.stripe.com/testing)
and [webhook testing guide](https://docs.stripe.com/webhooks#test-your-handler).

## Phase 3 — receipts at mint

The mint endpoint accepts an order ID with a paid pour. The same SQLite
transaction inserts the certificate and claims the receipt for its owner,
tier, and payment environment. Retries return the original certificate.
Refunded or consumed receipts cannot be spent, and failed mints leave the
credit available. A Checkout deployment allows one Sample per owner. A
sales ceiling of zero pauses new orders and keeps paid receipts redeemable.

## Phase 4 — the ceremony, and gifting

A paid tier shows Checkout before the vessel can open. On return, the app
polls the owner-scoped order until its signed payment arrives. The return URL
alone leaves the order pending. A saved pour retains the exact order ID.
One-time gifting and transfer links remain a separate feature.

## Production Checkout

The production price is $2.99 for Measure and $12.99 for Draught, plus
applicable tax at Checkout. The certificate records the listed tier price.
Stripe records the total and the ledger retains it for full-refund matching.
MoltenPour uses Stripe's Digital Finished Artwork with permanent rights
classification, `txcd_10505001`.

- Confirm the business's active registrations in [Stripe Tax locations](https://dashboard.stripe.com/tax/locations)
  before opening sales. The app sets tax-exclusive prices and enables Stripe
  Tax on each live Checkout Session.
- Provision a restricted live key with Checkout Sessions write and
  PaymentIntents read access. Put it in Fly secrets as `STRIPE_SECRET_KEY`.
  Configure a live endpoint at `/api/stripe/webhook` with API version
  `2026-11-18.endive` and store its signing secret as `STRIPE_WEBHOOK_SECRET`.
- Subscribe the endpoint to `checkout.session.completed`,
  `checkout.session.async_payment_succeeded`, `checkout.session.expired`,
  `refund.created`, and `refund.updated`. Checkout currently offers cards.
- Deploy `MOLTENPOUR_PAYMENTS_PROVIDER=stripe` with
  `MOLTENPOUR_CHECKOUT_MAX_TIER=0` to verify the endpoint and owner scope.
  Open sales through tier index 2 after the live credentials, endpoint, and
  tax registrations are verified. Leave `MOLTENPOUR_MAX_TIER=0`.
- To pause new sales, set the Checkout ceiling back to 0 and keep the Stripe
  provider enabled. Existing paid orders and webhook delivery stay available.

## Phase 5 — operations

- Reconciliation, read-only: Stripe charges against `orders`, credits `paid` and
  unconsumed for more than 24 h, refunds after consumption.
- Backups now cover financial evidence as well as the register; the existing
  script already pulls the database and its WAL together.
- `MOLTENPOUR_CHECKOUT_MAX_TIER` controls new sales. Purchased credits remain redeemable.

# Prices are part of the artifact

`amountCents` is a field of `BurnSeed`. A tier's price is hashed into the sigil,
so it is not a display value — it is part of what the pour *is*.

- **A reprice is a corpus change.** Edit `AMOUNT_CENTS`, regenerate
  `api/sigil/testdata/corpus.json` under Node 22, then make the Go table agree.
  Never regenerate to quiet a failing Go test; that is the one rule in
  `app/sigil/CLAUDE.md`, and a reprice is not an exception to it.
- **Never reprice retroactively.** The ledger stores the amount paid per pour,
  and the certificate prints it. Old certificates stay exactly as issued.
- **A stale client is the remaining hazard.** A browser holding a bundle built
  against the old prices would preview a different sigil than the ledger mints.
  Once charging is live, carry `pricesVersion` in `/api/config` and in the mint
  request, and refuse a mismatch with 409 and a reload.
- `api/pour/prices_test.go` fails if the two tables disagree by so much as a
  cent. That test exists because the corpus alone does not catch it: the sigil
  tests re-hash with the corpus's own amount.

# Tax, refunds, disputes

- **Tax.** A pour is a digital service delivered immediately. EU and UK sales
  attract VAT at the buyer's rate; several US states tax digital goods. Stripe
  Tax at 0.5% per transaction plus an OSS registration is the cheap path at these
  price points. A merchant of record removes the registration but charges roughly
  5% + 50¢ — **22% of a USD 2.99 pour** — which is a poor trade here.
- **Refunds.** Before consumption, yes. After a pour is minted, no: the artifact
  is delivered, and its serial and position cannot be unissued. That has to be
  stated plainly at checkout, with the express consent the EU withdrawal waiver
  for digital content requires.
- **Disputes.** Evidence is the paid order, the minted serial, `issued` and the
  owner's collection entry. A chargeback also costs the dispute fee, which at the
  entry rung is several pours' worth of revenue.
- **Not a game of chance.** Rarity is a pure function of the clamped telemetry
  and the tier, with the ceiling printed on every tier button. Keep it that way:
  no odds, no "win", no implied random outcome, no resale value. That is both the
  brief and the difference between a purchase and a wager.
- **No email, no recovery channel.** Ownership is a cookie. The terms should say
  what that means rather than promising account recovery that cannot exist.

# Launch and what to watch

1. Ship phase 1 and the free-tier cap. The product still sells nothing; the
   schedule simply stops being the client's own claim.
2. Phase 2 and 3 against Stripe test mode, with the fake provider in CI. Exit
   criteria: twenty end-to-end test purchases, a deliberate double-consume that
   fails, a refund before consumption, `npm run verify:certificate` still green.
3. Go live at `MOLTENPOUR_MAX_TIER=2` for a week — the entry and volume rungs
   only — then raise to 5. Rollback is `MOLTENPOUR_MAX_TIER=0`, with the receipt
   exception keeping already-sold credits spendable.
4. Phase 4 gifting once the one-off funnel is understood.

Watch: paid pours per config load, checkout abandonment, 402 rate, webhook lag,
credits paid and unspent after 24 h, refund and dispute rate, and the ledger's
rarity mix per tier. The last one is the input to re-tuning the thresholds, which
are still calibrated against uniform noise rather than real pours — the corpus
spread moved to 71% Common when the free tier became Common-only, and that
number is a modeling artefact, not a forecast.

# Open decisions

- **Entry rung, 2.99 vs 3.99.** The one experiment worth running. 3.99 lifts the
  entry net from 2.60 to 3.57 (+37%) if conversion holds.
- **A fifth rarity** to give Crucible and Full Pour distinct ceilings. Large:
  new accent pair, new substance, corpus, Go port, certificate re-measurement.
- **Commemorative print** at USD 65. Deferred until the PII question is answered
  deliberately rather than by accident.
- **Accounts.** Not needed to charge, but a paid receipt is a stronger argument
  for them than a free collection ever was.



