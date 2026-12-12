package payments

import (
	"context"
	"errors"
	"time"
)

const (
	ProviderOff        = "off"
	ProviderFake       = "fake"
	ProviderStripe     = "stripe"
	ProviderStripeLive = "stripe-live"
)

var ErrDisabled = errors.New("checkout is disabled")

type Provider interface {
	Name() string
	CreateCheckout(context.Context, Order) (CheckoutSession, error)
	LookupPaymentIntent(context.Context, string) (PaymentIntent, error)
}

// PaymentIntent is the information needed to identify a refund received before
// Checkout's completion event.
type PaymentIntent struct {
	OrderID     string
	AmountCents int
	BaseCents   int
	Currency    string
	Paid        bool
}

type Off struct{}

func (Off) Name() string { return ProviderOff }

func (Off) CreateCheckout(context.Context, Order) (CheckoutSession, error) {
	return CheckoutSession{}, ErrDisabled
}

// Fake creates reproducible test sessions without contacting a payment service.
type Fake struct{}

func (Fake) Name() string { return ProviderFake }

func (Fake) CreateCheckout(_ context.Context, o Order) (CheckoutSession, error) {
	id := "fake_cs_" + o.ID
	return CheckoutSession{
		ID: id, URL: "https://checkout.invalid/" + id,
		ExpiresAt: o.CreatedAt.Add(24 * time.Hour),
	}, nil
}

// The fake's signed completion fixtures establish the PaymentIntent association.
// An integration test can supply a provider with a preexisting intent fixture.
func (Fake) LookupPaymentIntent(context.Context, string) (PaymentIntent, error) {
	return PaymentIntent{}, nil
}

func (Off) LookupPaymentIntent(context.Context, string) (PaymentIntent, error) {
	return PaymentIntent{}, ErrDisabled
}
