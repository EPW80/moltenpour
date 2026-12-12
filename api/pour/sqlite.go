package pour

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"moltenpour/api/sigil"

	_ "modernc.org/sqlite"
)

// The ledger, as columns rather than an opaque blob.
//
// The escalation triggers at the bottom of app/sigil/telemetry.ts are stated as
// rates over the ledger — violations on more than 2% of pours, Singular share on
// tiers 3-5 above twice the modeled rate. Those are questions someone has to be
// able to ask of this table, so the fields they are about are columns.
//
// ledger_position is UNIQUE and global rather than per-owner. "No. 1,284" is the
// Office's ledger, not the visitor's, and one continuous sequence is what makes
// the register read as institutional. serial is UNIQUE because it is derived
// from the position and a duplicate would mean the position logic broke.
const schema = `
CREATE TABLE IF NOT EXISTS pours (
	id              TEXT    PRIMARY KEY,
	owner_id        TEXT    NOT NULL,
	ledger_position INTEGER NOT NULL UNIQUE,
	tier_index      INTEGER NOT NULL,
	amount_cents    INTEGER NOT NULL,
	timestamp_ms    INTEGER NOT NULL,
	droplets_landed REAL    NOT NULL,
	peak_velocity   REAL    NOT NULL,
	tilt_energy     REAL    NOT NULL,
	hold_ms         REAL    NOT NULL,
	violations      TEXT    NOT NULL,
	seed            INTEGER NOT NULL,
	rarity          TEXT    NOT NULL,
	rarity_score    REAL    NOT NULL,
	serial          TEXT    NOT NULL UNIQUE,
	batch           TEXT    NOT NULL,
	mass_grams      REAL    NOT NULL,
	issued          TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS pours_owner ON pours (owner_id, ledger_position DESC);
`

// The idempotency key: one owner, one pour-start, one pour. See MintKey.
//
// Kept apart from schema so a ledger that predates it gets the index on its
// next open, and so a failure here can be told apart from a failure creating
// the table. It also serves the lookup every Append makes before minting.
const startIndex = `CREATE UNIQUE INDEX IF NOT EXISTS pours_owner_start ON pours (owner_id, timestamp_ms);`

type sqliteStore struct {
	db *sql.DB
}

// NewSQLiteStore opens (and creates if needed) the ledger at path.
//
// Pass ":memory:" for an ephemeral one — used by the tests to exercise this
// implementation rather than only the in-memory map.
func NewSQLiteStore(path string) (interface {
	Store
	PurchaseStore
}, error) {
	// WAL so a reader is never blocked by the writer; busy_timeout so a
	// contended write waits rather than failing outright. _txlock=immediate is
	// what lets that wait happen: Append reads before it writes, and a deferred
	// transaction that has read cannot wait for another process's write lock —
	// SQLite fails its upgrade with SQLITE_BUSY at once, ignoring the timeout.
	dsn := fmt.Sprintf("file:%s?_txlock=immediate&_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open ledger: %w", err)
	}

	// One writer. SQLite serializes writes anyway, and holding the connection
	// count at one turns a class of SQLITE_BUSY races into ordinary waiting —
	// worth far more here than concurrency the ledger will never need.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create ledger schema: %w", err)
	}
	if _, err := db.Exec(startIndex); err != nil {
		err = explainStartIndexFailure(db, err)
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(orderSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create order schema: %w", err)
	}
	if err := migrateOrderRedemption(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate order redemption: %w", err)
	}
	return &sqliteStore{db: db}, nil
}

// explainStartIndexFailure names the likely cause when the unique index will
// not build. A ledger written before the index existed can hold the very
// duplicates it forbids — a retry after a lost response minted a second
// position for the same pour — and an operator needs to be told that rather
// than handed a bare constraint error.
func explainStartIndexFailure(db *sql.DB, err error) error {
	var dupes int
	if qerr := db.QueryRow(`SELECT COUNT(*) FROM (
		SELECT 1 FROM pours GROUP BY owner_id, timestamp_ms HAVING COUNT(*) > 1
	)`).Scan(&dupes); qerr == nil && dupes > 0 {
		return fmt.Errorf("create pours_owner_start index: the ledger holds %d (owner_id, timestamp_ms) pairs minted more than once, "+
			"left by retries before minting was idempotent; resolve them before starting: %w", dupes, err)
	}
	return fmt.Errorf("create pours_owner_start index: %w", err)
}

