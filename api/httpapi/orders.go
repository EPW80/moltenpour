package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"moltenpour/api/payments"
	"moltenpour/api/pour"
)

type CheckoutConfig struct {
	Store         pour.PurchaseStore
	Provider      payments.Provider
	MaxTierIndex  int
	PublicOrigin  string
	WebhookSecret string
	TaxCode       string
	TaxBehavior   string
}

type checkoutResponse struct {
	Order       payments.Order `json:"order"`
	CheckoutURL string         `json:"checkoutUrl,omitempty"`
}

var orderRequestKey = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.cfg.Payments
	if origin := r.Header.Get("Origin"); origin != "" && origin != cfg.PublicOrigin {
		s.writeErrCode(w, http.StatusForbidden, "invalid_origin", "checkout requests must come from this site")
		return
	}
	ownerID := s.sessions.ExistingOwnerID(r)
	if ownerID == "" {
		s.writeErrCode(w, http.StatusPreconditionRequired, "owner_session_required", "establish an owner session with GET /api/orders first")
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		s.writeErr(w, http.StatusUnsupportedMediaType, "checkout requires application/json")
		return
	}
	key := strings.ToLower(r.Header.Get("Idempotency-Key"))
	if !orderRequestKey.MatchString(key) {
		s.writeErr(w, http.StatusBadRequest, "Idempotency-Key must be a random version 4 UUID")
		return
	}
	var request struct {
		TierIndex int `json:"tierIndex"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&request); err != nil || dec.Decode(new(any)) != io.EOF {
		s.writeErr(w, http.StatusBadRequest, "expected a single JSON object with tierIndex")
		return
	}
	name, amountCents, validTier := pour.TierPrice(request.TierIndex)
	if !validTier || amountCents == 0 {
		s.writeErrCode(w, http.StatusUnprocessableEntity, "tier_unavailable", "that tier is unavailable for checkout")
		return
	}
	now := s.now()
	if ok, wait := s.orderLimit.allow(s.sessions.ClientIP(r), now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		s.writeErrCode(w, http.StatusTooManyRequests, "checkout_rate_limited", "try checkout again shortly")
		return
	}

	ctx := r.Context()
	order, err := cfg.Store.OrderByKey(ctx, ownerID, key)
	if errors.Is(err, payments.ErrOrderNotFound) {
		if request.TierIndex > cfg.MaxTierIndex {
			s.writeErrCode(w, http.StatusUnprocessableEntity, "tier_unavailable", "that tier is unavailable for checkout")
			return
		}
		order, err = cfg.Store.ReserveOrder(ctx, payments.Order{
			ID: payments.OrderIDPrefix + rand.Text(), OwnerID: ownerID, RequestKey: key,
			TierIndex: request.TierIndex, AmountCents: amountCents, Currency: "usd",
			ProductName: name, ReturnOrigin: cfg.PublicOrigin, Provider: cfg.Provider.Name(),
			CreatedAt: now, TaxCode: cfg.TaxCode, TaxBehavior: cfg.TaxBehavior,
		})
	}
	if err != nil {
		s.orderUnavailable(w, r, "", err)
		return
	}
	if order.TierIndex != request.TierIndex || order.Provider != cfg.Provider.Name() {
		s.writeErrCode(w, http.StatusConflict, "checkout_key_conflict", "that checkout key already belongs to another purchase")
		return
	}
	if order.Status != payments.Pending || order.Checkout.URL != "" {
		s.writeCheckout(w, order, false)
		return
	}
	if order.TierIndex > cfg.MaxTierIndex {
		s.writeErrCode(w, http.StatusUnprocessableEntity, "tier_unavailable", "that tier is unavailable for checkout")
		return
	}
	// Stripe may recycle an idempotency key after 24 hours. A shorter
	// recovery window keeps delayed requests from opening another session.
	if !now.Before(order.CreatedAt.Add(time.Hour)) {
		s.writeErrCode(w, http.StatusConflict, "checkout_retry_expired", "this checkout attempt has lapsed")
		return
	}

	checkout, err := cfg.Provider.CreateCheckout(ctx, order)
	if err != nil {
		// Another request may have finished while Stripe was returning an
		// in-flight idempotency conflict to this one.
		saved, readErr := cfg.Store.OrderByID(ctx, ownerID, order.ID)
		if readErr == nil && (saved.Checkout.URL != "" || saved.Status != payments.Pending) {
			s.writeCheckout(w, saved, false)
			return
		}
		s.orderUnavailable(w, r, order.ID, err)
		return
	}
	saved, created, err := cfg.Store.SaveCheckout(ctx, order.ID, checkout, s.now())
	if err != nil {
		s.orderUnavailable(w, r, order.ID, err)
		return
	}
	s.writeCheckout(w, saved, created)
}

func (s *Server) writeCheckout(w http.ResponseWriter, order payments.Order, created bool) {
	response := checkoutResponse{Order: order}
	if order.Status == payments.Pending && s.now().Before(order.Checkout.ExpiresAt) {
		response.CheckoutURL = order.Checkout.URL
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	s.writeJSON(w, code, response)
}

func (s *Server) orderUnavailable(w http.ResponseWriter, r *http.Request, orderID string, err error) {
	s.logFor(r).Error("creating checkout", "order", orderID, "err", err)
	s.writeErrCode(w, http.StatusServiceUnavailable, "checkout_unavailable", "checkout is temporarily unavailable; retry using the same key")
}

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ownerID, err := s.sessions.OwnerID(w, r)
	if err != nil {
		s.writeErr(w, http.StatusInternalServerError, "could not establish a session")
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" && !plainID(before) {
		s.writeErr(w, http.StatusBadRequest, "invalid order cursor")
		return
	}
	page, err := s.cfg.Payments.Store.ListOrders(r.Context(), ownerID, before)
	if errors.Is(err, payments.ErrOrderNotFound) {
		s.writeErr(w, http.StatusNotFound, "no such order cursor")
		return
	}
	if err != nil {
		s.logFor(r).Error("listing orders", "err", err)
		s.writeErr(w, http.StatusInternalServerError, "could not read orders")
		return
	}
	if before == "" {
		credits, sampleAvailable, err := s.cfg.Payments.Store.CheckoutBalance(r.Context(), ownerID, s.cfg.Payments.Provider.Name())
		if err != nil {
			s.logFor(r).Error("reading checkout balance", "err", err)
			s.writeErr(w, http.StatusInternalServerError, "could not read checkout balance")
			return
		}
		page.Credits, page.SampleAvailable = credits, &sampleAvailable
	}
	s.writeJSON(w, http.StatusOK, page)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ownerID := s.sessions.ExistingOwnerID(r)
	id := r.PathValue("id")
	if ownerID == "" || !plainID(id) {
		s.writeErr(w, http.StatusNotFound, "no such order")
		return
	}
	order, err := s.cfg.Payments.Store.OrderByID(r.Context(), ownerID, id)
	if errors.Is(err, payments.ErrOrderNotFound) {
		s.writeErr(w, http.StatusNotFound, "no such order")
		return
	}
	if err != nil {
		s.logFor(r).Error("reading order", "order", id, "err", err)
		s.writeErr(w, http.StatusInternalServerError, "could not read order")
		return
	}
	s.writeJSON(w, http.StatusOK, order)
}
