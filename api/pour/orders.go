package pour

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"moltenpour/api/payments"
)

var (
	ErrPaymentRequired = errors.New("a paid order for this tier is required")
	ErrSampleUsed      = errors.New("this owner has already sealed a Sample")
)

type PurchaseStore interface {
	payments.OrderStore
	MintCheckout(context.Context, MintKey, Request, string, time.Time) (Record, bool, error)
	CheckoutBalance(ctx context.Context, ownerID, provider string) (credits []payments.Order, sampleAvailable bool, err error)
}

const orderSchema = `
CREATE TABLE IF NOT EXISTS orders (
	id                  TEXT PRIMARY KEY,
	owner_id            TEXT NOT NULL,
	request_key         TEXT NOT NULL,
	tier_index          INTEGER NOT NULL CHECK (tier_index > 0),
	amount_cents        INTEGER NOT NULL CHECK (amount_cents > 0),
	currency            TEXT NOT NULL,
	product_name        TEXT NOT NULL,
	return_origin       TEXT NOT NULL,
	provider            TEXT NOT NULL,
	status              TEXT NOT NULL CHECK (status IN ('pending', 'paid', 'expired', 'refunded')),
	created_at_ms       INTEGER NOT NULL,
	updated_at_ms       INTEGER NOT NULL,
	checkout_id         TEXT,
	checkout_url        TEXT,
	checkout_expires_ms INTEGER,
	payment_intent_id   TEXT,
	UNIQUE (owner_id, request_key),
	UNIQUE (provider, checkout_id),
	UNIQUE (provider, payment_intent_id)
);
CREATE INDEX IF NOT EXISTS orders_owner_recent ON orders (owner_id, created_at_ms DESC, id DESC);
CREATE TABLE IF NOT EXISTS stripe_events (
	id            TEXT PRIMARY KEY,
	order_id      TEXT NOT NULL REFERENCES orders (id),
	type          TEXT NOT NULL,
	received_at_ms INTEGER NOT NULL
);
`

