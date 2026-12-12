package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"moltenpour/api/payments"
)

func signedDelivery(h http.Handler, raw string, timestamp time.Time, secret string) *httptest.ResponseRecorder {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", timestamp.Unix(), raw)
	r := httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", strings.NewReader(raw))
	r.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v0=00,v1=00,v1=%x", timestamp.Unix(), mac.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sessionDelivery(eventID string, order checkoutResponse, kind, status, paymentStatus string, amount int) string {
	return fmt.Sprintf(`{"id":%q,"type":%q,"livemode":false,"data":{"object":{
		"object":"checkout.session","id":%q,"client_reference_id":%q,"mode":"payment",
		"livemode":false,"status":%q,"payment_status":%q,"payment_intent":"pi_fixture",
		"amount_total":%d,"currency":"usd"}}}`,
		eventID, kind, "fake_cs_"+order.Order.ID, order.Order.ID, status, paymentStatus, amount)
}

func refundDelivery(eventID, eventType, status string, amount int) string {
	return fmt.Sprintf(`{"id":%q,"type":%q,"livemode":false,"data":{"object":{
		"object":"refund","id":"re_fixture","payment_intent":"pi_fixture","status":%q,"amount":%d,"currency":"usd"}}}`,
		eventID, eventType, status, amount)
}

func expectOrderStatus(t *testing.T, v *visitor, id string, expected payments.Status) {
	t.Helper()
	w := v.do("GET", "/api/orders/"+id, "")
	var order payments.Order
	if err := json.Unmarshal(w.Body.Bytes(), &order); w.Code != http.StatusOK || err != nil || order.Status != expected {
		t.Fatalf("want %s, got HTTP %d %s", expected, w.Code, w.Body)
	}
}

