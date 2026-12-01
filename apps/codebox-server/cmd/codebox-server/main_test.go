package main

import (
	"io"
	"log/slog"
	"net/netip"
	"testing"
)

func TestConfigFromEnvTrustedProxySettings(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("defaults to zero hops and empty CIDRs", func(t *testing.T) {
		t.Setenv("GATEWAY_PUBLIC_URL", "https://gateway.test")
		t.Setenv("TRUSTED_PROXY_HOPS", "")
		t.Setenv("TRUSTED_PROXY_CIDRS", "")

		cfg, err := configFromEnv(logger)
		if err != nil {
			t.Fatalf("configFromEnv: %v", err)
		}
		if cfg.TrustedProxyHops != 0 {
			t.Fatalf("TrustedProxyHops = %d, want 0", cfg.TrustedProxyHops)
		}
		if len(cfg.TrustedProxyCIDRs) != 0 {
			t.Fatalf("TrustedProxyCIDRs = %v, want empty", cfg.TrustedProxyCIDRs)
		}
	})

	t.Run("parses valid hops, CIDRs and bare IPs", func(t *testing.T) {
		t.Setenv("GATEWAY_PUBLIC_URL", "https://gateway.test")
		t.Setenv("TRUSTED_PROXY_HOPS", "1")
		t.Setenv("TRUSTED_PROXY_CIDRS", "10.0.0.0/8, 127.0.0.1, ::ffff:192.0.2.0/120")

		cfg, err := configFromEnv(logger)
		if err != nil {
			t.Fatalf("configFromEnv: %v", err)
		}
		if cfg.TrustedProxyHops != 1 {
			t.Fatalf("TrustedProxyHops = %d, want 1", cfg.TrustedProxyHops)
		}
		want := []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("127.0.0.1/32"),
			netip.MustParsePrefix("192.0.2.0/24"),
		}
		if len(cfg.TrustedProxyCIDRs) != len(want) {
			t.Fatalf("TrustedProxyCIDRs = %v, want %v", cfg.TrustedProxyCIDRs, want)
		}
		for i := range want {
			if cfg.TrustedProxyCIDRs[i] != want[i] {
				t.Fatalf("TrustedProxyCIDRs[%d] = %v, want %v", i, cfg.TrustedProxyCIDRs[i], want[i])
			}
		}
	})

	t.Run("rejects negative or non-numeric hops", func(t *testing.T) {
		for _, raw := range []string{"-1", "abc"} {
			t.Setenv("GATEWAY_PUBLIC_URL", "https://gateway.test")
			t.Setenv("TRUSTED_PROXY_HOPS", raw)
			t.Setenv("TRUSTED_PROXY_CIDRS", "")
			if _, err := configFromEnv(logger); err == nil {
				t.Fatalf("TRUSTED_PROXY_HOPS=%q was accepted", raw)
			}
		}
	})

	t.Run("rejects invalid CIDRs", func(t *testing.T) {
		t.Setenv("GATEWAY_PUBLIC_URL", "https://gateway.test")
		t.Setenv("TRUSTED_PROXY_HOPS", "1")
		t.Setenv("TRUSTED_PROXY_CIDRS", "10.0.0.0/8, not-a-cidr")
		if _, err := configFromEnv(logger); err == nil {
			t.Fatal("invalid TRUSTED_PROXY_CIDRS was accepted")
		}
	})
}
