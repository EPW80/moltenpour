package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"moltenpour/api/payments"
)

func (s *Server) handleStripeWebhook(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			s.writeErr(w, http.StatusRequestEntityTooLarge, "webhook payload too large")
			return
		}
		s.writeErr(w, http.StatusBadRequest, "could not read webhook payload")
		return
	}
	cfg := s.cfg.Payments
	now := s.now()
	event, err := payments.VerifyWebhook(raw, r.Header.Get("Stripe-Signature"), cfg.WebhookSecret, cfg.Provider.Name(), now)
	if err != nil {
		s.writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if event.Status == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if event.Status == payments.Refunded {
		var full bool
		event.OrderID, full, err = s.refundOrder(ctx, event)
		if err != nil {
			s.writeWebhookError(w, r, event, err)
			return
		}
		if !full {
			if event.OrderID != "" {
				s.logFor(r).Warn("partial refund ignored", "event", event.ID, "order", event.OrderID)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	applied, err := cfg.Store.ApplyPaymentEvent(ctx, event, now)
	if err != nil {
		s.writeWebhookError(w, r, event, err)
		return
	}
	s.logFor(r).Info("payment webhook acknowledged", "event", event.ID, "order", event.OrderID,
		"type", event.Type, "recorded", applied)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) refundOrder(ctx context.Context, event payments.Event) (orderID string, full bool, err error) {
	cfg := s.cfg.Payments
	order, err := cfg.Store.OrderByPaymentIntent(ctx, event.Provider, event.PaymentIntentID)
	switch {
	case err == nil:
		if order.Currency != event.Currency || event.AmountCents > order.AmountCents {
			return order.ID, false, payments.ErrOrderMismatch
		}
		return order.ID, event.AmountCents == order.AmountCents, nil
	case !errors.Is(err, payments.ErrOrderNotFound):
		return "", false, err
	}

	intent, err := cfg.Provider.LookupPaymentIntent(ctx, event.PaymentIntentID)
	if err != nil || intent.OrderID == "" {
		return "", false, err
	}
	if !intent.Paid || intent.Currency != event.Currency || event.AmountCents > intent.AmountCents {
		return intent.OrderID, false, payments.ErrOrderMismatch
	}
	return intent.OrderID, event.AmountCents == intent.AmountCents, nil
}

func (s *Server) writeWebhookError(w http.ResponseWriter, r *http.Request, event payments.Event, err error) {
	s.logFor(r).Error("applying payment webhook", "event", event.ID, "order", event.OrderID, "err", err)
	if errors.Is(err, payments.ErrOrderMismatch) {
		s.writeErr(w, http.StatusBadRequest, "event does not match the order")
		return
	}
	s.writeErr(w, http.StatusServiceUnavailable, "payment event could not be recorded")
}