// Ping proves the connection is open and the pours table is readable, which a
// bare PingContext does not: it would pass against a file that lost its schema.
func (s *sqliteStore) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return err
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM pours LIMIT 1`).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // an empty ledger is a healthy one
	}
	return err
}

func (s *sqliteStore) Close() error { return s.db.Close() }

func (s *sqliteStore) Append(ctx context.Context, key MintKey, mint func(ledgerPosition int) (Record, error)) (Record, bool, error) {
	return s.append(ctx, key, "", "", time.Time{}, func(position, _ int) (Record, error) { return mint(position) })
}

func (s *sqliteStore) MintCheckout(ctx context.Context, key MintKey, req Request, provider string, now time.Time) (Record, bool, error) {
	if provider == "" || req.TierIndex < 0 || req.TierIndex > MaxTierIndex || req.TierIndex != key.TierIndex ||
		req.TimestampMs != key.TimestampMs || (req.TierIndex == 0 && req.OrderID != "") {
		return Record{}, false, ErrValidation
	}
	return s.append(ctx, key, provider, req.OrderID, now, func(position, cents int) (Record, error) {
		return mintAtPrice(req, position, key.OwnerID, now, cents)
	})
}

func (s *sqliteStore) append(ctx context.Context, key MintKey, provider, orderID string, now time.Time, mint func(position, cents int) (Record, error)) (Record, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, false, fmt.Errorf("begin pour transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op once committed

	// The replay lookup is inside the transaction for the same reason the
	// position read is: two concurrent retries of one pour must not both miss.
	existing, err := scanRecord(tx.QueryRowContext(ctx,
		`SELECT `+selectColumns+` WHERE owner_id = ? AND timestamp_ms = ?`,
		key.OwnerID, key.TimestampMs).Scan)
	switch {
	case err == nil:
		if existing.TierIndex != key.TierIndex {
			return Record{}, false, ErrConflict
		}
		if provider != "" && key.TierIndex > 0 {
			var redeemed string
			err := tx.QueryRowContext(ctx, `SELECT id FROM orders WHERE consumed_pour_id = ?`, existing.ID).Scan(&redeemed)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return Record{}, false, err
			}
			if redeemed != orderID {
				return Record{}, false, ErrConflict
			}
		}
		return existing, true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return Record{}, false, fmt.Errorf("look up pour by start: %w", err)
	}

	cents := 0
	if provider != "" {
		cents, err = checkoutPrice(ctx, tx, key, provider, orderID)
		if err != nil {
			return Record{}, false, err
		}
	}

	// Read the position and insert inside one transaction. The position feeds
	// the serial and the batch, so reading it outside would let two concurrent
	// pours print the same serial — the thing TestConcurrentAppendsGetUniqueSerials
	// exists to catch.
	var position int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(ledger_position), 0) + 1 FROM pours`).Scan(&position); err != nil {
		return Record{}, false, fmt.Errorf("read ledger position: %w", err)
	}

	// mint's own error (typically pour.ErrValidation) is returned as-is — it
	// is not a store failure, and the HTTP layer distinguishes it by identity.
	rec, err := mint(position, cents)
	if err != nil {
		return Record{}, false, err
	}

	violations, err := json.Marshal(rec.Violations)
	if err != nil {
		return Record{}, false, fmt.Errorf("marshal violations: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO pours (
			id, owner_id, ledger_position, tier_index, amount_cents, timestamp_ms,
			droplets_landed, peak_velocity, tilt_energy, hold_ms,
			violations, seed, rarity, rarity_score, serial, batch, mass_grams, issued
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.OwnerID, rec.LedgerPosition, rec.TierIndex, rec.AmountCents, rec.TimestampMs,
		rec.Telemetry.DropletsLanded, rec.Telemetry.PeakVelocity, rec.Telemetry.TiltEnergy, rec.Telemetry.HoldMs,
		string(violations), int64(rec.Seed), string(rec.Rarity), rec.RarityScore,
		rec.Serial, rec.Batch, rec.MassGrams, rec.Issued,
	); err != nil {
		return Record{}, false, fmt.Errorf("insert pour: %w", err)
	}

	if provider != "" && key.TierIndex > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE orders SET consumed_pour_id = ?, updated_at_ms = ?
			WHERE id = ? AND owner_id = ? AND tier_index = ? AND provider = ? AND status = 'paid' AND consumed_pour_id IS NULL`,
			rec.ID, now.UnixMilli(), orderID, key.OwnerID, key.TierIndex, provider)
		if err != nil {
			return Record{}, false, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return Record{}, false, err
		}
		if count != 1 {
			return Record{}, false, ErrPaymentRequired
		}
	}
	if err := tx.Commit(); err != nil {
		return Record{}, false, fmt.Errorf("commit pour: %w", err)
	}
	return rec, false, nil
}

func checkoutPrice(ctx context.Context, tx *sql.Tx, key MintKey, provider, orderID string) (int, error) {
	if key.TierIndex == 0 {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pours WHERE owner_id = ? AND tier_index = 0)`, key.OwnerID).Scan(&exists)
		if err == nil && exists {
			return 0, ErrSampleUsed
		}
		return 0, err
	}
	var cents int
	err := tx.QueryRowContext(ctx, `SELECT amount_cents FROM orders
		WHERE id = ? AND owner_id = ? AND tier_index = ? AND provider = ? AND status = 'paid' AND consumed_pour_id IS NULL`,
		orderID, key.OwnerID, key.TierIndex, provider).Scan(&cents)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrPaymentRequired
	}
	return cents, err
}