func migrateOrderRedemption(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	columns := []struct{ name, definition string }{
		{"consumed_pour_id", "TEXT REFERENCES pours(id)"},
		{"tax_code", "TEXT NOT NULL DEFAULT ''"},
		{"tax_behavior", "TEXT NOT NULL DEFAULT ''"},
		{"charged_cents", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, column := range columns {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('orders') WHERE name = ?)`, column.name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE orders ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS orders_consumed_pour ON orders(consumed_pour_id) WHERE consumed_pour_id IS NOT NULL;
		CREATE INDEX IF NOT EXISTS orders_available_credit ON orders(owner_id, provider, tier_index, created_at_ms, id)
			WHERE status = 'paid' AND consumed_pour_id IS NULL;`); err != nil {
		return err
	}
	return tx.Commit()
}

const orderColumns = `
	id, owner_id, request_key, tier_index, amount_cents, currency, product_name,
	return_origin, provider, status, created_at_ms, updated_at_ms,
	checkout_id, checkout_url, checkout_expires_ms, payment_intent_id, consumed_pour_id, tax_code, tax_behavior, charged_cents
	FROM orders`

func scanOrder(scan func(...any) error) (payments.Order, error) {
	var o payments.Order
	var created, updated int64
	var checkoutID, checkoutURL, intentID, consumedPourID sql.NullString
	var expires sql.NullInt64
	err := scan(
		&o.ID, &o.OwnerID, &o.RequestKey, &o.TierIndex, &o.AmountCents, &o.Currency,
		&o.ProductName, &o.ReturnOrigin, &o.Provider, &o.Status, &created, &updated,
		&checkoutID, &checkoutURL, &expires, &intentID, &consumedPourID, &o.TaxCode, &o.TaxBehavior, &o.ChargedCents,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return payments.Order{}, payments.ErrOrderNotFound
	}
	if err != nil {
		return payments.Order{}, err
	}
	o.CreatedAt = time.UnixMilli(created).UTC()
	o.UpdatedAt = time.UnixMilli(updated).UTC()
	o.Checkout.ID = checkoutID.String
	o.Checkout.URL = checkoutURL.String
	if expires.Valid {
		o.Checkout.ExpiresAt = time.UnixMilli(expires.Int64).UTC()
	}
	o.PaymentIntentID = intentID.String
	o.ConsumedPourID = consumedPourID.String
	if consumedPourID.Valid {
		o.Status = payments.Consumed
	}
	return o, nil
}

func (s *sqliteStore) ReserveOrder(ctx context.Context, o payments.Order) (payments.Order, error) {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO orders (id, owner_id, request_key, tier_index, amount_cents, currency,
			product_name, return_origin, provider, status, created_at_ms, updated_at_ms, tax_code, tax_behavior)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?)
		ON CONFLICT(owner_id, request_key) DO NOTHING`,
		o.ID, o.OwnerID, o.RequestKey, o.TierIndex, o.AmountCents, o.Currency,
		o.ProductName, o.ReturnOrigin, o.Provider, o.CreatedAt.UnixMilli(), o.CreatedAt.UnixMilli(), o.TaxCode, o.TaxBehavior,
	)
	if err != nil {
		return payments.Order{}, err
	}
	return s.OrderByKey(ctx, o.OwnerID, o.RequestKey)
}

func (s *sqliteStore) OrderByKey(ctx context.Context, ownerID, key string) (payments.Order, error) {
	return scanOrder(s.db.QueryRowContext(ctx, `SELECT `+orderColumns+
		` WHERE owner_id = ? AND request_key = ?`, ownerID, key).Scan)
}

func (s *sqliteStore) OrderByID(ctx context.Context, ownerID, orderID string) (payments.Order, error) {
	return scanOrder(s.db.QueryRowContext(ctx, `SELECT `+orderColumns+
		` WHERE owner_id = ? AND id = ?`, ownerID, orderID).Scan)
}

func (s *sqliteStore) OrderByPaymentIntent(ctx context.Context, provider, intentID string) (payments.Order, error) {
	return scanOrder(s.db.QueryRowContext(ctx, `SELECT `+orderColumns+
		` WHERE provider = ? AND payment_intent_id = ?`, provider, intentID).Scan)
}

func (s *sqliteStore) ListOrders(ctx context.Context, ownerID, before string) (payments.OrderPage, error) {
	const limit = 50
	query := `SELECT ` + orderColumns + ` WHERE owner_id = ?`
	args := []any{ownerID}
	if before != "" {
		cursor, err := s.OrderByID(ctx, ownerID, before)
		if err != nil {
			return payments.OrderPage{}, err
		}
		query += ` AND (created_at_ms, id) < (?, ?)`
		args = append(args, cursor.CreatedAt.UnixMilli(), cursor.ID)
	}
	query += ` ORDER BY created_at_ms DESC, id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, append(args, limit+1)...)
	if err != nil {
		return payments.OrderPage{}, err
	}
	defer rows.Close()

	page := payments.OrderPage{Orders: make([]payments.Order, 0, limit)}
	for rows.Next() {
		if len(page.Orders) == limit {
			page.NextBefore = page.Orders[limit-1].ID
			break
		}
		order, err := scanOrder(rows.Scan)
		if err != nil {
			return payments.OrderPage{}, err
		}
		page.Orders = append(page.Orders, order)
	}
	return page, rows.Err()
}

func (s *sqliteStore) SaveCheckout(ctx context.Context, orderID string, checkout payments.CheckoutSession, now time.Time) (payments.Order, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return payments.Order{}, false, err
	}
	defer tx.Rollback()

	order, err := scanOrder(tx.QueryRowContext(ctx, `SELECT `+orderColumns+` WHERE id = ?`, orderID).Scan)
	if err != nil {
		return payments.Order{}, false, err
	}
	if order.Checkout.ID != "" && order.Checkout.ID != checkout.ID {
		return payments.Order{}, false, payments.ErrOrderMismatch
	}
	if order.Status != payments.Pending || order.Checkout.URL != "" {
		return order, false, nil
	}
	order.Checkout = checkout
	order.UpdatedAt = now.UTC().Truncate(time.Millisecond)
	if _, err := tx.ExecContext(ctx, `
		UPDATE orders SET checkout_id = ?, checkout_url = ?, checkout_expires_ms = ?, updated_at_ms = ?
		WHERE id = ?`, checkout.ID, checkout.URL, checkout.ExpiresAt.UnixMilli(), order.UpdatedAt.UnixMilli(), orderID); err != nil {
		return payments.Order{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return payments.Order{}, false, err
	}
	return order, true, nil
}

