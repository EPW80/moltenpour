package main

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"

	"moltenpour/api/httpapi"
	"moltenpour/api/payments"
	"moltenpour/api/pour"
)

func checkoutConfig(getenv func(string) string, mintCeiling int) (*httpapi.CheckoutConfig, error) {
	mode := getenv("MOLTENPOUR_PAYMENTS_PROVIDER")
	if mode == "" {
		mode = payments.ProviderOff
	}
	maxTier := 0
	if raw := getenv("MOLTENPOUR_CHECKOUT_MAX_TIER"); raw != "" {
		var err error
		maxTier, err = strconv.Atoi(raw)
		if err != nil || maxTier < 0 || maxTier > pour.MaxTierIndex {
			return nil, errors.New("MOLTENPOUR_CHECKOUT_MAX_TIER is outside the tier schedule")
		}
	}
	if mode != payments.ProviderOff && getenv("MOLTENPOUR_ENV") == "production" {
		return nil, errors.New("production checkout must stay off until minting supports receipts")
	}
	var provider payments.Provider
	switch mode {
	case payments.ProviderOff:
		provider = payments.Off{}
	case payments.ProviderFake:
		provider = payments.Fake{}
	case payments.ProviderStripe:
		var err error
		provider, err = payments.NewStripe(getenv("STRIPE_SECRET_KEY"))
		if err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("MOLTENPOUR_PAYMENTS_PROVIDER must be off, fake, or stripe")
	}
	if provider.Name() == payments.ProviderOff {
		if maxTier > 0 {
			return nil, errors.New("checkout tiers require a payment provider")
		}
		return nil, nil
	}
	if mintCeiling > 0 {
		return nil, errors.New("checkout requires MOLTENPOUR_MAX_TIER=0 until minting supports receipts")
	}
	if !privateOwnerSecret(getenv("MOLTENPOUR_SECRET")) {
		return nil, errors.New("checkout requires a private MOLTENPOUR_SECRET")
	}
	origin, err := checkoutOrigin(getenv("MOLTENPOUR_PUBLIC_ORIGIN"))
	if err != nil {
		return nil, err
	}
	webhookSecret := getenv("STRIPE_WEBHOOK_SECRET")
	if !strings.HasPrefix(webhookSecret, "whsec_") || len(webhookSecret) == len("whsec_") {
		return nil, errors.New("checkout requires STRIPE_WEBHOOK_SECRET")
	}
	return &httpapi.CheckoutConfig{
		Provider: provider, MaxTierIndex: maxTier, PublicOrigin: origin, WebhookSecret: webhookSecret,
	}, nil
}

func checkoutOrigin(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || strings.Contains(value, "#") || (u.Path != "" && u.EscapedPath() != "/") {
		return "", errors.New("MOLTENPOUR_PUBLIC_ORIGIN must be a site origin")
	}
	host := strings.ToLower(u.Hostname())
	loopback := host == "localhost" || net.ParseIP(host).IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		return "", errors.New("MOLTENPOUR_PUBLIC_ORIGIN requires HTTPS outside localhost")
	}
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}
