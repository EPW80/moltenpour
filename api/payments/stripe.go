package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	stripeAPIVersion = "2026-11-18.endive"
	orderMetadataKey = "moltenpour_order_id"
)

type Stripe struct {
	key     string
	baseURL string
	client  *http.Client
}

func NewStripe(key string) (*Stripe, error) {
	prefix, remainder, ok := strings.Cut(key, "_test_")
	if !ok || remainder == "" || (prefix != "sk" && prefix != "rk" && prefix != "rkcs") {
		return nil, errors.New("Stripe requires a sandbox API key")
	}
	return &Stripe{
		key: key, baseURL: "https://api.stripe.com",
		client: &http.Client{
			Timeout: 4 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (*Stripe) Name() string { return ProviderStripe }

func (s *Stripe) CreateCheckout(ctx context.Context, o Order) (CheckoutSession, error) {
	query := url.Values{"order": {o.ID}}
	query.Set("checkout", "success")
	successURL := o.ReturnOrigin + "/?" + query.Encode()
	query.Set("checkout", "cancel")
	cancelURL := o.ReturnOrigin + "/?" + query.Encode()
	form := url.Values{
		"mode":                                          {"payment"},
		"client_reference_id":                           {o.ID},
		"success_url":                                   {successURL},
		"cancel_url":                                    {cancelURL},
		"allowed_payment_method_types[0]":               {"card"},
		"automatic_tax[enabled]":                        {"false"},
		"adaptive_pricing[enabled]":                     {"false"},
		"allow_promotion_codes":                         {"false"},
		"line_items[0][quantity]":                       {"1"},
		"line_items[0][price_data][currency]":           {o.Currency},
		"line_items[0][price_data][unit_amount]":        {strconv.Itoa(o.AmountCents)},
		"line_items[0][price_data][product_data][name]": {o.ProductName},
		"payment_intent_data[metadata][" + orderMetadataKey + "]": {o.ID},
	}
	var session struct {
		ID                string `json:"id"`
		Object            string `json:"object"`
		URL               string `json:"url"`
		ExpiresAt         int64  `json:"expires_at"`
		LiveMode          *bool  `json:"livemode"`
		ClientReferenceID string `json:"client_reference_id"`
		AmountTotal       int    `json:"amount_total"`
		Currency          string `json:"currency"`
	}
	err := s.request(ctx, http.MethodPost, "/v1/checkout/sessions", o.ID, form, &session)
	if err != nil {
		return CheckoutSession{}, err
	}
	u, err := url.Parse(session.URL)
	if err != nil || u.Scheme != "https" || u.Host != "checkout.stripe.com" || u.User != nil ||
		session.Object != "checkout.session" || !strings.HasPrefix(session.ID, "cs_test_") ||
		session.LiveMode == nil || *session.LiveMode || session.ExpiresAt <= 0 ||
		session.ClientReferenceID != o.ID || session.AmountTotal != o.AmountCents || session.Currency != o.Currency {
		return CheckoutSession{}, errors.New("Stripe returned an unexpected sandbox Checkout session")
	}
	return CheckoutSession{
		ID: session.ID, URL: session.URL, ExpiresAt: time.Unix(session.ExpiresAt, 0).UTC(),
	}, nil
}

func (s *Stripe) LookupPaymentIntent(ctx context.Context, id string) (PaymentIntent, error) {
	if !paymentIntentID.MatchString(id) {
		return PaymentIntent{}, errors.New("invalid Stripe PaymentIntent id")
	}
	var intent struct {
		ID             string            `json:"id"`
		Object         string            `json:"object"`
		Status         string            `json:"status"`
		AmountReceived int               `json:"amount_received"`
		Currency       string            `json:"currency"`
		LiveMode       *bool             `json:"livemode"`
		Metadata       map[string]string `json:"metadata"`
	}
	if err := s.request(ctx, http.MethodGet, "/v1/payment_intents/"+id, "", nil, &intent); err != nil {
		return PaymentIntent{}, err
	}
	if intent.ID != id || intent.Object != "payment_intent" || intent.LiveMode == nil || *intent.LiveMode {
		return PaymentIntent{}, errors.New("Stripe returned an unexpected sandbox PaymentIntent")
	}
	orderID := intent.Metadata[orderMetadataKey]
	if !strings.HasPrefix(orderID, OrderIDPrefix) {
		return PaymentIntent{}, nil
	}
	return PaymentIntent{
		OrderID: orderID, AmountCents: intent.AmountReceived, Currency: intent.Currency,
		Paid: intent.Status == "succeeded",
	}, nil
}

func (s *Stripe) request(ctx context.Context, method, path, idempotencyKey string, form url.Values, result any) error {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, body)
	if err != nil {
		return errors.New("could not prepare Stripe request")
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Stripe-Version", stripeAPIVersion)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("Stripe request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Stripe %s returned HTTP %d", path, resp.StatusCode)
	}
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return errors.New("could not read Stripe response")
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return errors.New("could not decode Stripe response")
	}
	return nil
}