func (s *sqliteStore) ApplyPaymentEvent(ctx context.Context, event payments.Event, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var seen int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM stripe_events WHERE id = ?`, event.ID).Scan(&seen)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	order, err := scanOrder(tx.QueryRowContext(ctx, `SELECT `+orderColumns+` WHERE id = ?`, event.OrderID).Scan)
	if err != nil {
		return false, err
	}
	expectedBase := event.AmountCents
	if order.TaxBehavior == "exclusive" {
		expectedBase = event.SubtotalCents
	}
	if order.Provider != event.Provider || order.AmountCents != expectedBase || event.AmountCents < expectedBase ||
		(order.ChargedCents > 0 && event.Status != payments.Expired && order.ChargedCents != event.AmountCents) ||
		order.Currency != event.Currency ||
		(event.CheckoutSessionID != "" && order.Checkout.ID != "" && order.Checkout.ID != event.CheckoutSessionID) ||
		(event.PaymentIntentID != "" && order.PaymentIntentID != "" && order.PaymentIntentID != event.PaymentIntentID) {
		return false, payments.ErrOrderMismatch
	}

	status := order.Status
	switch event.Status {
	case payments.Paid, payments.Expired:
		if status == payments.Pending {
			status = event.Status
		}
	case payments.Refunded:
		// A verified refund can arrive before the Checkout completion.
		if status == payments.Pending || status == payments.Paid {
			status = payments.Refunded
		}
	default:
		return false, payments.ErrOrderMismatch
	}

	checkoutURL := order.Checkout.URL
	if status != payments.Pending {
		checkoutURL = ""
	}
	charged := order.ChargedCents
	if charged == 0 && (status == payments.Paid || status == payments.Refunded) && event.Status != payments.Expired {
		charged = event.AmountCents
	}
	if order.Status != payments.Consumed && (status != order.Status || charged != order.ChargedCents ||
		(order.Checkout.ID == "" && event.CheckoutSessionID != "") ||
		(order.PaymentIntentID == "" && event.PaymentIntentID != "")) {
		if _, err := tx.ExecContext(ctx, `
			UPDATE orders SET status = ?, updated_at_ms = ?,
				checkout_id = COALESCE(checkout_id, NULLIF(?, '')),
				payment_intent_id = COALESCE(payment_intent_id, NULLIF(?, '')),
				checkout_url = NULLIF(?, ''), charged_cents = ?
			WHERE id = ?`, status, now.UnixMilli(), event.CheckoutSessionID,
			event.PaymentIntentID, checkoutURL, charged, event.OrderID); err != nil {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO stripe_events (id, order_id, type, received_at_ms) VALUES (?, ?, ?, ?)`,
		event.ID, event.OrderID, event.Type, now.UnixMilli()); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *sqliteStore) CheckoutBalance(ctx context.Context, ownerID, provider string) ([]payments.Order, bool, error) {
	var sampleAvailable bool
	if err := s.db.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT 1 FROM pours WHERE owner_id = ? AND tier_index = 0)`, ownerID).Scan(&sampleAvailable); err != nil {
		return nil, false, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+orderColumns+` WHERE id IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY tier_index ORDER BY created_at_ms, id) AS ordinal
			FROM orders WHERE owner_id = ? AND provider = ? AND status = 'paid' AND consumed_pour_id IS NULL
		) WHERE ordinal = 1
	) ORDER BY tier_index`, ownerID, provider)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	credits := make([]payments.Order, 0, MaxTierIndex)
	for rows.Next() {
		order, err := scanOrder(rows.Scan)
		if err != nil {
			return nil, false, err
		}
		credits = append(credits, order)
	}
	return credits, sampleAvailable, rows.Err()
}