const selectColumns = `
	id, owner_id, ledger_position, tier_index, amount_cents, timestamp_ms,
	droplets_landed, peak_velocity, tilt_energy, hold_ms,
	violations, seed, rarity, rarity_score, serial, batch, mass_grams, issued
	FROM pours`

func scanRecord(scan func(...any) error) (Record, error) {
	var r Record
	var violations string
	var seed int64
	var rarity string

	if err := scan(
		&r.ID, &r.OwnerID, &r.LedgerPosition, &r.TierIndex, &r.AmountCents, &r.TimestampMs,
		&r.Telemetry.DropletsLanded, &r.Telemetry.PeakVelocity, &r.Telemetry.TiltEnergy, &r.Telemetry.HoldMs,
		&violations, &seed, &rarity, &r.RarityScore, &r.Serial, &r.Batch, &r.MassGrams, &r.Issued,
	); err != nil {
		return Record{}, err
	}

	r.Seed = uint32(seed)
	r.Rarity = sigil.Rarity(rarity)
	if err := json.Unmarshal([]byte(violations), &r.Violations); err != nil {
		return Record{}, err
	}
	// [] rather than null: the client iterates this, and JSON null there is the
	// same nil-vs-empty distinction that cost a cycle in the original Go port.
	if r.Violations == nil {
		r.Violations = []string{}
	}
	return r, nil
}

func (s *sqliteStore) Get(ctx context.Context, id, ownerID string) (Record, error) {
	// Owner is part of the WHERE, not a check afterwards. Someone else's pour is
	// ErrNotFound: whether a serial exists is not public information.
	row := s.db.QueryRowContext(ctx, `SELECT `+selectColumns+` WHERE id = ? AND owner_id = ?`, id, ownerID)
	rec, err := scanRecord(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	return rec, err
}

func (s *sqliteStore) List(ctx context.Context, ownerID string) ([]Record, error) {
	return scanRecords(s.db.QueryContext(ctx, `SELECT `+selectColumns+` WHERE owner_id = ? ORDER BY ledger_position DESC`, ownerID))
}

func (s *sqliteStore) ListPage(ctx context.Context, ownerID string, before, limit int) (Page, error) {
	if before > 0 {
		records, err := scanRecords(s.db.QueryContext(ctx, `SELECT `+selectColumns+` WHERE owner_id = ? AND ledger_position < ? ORDER BY ledger_position DESC LIMIT ?`, ownerID, before, limit+1))
		if err != nil {
			return Page{}, err
		}
		return makePage(records, limit, nil), nil
	}
	// The summary and first page describe the same ledger snapshot.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	records, err := scanRecords(tx.QueryContext(ctx, `SELECT `+selectColumns+` WHERE owner_id = ? ORDER BY ledger_position DESC LIMIT ?`, ownerID, limit+1))
	if err != nil {
		return Page{}, err
	}
	var summary CollectionSummary
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(amount_cents), 0) FROM pours WHERE owner_id = ?`, ownerID).Scan(&summary.Count, &summary.TotalCents); err != nil {
		return Page{}, err
	}
	if err := tx.Commit(); err != nil {
		return Page{}, err
	}
	return makePage(records, limit, &summary), nil
}

func scanRecords(rows *sql.Rows, err error) ([]Record, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Non-nil so the handler encodes [] rather than null for an empty collection.
	out := []Record{}
	for rows.Next() {
		rec, err := scanRecord(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