func TestSignedWebhooksAndMintIsolation(t *testing.T) {
	s := checkoutServer(t, payments.Fake{})
	h := s.Routes()
	v := newVisitor(t, h)
	v.do("GET", "/api/orders", "")
	order := readCheckout(t, postOrder(v, checkoutKey, `{"tierIndex":1}`), http.StatusCreated)
	deliver := func(raw string, timestamp time.Time, secret string, want int) {
		t.Helper()
		w := signedDelivery(h, raw, timestamp, secret)
		if w.Code != want || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("webhook HTTP %d, want %d: %s", w.Code, want, w.Body)
		}
	}

	if res := v.do("GET", "/?checkout=success&order="+order.Order.ID, ""); res.Code == http.StatusInternalServerError {
		t.Fatalf("checkout landing: HTTP %d", res.Code)
	}
	expectOrderStatus(t, v, order.Order.ID, payments.Pending)
	complete := sessionDelivery("evt_paid", order, "checkout.session.completed", "complete", "paid", 299)
	deliver(complete, now, "whsec_wrong", http.StatusBadRequest)
	deliver(complete, now.Add(-6*time.Minute), s.cfg.Payments.WebhookSecret, http.StatusBadRequest)
	deliver(complete, now.Add(6*time.Minute), s.cfg.Payments.WebhookSecret, http.StatusBadRequest)
	deliver(sessionDelivery("evt_wrong_total", order, "checkout.session.completed", "complete", "paid", 1),
		now, s.cfg.Payments.WebhookSecret, http.StatusBadRequest)
	deliver(sessionDelivery("evt_unpaid", order, "checkout.session.completed", "complete", "unpaid", 299),
		now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	expectOrderStatus(t, v, order.Order.ID, payments.Pending)

	deliver(complete, now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	deliver(complete, now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	deliver(sessionDelivery("evt_late_expiry", order, "checkout.session.expired", "expired", "unpaid", 299),
		now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	deliver(refundDelivery("evt_pending_refund", "refund.created", "pending", 299),
		now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	deliver(refundDelivery("evt_partial_refund", "refund.created", "succeeded", 100),
		now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	expectOrderStatus(t, v, order.Order.ID, payments.Paid)

	mint := fmt.Sprintf(`{"tierIndex":1,"timestampMs":%d,"telemetry":{"holdMs":1}}`, now.UnixMilli())
	if res := v.do("POST", "/api/pours", mint); res.Code != http.StatusPaymentRequired {
		t.Fatalf("paid tier was accepted without its order: HTTP %d %s", res.Code, res.Body)
	}
	mint = fmt.Sprintf(`{"tierIndex":0,"timestampMs":%d,"telemetry":{"holdMs":1}}`, now.UnixMilli())
	if res := v.do("POST", "/api/pours", mint); res.Code != http.StatusCreated {
		t.Fatalf("sandbox blocked the free pour: HTTP %d %s", res.Code, res.Body)
	}

	deliver(refundDelivery("evt_refund", "refund.updated", "succeeded", 299),
		now, s.cfg.Payments.WebhookSecret, http.StatusNoContent)
	expectOrderStatus(t, v, order.Order.ID, payments.Refunded)
	replay := readCheckout(t, postOrder(v, checkoutKey, `{"tierIndex":1}`), http.StatusOK)
	if replay.CheckoutURL != "" || replay.Order.Status != payments.Refunded {
		t.Fatalf("terminal order replay: %+v", replay)
	}
}

type refundProvider struct {
	payments.Fake
	lookup func(string) (payments.PaymentIntent, error)
}

func (p refundProvider) LookupPaymentIntent(_ context.Context, id string) (payments.PaymentIntent, error) {
	return p.lookup(id)
}

func TestExpiryAndOutOfOrderRefundWhenCheckoutIsPaused(t *testing.T) {
	intent := payments.PaymentIntent{}
	lookups := 0
	p := refundProvider{lookup: func(id string) (payments.PaymentIntent, error) {
		lookups++
		if id != "pi_fixture" || lookups == 1 {
			return payments.PaymentIntent{}, errors.New("temporary provider lookup failure")
		}
		return intent, nil
	}}
	s := checkoutServer(t, p)
	h := s.Routes()
	v := newVisitor(t, h)
	v.do("GET", "/api/orders", "")
	paid := readCheckout(t, postOrder(v, checkoutKey, `{"tierIndex":2}`), http.StatusCreated)
	otherKey := "c23a2b97-2186-4266-9ac0-8a25382ef302"
	abandoned := readCheckout(t, postOrder(v, otherKey, `{"tierIndex":1}`), http.StatusCreated)
	intent = payments.PaymentIntent{OrderID: paid.Order.ID, AmountCents: 1299, Currency: "usd", Paid: true}

	s.cfg.Payments.MaxTierIndex = 0
	if res := postOrder(v, "c23a2b97-2186-4266-9ac0-8a25382ef303", `{"tierIndex":1}`); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("paused checkout created an order: HTTP %d", res.Code)
	}
	apply := func(raw string, expected int) {
		t.Helper()
		if w := signedDelivery(h, raw, now, s.cfg.Payments.WebhookSecret); w.Code != expected {
			t.Fatalf("webhook HTTP %d, want %d: %s", w.Code, expected, w.Body)
		}
	}
	early := refundDelivery("evt_early", "refund.created", "succeeded", 1299)
	apply(early, http.StatusServiceUnavailable)
	expectOrderStatus(t, v, paid.Order.ID, payments.Pending)
	apply(early, http.StatusNoContent)
	apply(early, http.StatusNoContent)
	if lookups != 2 {
		t.Fatalf("provider lookups = %d, want 2", lookups)
	}
	apply(sessionDelivery("evt_complete_after_refund", paid, "checkout.session.completed", "complete", "paid", 1299),
		http.StatusNoContent)
	expectOrderStatus(t, v, paid.Order.ID, payments.Refunded)
	apply(sessionDelivery("evt_expired", abandoned, "checkout.session.expired", "expired", "unpaid", 299),
		http.StatusNoContent)
	expectOrderStatus(t, v, abandoned.Order.ID, payments.Expired)
}
