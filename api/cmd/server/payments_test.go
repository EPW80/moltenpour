package main

import (
	"testing"

	"moltenpour/api/payments"
)

func TestCheckoutConfigSeparatesSandboxFromMinting(t *testing.T) {
	env := map[string]string{}
	getenv := func(key string) string { return env[key] }
	if cfg, err := checkoutConfig(getenv, 0); cfg != nil || err != nil {
		t.Fatalf("default: cfg=%+v err=%v", cfg, err)
	}
	env["MOLTENPOUR_CHECKOUT_MAX_TIER"] = "2"
	if _, err := checkoutConfig(getenv, 0); err == nil {
		t.Fatal("enabled checkout with provider off")
	}
	env["MOLTENPOUR_PAYMENTS_PROVIDER"] = "stripe"
	env["STRIPE_SECRET_KEY"] = "sk_test_fixture"
	env["MOLTENPOUR_SECRET"] = "private-fixture"
	env["MOLTENPOUR_PUBLIC_ORIGIN"] = "http://localhost:8787/"
	if _, err := checkoutConfig(getenv, 0); err == nil {
		t.Fatal("accepted checkout without a signing secret")
	}
	env["STRIPE_WEBHOOK_SECRET"] = "whsec_fixture"
	if cfg, err := checkoutConfig(getenv, 0); err != nil || cfg.Provider.Name() != payments.ProviderStripe ||
		cfg.MaxTierIndex != 2 || cfg.PublicOrigin != "http://localhost:8787" {
		t.Fatalf("sandbox: cfg=%+v err=%v", cfg, err)
	}
	if _, err := checkoutConfig(getenv, 2); err == nil {
		t.Fatal("accepted paid minting alongside checkout")
	}
	env["STRIPE_SECRET_KEY"] = "sk_live_fixture"
	if _, err := checkoutConfig(getenv, 0); err == nil {
		t.Fatal("accepted live Stripe key")
	}
	env["STRIPE_SECRET_KEY"] = "sk_test_fixture"
	env["MOLTENPOUR_ENV"] = "production"
	for _, provider := range []string{"fake", "stripe"} {
		env["MOLTENPOUR_PAYMENTS_PROVIDER"] = provider
		if _, err := checkoutConfig(getenv, 0); err == nil {
			t.Fatalf("accepted %s in production", provider)
		}
	}
	env["STRIPE_SECRET_KEY"] = "rk_live_fixture"
	env["MOLTENPOUR_PUBLIC_ORIGIN"] = "https://moltenpour.example"
	if _, err := checkoutConfig(getenv, 0); err == nil {
		t.Fatal("opened live sales without a configured tax classification")
	}
	env["STRIPE_TAX_CODE"] = "txcd_10505001"
	env["STRIPE_TAX_BEHAVIOR"] = "exclusive"
	cfg, err := checkoutConfig(getenv, 0)
	if err != nil || cfg.Provider.Name() != payments.ProviderStripeLive ||
		cfg.MaxTierIndex != 2 || cfg.TaxBehavior != "exclusive" {
		t.Fatalf("live checkout: cfg=%+v err=%v", cfg, err)
	}
}
