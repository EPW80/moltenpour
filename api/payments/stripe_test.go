package payments

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestStripeCreatesHostedSessionFromStoredOrder(t *testing.T) {
	stripe, err := NewStripe("rk_test_fixture")
	if err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/checkout/sessions" ||
			r.Header.Get("Idempotency-Key") != "mpo_FIXTURE" ||
			r.Header.Get("Stripe-Version") != stripeAPIVersion ||
			r.Header.Get("Authorization") != "Bearer rk_test_fixture" {
			t.Error("unexpected Stripe request")
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse Stripe form: %v", err)
		}
		want := url.Values{
			"mode":                                               {"payment"},
			"client_reference_id":                                {"mpo_FIXTURE"},
			"success_url":                                        {"https://example.com/?checkout=success&order=mpo_FIXTURE"},
			"cancel_url":                                         {"https://example.com/?checkout=cancel&order=mpo_FIXTURE"},
			"allowed_payment_method_types[0]":                    {"card"},
			"automatic_tax[enabled]":                             {"false"},
			"adaptive_pricing[enabled]":                          {"false"},
			"allow_promotion_codes":                              {"false"},
			"line_items[0][quantity]":                            {"1"},
			"line_items[0][price_data][unit_amount]":             {"1299"},
			"line_items[0][price_data][currency]":                {"usd"},
			"line_items[0][price_data][product_data][name]":      {"Draught"},
			"payment_intent_data[metadata][moltenpour_order_id]": {"mpo_FIXTURE"},
		}
		if r.PostForm.Encode() != want.Encode() {
			t.Errorf("Stripe form differs: got %v", r.PostForm)
		}
		io.WriteString(w, `{"object":"checkout.session","id":"cs_test_fixture","livemode":false,
			"url":"https://checkout.stripe.com/c/pay/cs_test_fixture","expires_at":1800000000,
			"client_reference_id":"mpo_FIXTURE","amount_total":1299,"currency":"usd"}`)
	}))
	defer gateway.Close()
	stripe.baseURL = gateway.URL

	checkout, err := stripe.CreateCheckout(t.Context(), Order{
		ID: "mpo_FIXTURE", AmountCents: 1299, Currency: "usd", ProductName: "Draught",
		ReturnOrigin: "https://example.com",
	})
	if err != nil || checkout.ID != "cs_test_fixture" || checkout.ExpiresAt.Unix() != 1800000000 {
		t.Fatalf("checkout = %+v, err = %v", checkout, err)
	}
}

func TestLiveStripeCheckoutUsesFrozenExclusiveTaxSettings(t *testing.T) {
	stripe, err := NewLiveStripe("rk_live_fixture")
	if err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		for name, want := range map[string]string{
			"automatic_tax[enabled]":                               "true",
			"managed_payments[enabled]":                            "false",
			"line_items[0][price_data][tax_behavior]":              "exclusive",
			"line_items[0][price_data][product_data][tax_code]":    "txcd_10505001",
			"payment_intent_data[metadata][moltenpour_base_cents]": "299",
			"payment_intent_data[metadata][moltenpour_order_id]":   "mpo_PRICE",
		} {
			if got := r.PostForm.Get(name); got != want {
				t.Errorf("form %s = %q, want %q", name, got, want)
			}
		}
		io.WriteString(w, `{"object":"checkout.session","id":"cs_live_fixture","livemode":true,
			"url":"https://checkout.stripe.com/c/pay/cs_live_fixture","expires_at":1800000000,
			"client_reference_id":"mpo_PRICE","amount_subtotal":299,"amount_total":325,"currency":"usd"}`)
	}))
	defer gateway.Close()
	stripe.baseURL = gateway.URL
	if _, err := stripe.CreateCheckout(t.Context(), Order{
		ID: "mpo_PRICE", Currency: "usd", AmountCents: 299, ProductName: "Measure",
		ReturnOrigin: "https://example.com", TaxCode: "txcd_10505001", TaxBehavior: "exclusive",
	}); err != nil {
		t.Fatal(err)
	}
}
