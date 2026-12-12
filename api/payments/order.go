// Package payments defines purchase orders and the providers that process them.
package payments

import (
	"context"
	"errors"
	"time"
)

const OrderIDPrefix = "mpo_"

type Status string

const (
	Pending  Status = "pending"
	Paid     Status = "paid"
	Consumed Status = "consumed"
	Expired  Status = "expired"
	Refunded Status = "refunded"
)

var (
	ErrOrderNotFound = errors.New("order not found")
	ErrOrderMismatch = errors.New("payment details do not match the order")
)

type Order struct {
	ID          string    `json:"id"`
	TierIndex   int       `json:"tierIndex"`
	AmountCents int       `json:"amountCents"`
	Currency    string    `json:"currency"`
	Status      Status    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`

	OwnerID         string          `json:"-"`
	RequestKey      string          `json:"-"`
	ProductName     string          `json:"-"`
	ReturnOrigin    string          `json:"-"`
	Provider        string          `json:"-"`
	Checkout        CheckoutSession `json:"-"`
	PaymentIntentID string          `json:"-"`
	ConsumedPourID  string          `json:"-"`
	TaxCode         string          `json:"-"`
	TaxBehavior     string          `json:"-"`
	ChargedCents    int             `json:"-"`
}

type CheckoutSession struct {
	ID        string
	URL       string
	ExpiresAt time.Time
}

type OrderPage struct {
	Orders          []Order `json:"orders"`
	NextBefore      string  `json:"nextBefore,omitempty"`
	Credits         []Order `json:"credits,omitempty"`
	SampleAvailable *bool   `json:"sampleAvailable,omitempty"`
}

// Event is a provider notification normalized to an order transition.
type Event struct {
	ID                string
	Type              string
	Provider          string
	OrderID           string
	CheckoutSessionID string
	PaymentIntentID   string
	AmountCents       int
	SubtotalCents     int
	Currency          string
	Status            Status
}

type OrderStore interface {
	// ReserveOrder returns the existing snapshot when this owner and key
	// already identify an order.
	ReserveOrder(context.Context, Order) (Order, error)
	OrderByKey(ctx context.Context, ownerID, key string) (Order, error)
	OrderByID(ctx context.Context, ownerID, orderID string) (Order, error)
	OrderByPaymentIntent(ctx context.Context, provider, intentID string) (Order, error)
	ListOrders(ctx context.Context, ownerID, before string) (OrderPage, error)
	// SaveCheckout reports whether it first recorded a usable Checkout URL.
	SaveCheckout(ctx context.Context, orderID string, checkout CheckoutSession, now time.Time) (Order, bool, error)
	// ApplyPaymentEvent records the event and updates the order atomically.
	// Duplicate deliveries return applied=false.
	ApplyPaymentEvent(context.Context, Event, time.Time) (applied bool, err error)
}
