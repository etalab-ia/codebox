package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/etalab-ia/codebox/packages/secrets"
)

func TestClientIPWithProxyIgnoresSpoofedLeftPrefix(t *testing.T) {
	t.Parallel()

	trustedLAN := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

	cases := []struct {
		name       string
		remoteAddr string
		xffHeaders []string
		hops       int
		cidrs      []netip.Prefix
		want       string
	}{
		{
			name:       "hops zero ignores spoofed XFF",
			remoteAddr: "198.51.100.7:43210",
			xffHeaders: []string{"1.2.3.4, 5.6.7.8"},
			hops:       0,
			want:       "198.51.100.7",
		},
		{
			name:       "hops one picks right-most entry not spoofed prefix",
			remoteAddr: "10.0.0.5:1234",
			xffHeaders: []string{"1.1.1.1, 2.2.2.2, 203.0.113.9"},
			hops:       1,
			want:       "203.0.113.9",
		},
		{
			name:       "multiple XFF headers evaluated right-to-left",
			remoteAddr: "10.0.0.5:1234",
			xffHeaders: []string{"1.1.1.1", "2.2.2.2, 203.0.113.42"},
			hops:       1,
			want:       "203.0.113.42",
		},
		{
			name:       "hops two picks second from right",
			remoteAddr: "10.0.0.5:1234",
			xffHeaders: []string{"1.1.1.1, 203.0.113.10, 10.1.2.3"},
			hops:       2,
			want:       "203.0.113.10",
		},
		{
			name:       "untrusted peer CIDR ignores XFF",
			remoteAddr: "198.51.100.8:5555",
			xffHeaders: []string{"203.0.113.9"},
			hops:       1,
			cidrs:      trustedLAN,
			want:       "198.51.100.8",
		},
		{
			name:       "trusted peer CIDR accepts right-most XFF",
			remoteAddr: "10.42.0.1:5555",
			xffHeaders: []string{"9.9.9.9, 203.0.113.11"},
			hops:       1,
			cidrs:      trustedLAN,
			want:       "203.0.113.11",
		},
		{
			name:       "malformed candidate falls back to RemoteAddr",
			remoteAddr: "10.0.0.5:1234",
			xffHeaders: []string{"203.0.113.1, not-an-ip"},
			hops:       1,
			want:       "10.0.0.5",
		},
		{
			name:       "short chain falls back to RemoteAddr",
			remoteAddr: "10.0.0.5:1234",
			xffHeaders: []string{"203.0.113.1"},
			hops:       2,
			want:       "10.0.0.5",
		},
		{
			name:       "ipv4-mapped ipv6 unmaps cleanly",
			remoteAddr: "[::ffff:10.0.0.5]:1234",
			xffHeaders: []string{"::ffff:203.0.113.5"},
			hops:       1,
			cidrs:      trustedLAN,
			want:       "203.0.113.5",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, h := range tc.xffHeaders {
				req.Header.Add("X-Forwarded-For", h)
			}
			got := ClientIPWithProxy(req, tc.hops, tc.cidrs)
			if got != tc.want {
				t.Fatalf("ClientIPWithProxy() = %q, want %q", got, tc.want)
			}
		})
	}

	// Default ClientIP never trusts X-Forwarded-For.
	req := httptest.NewRequest(http.MethodGet, "/auth/login", nil)
	req.RemoteAddr = "198.51.100.99:9000"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := ClientIP(req); got != "198.51.100.99" {
		t.Fatalf("ClientIP() = %q, want %q", got, "198.51.100.99")
	}
}

