package pour

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"moltenpour/api/payments"
	"moltenpour/api/sigil"
)

func pendingOrder(id, owner, key string) payments.Order {
	return payments.Order{
		ID: id, OwnerID: owner, RequestKey: key, TierIndex: 1, AmountCents: 299,
		Currency: "usd", ProductName: "Measure", ReturnOrigin: "https://example.com",
		Provider: "fake", CreatedAt: when,
	}
}

func TestOrderMigrationAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	record, _, err := appendPour(store, ownerA, fresh(0, sigil.Telemetry{HoldMs: 1}), when)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.(*sqliteStore).db.Exec(`DROP TABLE stripe_events; DROP TABLE orders`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	order := pendingOrder("order-a", ownerA, "key-a")
	if _, err := store.ReserveOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	first := payments.CheckoutSession{ID: "cs_a", URL: "https://checkout.example/cs_a", ExpiresAt: when.Add(time.Hour)}
	if _, created, err := store.SaveCheckout(ctx, order.ID, first, when); err != nil || !created {
		t.Fatalf("save checkout: created=%t err=%v", created, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err := store.Get(ctx, record.ID, ownerA)
	if err != nil || got.Serial != record.Serial {
		t.Fatalf("old pour: got=%+v err=%v", got, err)
	}
	retry := pendingOrder("new-id", ownerA, order.RequestKey)
	retry.AmountCents++
	retry.ReturnOrigin = "https://different.example"
	saved, err := store.ReserveOrder(ctx, retry)
	if err != nil || saved.ID != order.ID || saved.AmountCents != order.AmountCents ||
		saved.ReturnOrigin != order.ReturnOrigin || saved.Checkout != first {
		t.Fatalf("reopened order: got=%+v err=%v", saved, err)
	}
}

func TestOrderPageIsStableAndOwnerScoped(t *testing.T) {
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i := 0; i < 52; i++ {
		id := fmt.Sprintf("order-%02d", i)
		if _, err := store.ReserveOrder(ctx, pendingOrder(id, ownerA, id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ReserveOrder(ctx, pendingOrder("foreign", ownerB, "order-51")); err != nil {
		t.Fatal(err)
	}
	first, err := store.ListOrders(ctx, ownerA, "")
	if err != nil || len(first.Orders) != 50 || first.Orders[0].ID != "order-51" || first.NextBefore != "order-02" {
		t.Fatalf("first page size=%d cursor=%s err=%v", len(first.Orders), first.NextBefore, err)
	}
	second, err := store.ListOrders(ctx, ownerA, first.NextBefore)
	if err != nil || len(second.Orders) != 2 || second.Orders[0].ID != "order-01" || second.NextBefore != "" {
		t.Fatalf("second page: %+v err=%v", second, err)
	}
	if _, err := store.ListOrders(ctx, ownerA, "foreign"); !errors.Is(err, payments.ErrOrderNotFound) {
		t.Fatalf("foreign page cursor: %v", err)
	}
	if _, err := store.OrderByID(ctx, ownerB, "order-51"); !errors.Is(err, payments.ErrOrderNotFound) {
		t.Fatalf("foreign order: %v", err)
	}
}

func TestPaymentEventCommitsWithOrderTransition(t *testing.T) {
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	order := pendingOrder("order-a", ownerA, "key-a")
	if _, err := store.ReserveOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	db := store.(*sqliteStore).db
	if _, err := db.Exec(`CREATE TRIGGER fail_event BEFORE INSERT ON stripe_events
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END;`); err != nil {
		t.Fatal(err)
	}
	event := payments.Event{
		ID: "evt_a", Type: "refund.created", Provider: "fake", OrderID: order.ID,
		PaymentIntentID: "pi_a", AmountCents: 299, Currency: "usd", Status: payments.Refunded,
	}
	if applied, err := store.ApplyPaymentEvent(ctx, event, when); err == nil || applied {
		t.Fatalf("failed insert: applied=%t err=%v", applied, err)
	}
	current, err := store.OrderByID(ctx, ownerA, order.ID)
	if err != nil || current.Status != payments.Pending || current.PaymentIntentID != "" {
		t.Fatalf("failed insert kept transition: got=%+v err=%v", current, err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_event`); err != nil {
		t.Fatal(err)
	}
	if applied, err := store.ApplyPaymentEvent(ctx, event, when); err != nil || !applied {
		t.Fatalf("redelivery: applied=%t err=%v", applied, err)
	}
	if applied, err := store.ApplyPaymentEvent(ctx, event, when); err != nil || applied {
		t.Fatalf("duplicate: applied=%t err=%v", applied, err)
	}
	event.ID, event.Type, event.Status = "evt_b", "checkout.session.completed", payments.Paid
	event.CheckoutSessionID = "cs_a"
	if applied, err := store.ApplyPaymentEvent(ctx, event, when); err != nil || !applied {
		t.Fatalf("late completion: applied=%t err=%v", applied, err)
	}
	current, err = store.OrderByPaymentIntent(ctx, "fake", "pi_a")
	if err != nil || current.Status != payments.Refunded || current.Checkout.ID != "cs_a" {
		t.Fatalf("late completion reopened order: got=%+v err=%v", current, err)
	}
}

func TestConcurrentRedemptionClaimsOneLedgerPosition(t *testing.T) {
	store, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	order := pendingOrder("order-race", ownerA, "request-key")
	order.AmountCents = 359
	if _, err := store.ReserveOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	event := payments.Event{
		ID: "evt_race", Provider: "fake", OrderID: order.ID, Type: "checkout.session.completed",
		AmountCents: order.AmountCents, Currency: order.Currency, Status: payments.Paid,
	}
	if _, err := store.ApplyPaymentEvent(ctx, event, when); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			ts := when.Add(-time.Duration(i) * time.Second).UnixMilli()
			key := MintKey{OwnerID: ownerA, TierIndex: 1, TimestampMs: ts}
			req := Request{TierIndex: 1, TimestampMs: ts, OrderID: order.ID}
			_, _, err := store.MintCheckout(ctx, key, req, "fake", when)
			results <- err
		}()
	}
	first, second := <-results, <-results
	if !(first == nil && errors.Is(second, ErrPaymentRequired)) &&
		!(second == nil && errors.Is(first, ErrPaymentRequired)) {
		t.Fatalf("concurrent results: %v, %v", first, second)
	}
	pours, err := store.List(ctx, ownerA)
	if err != nil || len(pours) != 1 || pours[0].LedgerPosition != 1 || pours[0].AmountCents != 359 {
		t.Fatalf("paid ledger: %v err=%v", pours, err)
	}
}
