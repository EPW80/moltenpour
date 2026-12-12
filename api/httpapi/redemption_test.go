package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"moltenpour/api/payments"
	"moltenpour/api/pour"
)

type liveCheckoutFixture struct{ payments.Fake }

func (liveCheckoutFixture) Name() string { return payments.ProviderStripeLive }

func TestLiveCheckoutRedeemsOnePaidOrderAtItsBasePrice(t *testing.T) {
	s := checkoutServer(t, liveCheckoutFixture{})
	s.cfg.Payments.TaxCode = "txcd_10505001"
	s.cfg.Payments.TaxBehavior = "exclusive"
	h := s.Routes()
	buyer := newVisitor(t, h)
	buyer.do("GET", "/api/orders", "")
	owner := buyer.cookies[0]
	request := httptest.NewRequest("GET", "/", nil)
	request.AddCookie(owner)
	orderID := "mpo_EXCLUSIVE"
	order := payments.Order{
		ID: orderID, OwnerID: s.sessions.ExistingOwnerID(request), RequestKey: checkoutKey,
		Provider: payments.ProviderStripeLive, TierIndex: 1, AmountCents: 299, Currency: "usd",
		ProductName: "Measure", ReturnOrigin: "https://example.com", CreatedAt: now,
		TaxCode: s.cfg.Payments.TaxCode, TaxBehavior: "exclusive",
	}
	if _, err := s.cfg.Payments.Store.ReserveOrder(t.Context(), order); err != nil {
		t.Fatal(err)
	}
	complete := `{"id":"evt_paid_live","type":"checkout.session.completed","livemode":true,"data":{"object":{
		"object":"checkout.session","id":"cs_live_fixture","client_reference_id":"mpo_EXCLUSIVE",
		"mode":"payment","livemode":true,"status":"complete","payment_status":"paid",
		"payment_intent":"pi_live_fixture","amount_subtotal":299,"amount_total":325,"currency":"usd"}}}`

	post := func(v *visitor, tier int, id string, when time.Time) *httptest.ResponseRecorder {
		return v.do("POST", "/api/pours", fmt.Sprintf(
			`{"tierIndex":%d,"orderId":%q,"timestampMs":%d,"telemetry":{"holdMs":1}}`, tier, id, when.UnixMilli(),
		))
	}
	if res := post(buyer, 1, orderID, now); res.Code != http.StatusPaymentRequired {
		t.Fatalf("unpaid checkout: HTTP %d %s", res.Code, res.Body)
	}
	if res := signedDelivery(h, complete, now, s.cfg.Payments.WebhookSecret); res.Code != http.StatusNoContent {
		t.Fatalf("live completion: HTTP %d %s", res.Code, res.Body)
	}
	before := buyer.do("GET", "/api/orders", "")
	var balance payments.OrderPage
	if err := json.Unmarshal(before.Body.Bytes(), &balance); err != nil || len(balance.Credits) != 1 || balance.Credits[0].ID != orderID {
		t.Fatalf("paid credit missing: HTTP %d %s, error %v", before.Code, before.Body, err)
	}
	stranger := newVisitor(t, h)
	if res := post(stranger, 1, orderID, now); res.Code != http.StatusPaymentRequired {
		t.Fatalf("foreign checkout: HTTP %d %s", res.Code, res.Body)
	}
	if res := post(buyer, 2, orderID, now); res.Code != http.StatusPaymentRequired {
		t.Fatalf("different tier: HTTP %d %s", res.Code, res.Body)
	}
	if res := post(buyer, 1, orderID, now.Add(-time.Hour)); res.Code != http.StatusBadRequest {
		t.Fatalf("lapsed checkout: HTTP %d %s", res.Code, res.Body)
	}
	expectOrderStatus(t, buyer, orderID, payments.Paid)

	s.cfg.Payments.MaxTierIndex = 0
	record := post(buyer, 1, orderID, now)
	var minted pour.Record
	if err := json.Unmarshal(record.Body.Bytes(), &minted); record.Code != http.StatusCreated || err != nil ||
		minted.AmountCents != 299 || minted.LedgerPosition != 1 {
		t.Fatalf("paid mint while sales were paused: HTTP %d %s", record.Code, record.Body)
	}
	expectOrderStatus(t, buyer, orderID, payments.Consumed)
	replay := post(buyer, 1, orderID, now)
	if replay.Code != http.StatusOK || replay.Body.String() != record.Body.String() {
		t.Fatalf("retry changed the paid mint: HTTP %d %s", replay.Code, replay.Body)
	}
	if double := post(buyer, 1, orderID, now.Add(time.Second)); double.Code != http.StatusPaymentRequired {
		t.Fatalf("double spend: HTTP %d %s", double.Code, double.Body)
	}

	refund := `{"id":"evt_refund_live","type":"refund.created","livemode":true,"data":{"object":{
		"object":"refund","payment_intent":"pi_live_fixture","status":"succeeded","amount":325,"currency":"usd"}}}`
	if res := signedDelivery(h, refund, now, s.cfg.Payments.WebhookSecret); res.Code != http.StatusNoContent {
		t.Fatalf("refund including tax: HTTP %d %s", res.Code, res.Body)
	}
	expectOrderStatus(t, buyer, orderID, payments.Consumed)
}

func TestCheckoutSampleCapPreservesExactRetry(t *testing.T) {
	s := checkoutServer(t, payments.Fake{})
	v := newVisitor(t, s.Routes())
	v.do("GET", "/api/orders", "")
	mint := func(when time.Time) *httptest.ResponseRecorder {
		return v.do("POST", "/api/pours", fmt.Sprintf(`{"tierIndex":0,"timestampMs":%d,"telemetry":{"holdMs":1}}`, when.UnixMilli()))
	}
	first := mint(now)
	if first.Code != http.StatusCreated {
		t.Fatalf("first Sample: %d %s", first.Code, first.Body)
	}
	if retry := mint(now); retry.Code != http.StatusOK || retry.Body.String() != first.Body.String() {
		t.Fatalf("Sample retry: %d %s", retry.Code, retry.Body)
	}
	if second := mint(now.Add(time.Second)); second.Code != http.StatusConflict {
		t.Fatalf("second Sample: %d %s", second.Code, second.Body)
	}
}
