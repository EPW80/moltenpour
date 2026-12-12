package payments

import (
	"context"
	"errors"
	"time"
)

const (
	ProviderOff    = "off"
	ProviderFake   = "fake"
	ProviderStripe = "stripe"
)

var ErrDisabled = errors.New("checkout is disabled")

type Provider interface {
	Name() string
	CreateCheckout(context.Context, Order) (CheckoutSession, error)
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
