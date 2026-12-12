package payments

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var paymentIntentID = regexp.MustCompile(`^pi_[A-Za-z0-9_]{1,128}$`)

// VerifyWebhook verifies the exact request body and extracts a supported
// event in the configured Stripe mode. An empty event signals a valid delivery with no order effect.
func VerifyWebhook(raw []byte, header, secret, provider string, now time.Time) (Event, error) {
	if !validSignature(raw, header, secret, now) {
		return Event{}, errors.New("invalid webhook signature")
	}
	var envelope struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		LiveMode *bool  `json:"livemode"`
		Data     struct {
			Object json.RawMessage `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.ID == "" || envelope.Type == "" ||
		envelope.LiveMode == nil || *envelope.LiveMode != (provider == ProviderStripeLive) {
		return Event{}, errors.New("webhook event does not match the configured payment mode")
	}
	event := Event{ID: envelope.ID, Type: envelope.Type, Provider: provider}
	switch envelope.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.expired":
		return checkoutEvent(event, envelope.Data.Object)
	case "refund.created", "refund.updated":
		return refundEvent(event, envelope.Data.Object)
	default:
		return Event{}, nil
	}
}

func validSignature(raw []byte, signature, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	var timestamp string
	var signatures []string
	for _, entry := range strings.Split(signature, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(entry), "=")
		switch key {
		case "t":
			if timestamp != "" || value == "" {
				return false
			}
			timestamp = value
		case "v1":
			signatures = append(signatures, value)
		}
	}
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || unix <= 0 {
		return false
	}
	const tolerance = 5 * time.Minute
	delta := now.Sub(time.Unix(unix, 0))
	if delta > tolerance || delta < -tolerance {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(raw)
	want := mac.Sum(nil)
	for _, signature := range signatures {
		if got, err := hex.DecodeString(signature); err == nil && hmac.Equal(got, want) {
			return true
		}
	}
	return false
}

func checkoutEvent(e Event, raw json.RawMessage) (Event, error) {
	var session struct {
		Object            string `json:"object"`
		ID                string `json:"id"`
		ClientReferenceID string `json:"client_reference_id"`
		PaymentIntentID   string `json:"payment_intent"`
		Status            string `json:"status"`
		PaymentStatus     string `json:"payment_status"`
		Mode              string `json:"mode"`
		AmountTotal       int    `json:"amount_total"`
		AmountSubtotal    int    `json:"amount_subtotal"`
		Currency          string `json:"currency"`
		LiveMode          *bool  `json:"livemode"`
	}
	if err := json.Unmarshal(raw, &session); err != nil || session.Object != "checkout.session" {
		return Event{}, errors.New("invalid Checkout session event")
	}
	if !strings.HasPrefix(session.ClientReferenceID, OrderIDPrefix) {
		return Event{}, nil
	}
	live := e.Provider == ProviderStripeLive
	if session.ID == "" || (e.Provider != ProviderFake && !strings.HasPrefix(session.ID, stripeSessionPrefix(live))) ||
		session.LiveMode == nil || *session.LiveMode != live || session.Mode != "payment" ||
		session.AmountTotal <= 0 || session.Currency == "" {
		return Event{}, errors.New("invalid Checkout session")
	}

	e.OrderID = session.ClientReferenceID
	e.CheckoutSessionID = session.ID
	e.AmountCents = session.AmountTotal
	e.SubtotalCents = session.AmountSubtotal
	e.Currency = session.Currency
	if e.Type == "checkout.session.expired" && session.Status == "expired" && session.PaymentStatus == "unpaid" {
		e.Status = Expired
		return e, nil
	}
	if (e.Type == "checkout.session.completed" || e.Type == "checkout.session.async_payment_succeeded") && session.Status == "complete" {
		if session.PaymentStatus != "paid" {
			return Event{}, nil
		}
		if paymentIntentID.MatchString(session.PaymentIntentID) {
			e.PaymentIntentID = session.PaymentIntentID
			e.Status = Paid
			return e, nil
		}
	}
	return Event{}, errors.New("Checkout session status does not match the event")
}

func refundEvent(e Event, raw json.RawMessage) (Event, error) {
	var refund struct {
		Object          string `json:"object"`
		PaymentIntentID string `json:"payment_intent"`
		Status          string `json:"status"`
		Amount          int    `json:"amount"`
		Currency        string `json:"currency"`
	}
	if err := json.Unmarshal(raw, &refund); err != nil || refund.Object != "refund" {
		return Event{}, errors.New("invalid refund event")
	}
	if refund.Status != "succeeded" || refund.PaymentIntentID == "" {
		return Event{}, nil
	}
	if !paymentIntentID.MatchString(refund.PaymentIntentID) || refund.Amount <= 0 || refund.Currency == "" {
		return Event{}, errors.New("invalid successful refund")
	}
	e.PaymentIntentID = refund.PaymentIntentID
	e.AmountCents = refund.Amount
	e.Currency = refund.Currency
	e.Status = Refunded
	return e, nil
}