func TestNewServerRejectsSharedRateLimiterAndNegativeHops(t *testing.T) {
	t.Parallel()
	tokens, err := NewTokenIssuer(testSeed, "https://gateway.test", time.Hour, time.Now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	shared := NewRateLimiter(10, time.Minute, 16, time.Now)
	if _, err := NewServer(
		Config{PublicURL: "https://gateway.test"},
		&fakeProvider{}, newMemoryStore(), tokens,
		NewAttemptStore(time.Minute, 16, time.Now),
		shared, shared, time.Now,
	); err == nil {
		t.Fatal("NewServer accepted identical authLimiter and apiLimiter")
	}

	if _, err := NewServer(
		Config{PublicURL: "https://gateway.test", TrustedProxyHops: -1},
		&fakeProvider{}, newMemoryStore(), tokens,
		NewAttemptStore(time.Minute, 16, time.Now),
		NewRateLimiter(10, time.Minute, 16, time.Now),
		NewRateLimiter(10, time.Minute, 16, time.Now),
		time.Now,
	); err == nil {
		t.Fatal("NewServer accepted negative TrustedProxyHops")
	}
}

func TestAuthFloodAndSpoofedXFFCannotDoSAuthenticatedEndpoints(t *testing.T) {
	t.Parallel()

	owner := TokenClaims{Subject: "sub-owner", Email: "owner@beta.gouv.fr", ACR: "eidas2"}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	tokens, err := NewTokenIssuer(testSeed, "https://gateway.test", time.Hour, time.Now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	authLimiter := NewRateLimiter(2, time.Minute, 8, time.Now)
	apiLimiter := NewRateLimiter(10, time.Minute, 8, time.Now)
	server, err := NewServer(
		Config{
			PublicURL:        "https://gateway.test",
			TicketLifetime:   time.Minute,
			TrustedProxyHops: 1,
			AuditLogger:      logger,
		},
		&fakeProvider{identity: Identity{Subject: owner.Subject, Email: owner.Email, ACR: owner.ACR}},
		newMemoryStore(),
		tokens,
		NewAttemptStore(time.Minute, 256, time.Now),
		authLimiter,
		apiLimiter,
		time.Now,
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := server.Handler()

	// 1. Spoofing left-most X-Forwarded-For from the same real client IP must NOT
	// bypass /auth/login throttling (limit = 2).
	for i := range 3 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
		req.RemoteAddr = "10.0.0.1:40000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, 203.0.113.50", i+1))
		handler.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusFound {
			t.Fatalf("request %d: status = %d, want 302", i+1, rec.Code)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("spoofed XFF bypassed rate limit: status = %d, want 429", rec.Code)
		}
	}

	// Verify audit logs recorded the right-most proxy hop (203.0.113.50), not spoofed 198.51.100.x.
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("unmarshal audit log %q: %v", line, err)
		}
		if ip, _ := entry["ip"].(string); ip != "203.0.113.50" {
			t.Fatalf("audit ip = %q, want %q", ip, "203.0.113.50")
		}
	}

	// 2. Flood /auth/login with far more distinct real IPs than authLimiter.maxKeys (8).
	for i := range 40 {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
		req.RemoteAddr = "10.0.0.1:40000"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", 100+i))
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("distinct unauthenticated IP %d was globally locked out: status = %d, want 302", i, rec.Code)
		}
	}
	authLimiter.mu.Lock()
	authBuckets := len(authLimiter.buckets)
	authLimiter.mu.Unlock()
	if authBuckets > 8 {
		t.Fatalf("authLimiter grew past maxKeys: %d > 8", authBuckets)
	}

	// 3. The already-throttled IP (203.0.113.50) must still be throttled (ban not evicted by 1-shot churn).
	recBanned := httptest.NewRecorder()
	reqBanned := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
	reqBanned.RemoteAddr = "10.0.0.1:40000"
	reqBanned.Header.Set("X-Forwarded-For", "203.0.113.50")
	handler.ServeHTTP(recBanned, reqBanned)
	if recBanned.Code != http.StatusTooManyRequests {
		t.Fatalf("active ban was evicted by one-shot churn: status = %d, want 429", recBanned.Code)
	}

	// 4. Legitimate authenticated /v1/projects and /v1/projects/{id}/resolve calls must succeed.
	sessionToken, _, err := tokens.IssueSession(owner)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	createRec := httptest.NewRecorder()
	createReq := newJSONRequest(http.MethodPost, "/v1/projects", secrets.CreateProjectRequest{})
	createReq.Header.Set("Authorization", "Bearer "+sessionToken)
	handler.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("authenticated POST /v1/projects affected by auth flood: status = %d, body = %s", createRec.Code, createRec.Body.String())
	}
	var created secrets.CreateProjectResponse
	decodeJSON(t, createRec, &created)

	resolveRec := httptest.NewRecorder()
	resolveReq := newJSONRequest(http.MethodPost, "/v1/projects/"+created.ProjectID+"/resolve", secrets.ResolveRequest{Scope: "dev"})
	resolveReq.Header.Set("Authorization", "Bearer "+sessionToken)
	handler.ServeHTTP(resolveRec, resolveReq)
	if resolveRec.Code != http.StatusOK {
		t.Fatalf("authenticated POST /v1/projects/{id}/resolve affected by auth flood: status = %d, body = %s", resolveRec.Code, resolveRec.Body.String())
	}
}

