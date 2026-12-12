// Package pour turns a claimed pour into a minted record.
//
// The server is authoritative: it re-clamps the telemetry and recomputes the
// seed hash and the rarity rather than trusting anything the client reports. The
// client computes the same values only so its preview matches what will be
// minted.
package pour

import (
	"errors"
	"fmt"
	"time"

	"moltenpour/api/sigil"
)

// ErrValidation marks a Mint failure as the client's fault — a malformed or
// out-of-window request — as opposed to a store failure underneath it. The
// HTTP layer uses errors.Is against this to decide 400 vs. 500 without
// parsing error strings.
var ErrValidation = errors.New("invalid pour request")

// ErrClockSkew marks a Mint failure whose timestampMs fell outside the accepted
// settle window. It is still ErrValidation to the HTTP layer (a 400), but the
// client must tell a lapsed pour — recoverable, discard and begin again — apart
// from any other refusal, so it is carried as its own cause for errors.Is.
var ErrClockSkew = errors.New("pour timestamp outside the accepted window")

// Record is the pour, as stored and as the certificate renders it.
//
// The JSON field names are the contract with app/pour/record.ts. Changing one
// without changing the other breaks the certificate silently — it renders with
// a zero value rather than failing.
type Record struct {
	ID string `json:"id"`
	// Who poured it. Server-side only: the client already knows it is theirs,
	// and shipping owner ids to the browser would put one visitor's identifier
	// in another's reach the moment any listing leaked.
	OwnerID        string          `json:"-"`
	LedgerPosition int             `json:"ledgerPosition"`
	TierIndex      int             `json:"tierIndex"`
	AmountCents    int             `json:"amountCents"`
	TimestampMs    int64           `json:"timestampMs"`
	Telemetry      sigil.Telemetry `json:"telemetry"`
	Violations     []string        `json:"violations"`
	Seed           uint32          `json:"seed"`
	Rarity         sigil.Rarity    `json:"rarity"`
	RarityScore    float64         `json:"rarityScore"`

	Serial    string  `json:"serial"`
	Batch     string  `json:"batch"`
	MassGrams float64 `json:"massGrams"`
	Issued    string  `json:"issued"`
}

// Request is what the client posts.
//
// TimestampMs is chosen by the CLIENT, at pour-start. That is deliberate: it
// feeds the seed hash, so a server-invented timestamp would guarantee the minted
// sigil differed from the one the user watched form. It is bounded by
// maxClockSkew below.
type Request struct {
	TierIndex   int             `json:"tierIndex"`
	TimestampMs int64           `json:"timestampMs"`
	Telemetry   sigil.Telemetry `json:"telemetry"`
	OrderID     string          `json:"orderId,omitempty"`
}

// Prices, index-aligned with the tier table in app/ceremony/tiers.ts.
//
// IMPORTANT: change TypeScript first and regenerate the corpus. The amount is
// hashed into the sigil seed, so these six numbers are part of the artifact's
// identity, not just its price. prices_test.go pins this table to the corpus.
var amountCents = [6]int{0, 299, 1299, 2999, 5999, 14900}

// MaxTierIndex is the highest tier the ledger can mint. A deployment may cap
// itself lower — see the tier ceiling in httpapi — but never higher.
const MaxTierIndex = len(amountCents) - 1

var tierNames = [len(amountCents)]string{"Sample", "Measure", "Draught", "Vessel", "Crucible", "Full Pour"}

// TierPrice returns the ledger's price and the label shown at Checkout.
func TierPrice(tierIndex int) (name string, cents int, ok bool) {
	if tierIndex < 0 || tierIndex > MaxTierIndex {
		return "", 0, false
	}
	return tierNames[tierIndex], amountCents[tierIndex], true
}

// Each landed droplet is this much metal. The certificate prints the total as
// MASS RENDERED IRRECOVERABLE.
const massPerDropletG = 3.79

// How far the client's pour-start timestamp may sit from the server's clock.
//
// A client can pick any instant inside this window and grind for a seed whose
// sigil it prefers. That is accepted: rarity is a pure function of the clamped
// telemetry and the tier and does not read the hash at all, so grinding changes
// only which splatter you get, never how rare it is. The window exists to stop a
// replayed or far-future timestamp, not to stop that.
const maxClockSkew = 5 * time.Minute

// Mint validates, clamps, and derives everything the certificate prints.
//
// ledgerPosition is supplied by the store, which owns ordering. ownerID comes
// from the session, never from the request body — a client that could name its
// own owner could mint into someone else's collection.
func Mint(req Request, ledgerPosition int, ownerID string, now time.Time) (Record, error) {
	if req.TierIndex < 0 || req.TierIndex >= len(amountCents) {
		return Record{}, fmt.Errorf("%w: tierIndex %d out of range", ErrValidation, req.TierIndex)
	}

	return mintAtPrice(req, ledgerPosition, ownerID, now, amountCents[req.TierIndex])
}

func mintAtPrice(req Request, ledgerPosition int, ownerID string, now time.Time, cents int) (Record, error) {
	nowMs := now.UnixMilli()
	skewMs := maxClockSkew.Milliseconds()
	if req.TimestampMs < nowMs-skewMs || req.TimestampMs > nowMs+skewMs {
		return Record{}, fmt.Errorf("%w: %w: timestampMs %d outside the accepted window", ErrValidation, ErrClockSkew, req.TimestampMs)
	}

	// The wall clock the client had available: pour-start to now. A pour cannot
	// outlast it, which is what stops a client claiming a 15-second hold on a
	// request it sent two seconds after starting.
	wallClockMs := float64(nowMs - req.TimestampMs)
	if wallClockMs < 0 {
		wallClockMs = 0
	}

	clamped := sigil.ClampTelemetry(req.Telemetry, req.TierIndex, wallClockMs)

	seed := sigil.HashSeed(sigil.BurnSeed{
		TierIndex:   req.TierIndex,
		AmountCents: cents,
		TimestampMs: req.TimestampMs,
		Telemetry:   clamped.Telemetry,
	})

	violations := clamped.Violations
	if violations == nil {
		// [] rather than null: the client iterates this, and a JSON null there is
		// the same distinction that cost a cycle in the Go port's first test run.
		violations = []string{}
	}

	return Record{
		ID:             fmt.Sprintf("%08x-%d", seed, ledgerPosition),
		OwnerID:        ownerID,
		LedgerPosition: ledgerPosition,
		TierIndex:      req.TierIndex,
		AmountCents:    cents,
		TimestampMs:    req.TimestampMs,
		Telemetry:      clamped.Telemetry,
		Violations:     violations,
		Seed:           seed,
		Rarity:         sigil.Classify(clamped.Telemetry, req.TierIndex),
		RarityScore:    sigil.RarityScore(clamped.Telemetry, req.TierIndex),

		Serial:    fmt.Sprintf("MP-%07d-%04X", ledgerPosition, seed&0xFFFF),
		Batch:     fmt.Sprintf("%03d-%c", ledgerPosition%1000, 'A'+rune(seed%26)),
		MassGrams: clamped.Telemetry.DropletsLanded * massPerDropletG,
		// ISO YYYY-MM-DD, never localized — the deadpan register depends on it.
		Issued: now.UTC().Format("2006-01-02"),
	}, nil
}
