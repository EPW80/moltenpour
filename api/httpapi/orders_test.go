package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"moltenpour/api/payments"
	"moltenpour/api/pour"
	"moltenpour/api/session"
)

const checkoutKey = "c23a2b97-2186-4266-9ac0-8a25382ef301"

func checkoutServer(t *testing.T, provider payments.Provider) *Server {
	t.Helper()
	store, err := pour.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(store, session.New("test-secret", false, log), log, Config{
		Payments: &CheckoutConfig{
			Store: store, Provider: provider, MaxTierIndex: 2,
			PublicOrigin: "https://example.com", WebhookSecret: "whsec_fixture",
		},
	})
	s.now = func() time.Time { return now }
	return s
}

func postOrder(v *visitor, key, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/orders", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", key)
	for _, cookie := range v.cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	v.handler.ServeHTTP(w, r)
	return w
}

func readCheckout(t *testing.T, w *httptest.ResponseRecorder, status int) checkoutResponse {
	t.Helper()
	if w.Code != status {
		t.Fatalf("checkout HTTP %d, want %d: %s", w.Code, status, w.Body)
	}
	var result checkoutResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCheckoutOrderContract(t *testing.T) {
	s := checkoutServer(t, payments.Fake{})
	h := s.Routes()
	v := newVisitor(t, h)
	if res := postOrder(v, checkoutKey, `{"tierIndex":1}`); res.Code != http.StatusPreconditionRequired {
		t.Fatalf("checkout without an owner: HTTP %d", res.Code)
	}
	if res := v.do("GET", "/api/orders", ""); res.Code != http.StatusOK || res.Body.String() != "{\"orders\":[],\"sampleAvailable\":true}\n" {
		t.Fatalf("initialize owner: HTTP %d %s", res.Code, res.Body)
	}
	if res := postOrder(v, checkoutKey, `{"tierIndex":1,"amountCents":1}`); res.Code != http.StatusBadRequest {
		t.Fatalf("client price accepted: HTTP %d", res.Code)
	}
	if res := postOrder(v, checkoutKey, `{"tierIndex":3}`); res.Code != http.StatusUnprocessableEntity {
		t.Fatalf("withdrawn tier: HTTP %d", res.Code)
	}
	first := readCheckout(t, postOrder(v, checkoutKey, `{"tierIndex":1}`), http.StatusCreated)
	if first.Order.ID == "" || first.Order.Status != payments.Pending || first.Order.AmountCents != 299 || first.CheckoutURL == "" {
		t.Fatalf("unexpected first checkout: %+v", first)
	}
	replay := readCheckout(t, postOrder(v, strings.ToUpper(checkoutKey), `{"tierIndex":1}`), http.StatusOK)
	if replay.Order.ID != first.Order.ID || replay.CheckoutURL != first.CheckoutURL {
		t.Fatalf("replay changed checkout: %+v", replay)
	}
	if res := postOrder(v, checkoutKey, `{"tierIndex":2}`); res.Code != http.StatusConflict {
		t.Fatalf("key reused across tiers: HTTP %d", res.Code)
	}

	path := "/api/orders/" + first.Order.ID
	if res := v.do("GET", path, ""); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "checkout.invalid") {
		t.Fatalf("owner detail: HTTP %d %s", res.Code, res.Body)
	}
	stranger := newVisitor(t, h)
	stranger.do("GET", "/api/orders", "")
	if res := stranger.do("GET", path, ""); res.Code != http.StatusNotFound {
		t.Fatalf("foreign order exposed: HTTP %d", res.Code)
	}
	if res := stranger.do("GET", "/api/orders?before="+first.Order.ID, ""); res.Code != http.StatusNotFound {
		t.Fatalf("foreign cursor exposed: HTTP %d", res.Code)
	}
}

type checkoutStub struct {
	payments.Fake
	create func(context.Context, payments.Order) (payments.CheckoutSession, error)
}

func (p checkoutStub) CreateCheckout(ctx context.Context, o payments.Order) (payments.CheckoutSession, error) {
	return p.create(ctx, o)
}

func TestCheckoutLostResponseAndRetryWindow(t *testing.T) {
	var calls []payments.Order
	p := checkoutStub{create: func(ctx context.Context, order payments.Order) (payments.CheckoutSession, error) {
		calls = append(calls, order)
		if len(calls) == 1 || len(calls) == 3 {
			return payments.CheckoutSession{}, errors.New("lost provider response")
		}
		return (payments.Fake{}).CreateCheckout(ctx, order)
	}}
	s := checkoutServer(t, p)
	v := newVisitor(t, s.Routes())
	v.do("GET", "/api/orders", "")
	if res := postOrder(v, checkoutKey, `{"tierIndex":2}`); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("lost response: HTTP %d", res.Code)
	}
	s.cfg.Payments.PublicOrigin = "https://new.example.com"
	retry := readCheckout(t, postOrder(v, checkoutKey, `{"tierIndex":2}`), http.StatusCreated)
	if len(calls) != 2 || calls[0].ID != calls[1].ID || calls[0].ReturnOrigin != calls[1].ReturnOrigin ||
		retry.Order.AmountCents != 1299 {
		t.Fatalf("provider request changed: %+v", calls)
	}
	olderKey := "c23a2b97-2186-4266-9ac0-8a25382ef302"
	if res := postOrder(v, olderKey, `{"tierIndex":1}`); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("second interrupted checkout: HTTP %d", res.Code)
	}
	s.now = func() time.Time { return now.Add(time.Hour) }
	if res := postOrder(v, olderKey, `{"tierIndex":1}`); res.Code != http.StatusConflict || len(calls) != 3 {
		t.Fatalf("expired retry: HTTP %d, calls %d", res.Code, len(calls))
	}
}

func TestConcurrentCheckoutUsesOneOrderAndSession(t *testing.T) {
	inFlight := make(chan payments.Order, 2)
	p := checkoutStub{create: func(ctx context.Context, order payments.Order) (payments.CheckoutSession, error) {
		inFlight <- order
		return (payments.Fake{}).CreateCheckout(ctx, order)
	}}
	s := checkoutServer(t, p)
	v := newVisitor(t, s.Routes())
	v.do("GET", "/api/orders", "")
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- postOrder(v, checkoutKey, `{"tierIndex":1}`) }()
	}
	statuses := make(map[int]int)
	firstID, firstURL := "", ""
	for range 2 {
		res := <-responses
		statuses[res.Code]++
		body := readCheckout(t, res, res.Code)
		if firstID != "" && (body.Order.ID != firstID || body.CheckoutURL != firstURL) {
			t.Fatalf("concurrent create changed checkout: %+v", body)
		}
		firstID, firstURL = body.Order.ID, body.CheckoutURL
	}
	if statuses[http.StatusCreated] != 1 || statuses[http.StatusOK] != 1 {
		t.Fatalf("concurrent create statuses: %v", statuses)
	}
	close(inFlight)
	for order := range inFlight {
		if order.ID != firstID {
			t.Fatalf("concurrent provider calls used different keys: %s vs %s", order.ID, firstID)
		}
	}
}