func TestIPv6RateLimitingBucketsBy48Prefix(t *testing.T) {
	t.Parallel()

	tokens, err := NewTokenIssuer(testSeed, "https://gateway.test", time.Hour, time.Now)
	if err != nil {
		t.Fatalf("NewTokenIssuer: %v", err)
	}
	server, err := NewServer(
		Config{
			PublicURL:        "https://gateway.test",
			TicketLifetime:   time.Minute,
			TrustedProxyHops: 1,
			AuditLogger:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
		},
		&fakeProvider{}, newMemoryStore(), tokens,
		NewAttemptStore(time.Minute, 64, time.Now),
		NewRateLimiter(2, time.Minute, 16, time.Now),
		NewRateLimiter(10, time.Minute, 16, time.Now),
		time.Now,
	)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	handler := server.Handler()

	// Three distinct IPv6 addresses inside the same /48 share one rate-limit bucket.
	samePrefix := []string{"2001:db8:abcd:1::1", "2001:db8:abcd:2::2", "2001:db8:abcd:ffff::99"}
	for i, ip := range samePrefix {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
		req.RemoteAddr = "10.0.0.1:40000"
		req.Header.Set("X-Forwarded-For", ip)
		handler.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusFound {
			t.Fatalf("ipv6 request %d (%s): status = %d, want 302", i+1, ip, rec.Code)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("ipv6 /48 rotation bypassed rate limit: status = %d, want 429", rec.Code)
		}
	}

	// A different /48 allocation is independent and still succeeds.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/auth/login?mode=terminal", nil)
	req.RemoteAddr = "10.0.0.1:40000"
	req.Header.Set("X-Forwarded-For", "2001:db8:beef:1::1")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("distinct ipv6 /48 denied: status = %d, want 302", rec.Code)
	}
}

func TestRateLimiterFailClosedWhenAllSlotsActivelyThrottled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	limiter := NewRateLimiter(2, time.Minute, 3, clock)

	// Fill all 3 slots to their limit so every slot holds an active ban.
	for i := range 3 {
		k := fmt.Sprintf("banned-%d", i)
		if ok, _ := limiter.Allow(k); !ok {
			t.Fatalf("first call for %s denied", k)
		}
		if ok, _ := limiter.Allow(k); !ok {
			t.Fatalf("second call for %s denied", k)
		}
	}
	if ok, retry := limiter.Allow("new-caller"); ok || retry <= 0 {
		t.Fatalf("expected fail-closed when all slots are throttled: ok=%v retry=%v", ok, retry)
	}
	if len(limiter.buckets) != 3 {
		t.Fatalf("buckets grew past maxKeys: %d", len(limiter.buckets))
	}

	// After the window expires, expired entries sweep and new keys succeed.
	now = now.Add(61 * time.Second)
	if ok, _ := limiter.Allow("new-caller"); !ok {
		t.Fatal("expected recovery after window expiry")
	}
}

func TestRateLimiterConcurrentChurnRespectsMaxKeys(t *testing.T) {
	t.Parallel()

	limiter := NewRateLimiter(5, time.Minute, 32, time.Now)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				limiter.Allow(fmt.Sprintf("g%d-k%d", id, i))
			}
		}(g)
	}
	wg.Wait()

	limiter.mu.Lock()
	got := len(limiter.buckets)
	limiter.mu.Unlock()
	if got > 32 {
		t.Fatalf("bucket count = %d, exceeds maxKeys 32", got)
	}
}
