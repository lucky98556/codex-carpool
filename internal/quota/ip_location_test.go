package quota

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Keep every provider response local: these tests neither consume free quotas
// nor send log IPs to the real services.
func testIPLocationResolver(t *testing.T, primary, backup http.HandlerFunc) *ipLocationResolver {
	t.Helper()
	resolver := newIPLocationResolver()
	if resolver.endpoints != [2]string{"https://ipwho.is/", "https://api.ipquery.io/"} {
		t.Fatalf("default lookup endpoints = %v", resolver.endpoints)
	}
	for index, handler := range []http.HandlerFunc{primary, backup} {
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		resolver.endpoints[index] = server.URL + "/"
	}
	return resolver
}

func ipQueryTestResponse(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, `{"ip":%q,"location":{"country":"Backup country","state":"Backup region","city":"Backup city"},"isp":{"isp":"Backup ISP"}}`, strings.TrimPrefix(r.URL.Path, "/"))
}

func TestIPLocationLookupSharesLanguageCacheAcrossPagesAndExpires(t *testing.T) {
	var requests atomic.Int32
	resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		language := r.URL.Query().Get("lang")
		if r.Method != http.MethodGet || (language != "en" && language != "zh-CN") ||
			len(r.URL.Query()) != 1 || r.Header.Get("Accept") != "application/json" {
			t.Error("primary lookup must request JSON with only the supported display language")
		}
		country := "United States"
		if language == "zh-CN" {
			country = "美国"
		}
		fmt.Fprintf(w, `{"ip":%q,"success":true,"country":%q,"region":"California","city":"Mountain View","connection":{"isp":"Google"}}`, strings.TrimPrefix(r.URL.Path, "/"), country)
	}, func(w http.ResponseWriter, r *http.Request) {
		t.Error("a successful primary lookup must not call the backup")
	})
	engine := &Engine{ipLocations: resolver}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			result, err := engine.IPLocations([]string{"8.8.8.8", "::ffff:8.8.8.8", "2001:4860:4860::8888"}, "zh")
			location := result["8.8.8.8"]
			if err != nil || len(result) != 2 || location.Source != "ipwhois" || location.Country != "美国" ||
				location.Region != "California" || location.City != "Mountain View" || location.ISP != "Google" ||
				result["2001:4860:4860::8888"].Status != "resolved" {
				t.Errorf("location lookup = %+v, err=%v", result, err)
			}
		})
	}
	group.Wait()
	if requests.Load() != 2 {
		t.Fatalf("concurrent duplicate IPs made %d requests, want 2", requests.Load())
	}
	english, err := engine.IPLocations([]string{"8.8.8.8"}, "en-US")
	if err != nil || english["8.8.8.8"].Country != "United States" || requests.Load() != 3 {
		t.Fatalf("language-specific lookup = %+v, err=%v, requests=%d", english, err, requests.Load())
	}
	if location := resolver.lookup(context.Background(), "8.8.8.8", "zh-CN"); location.Country != "美国" || requests.Load() != 3 {
		t.Fatalf("Chinese cache was replaced by English: %+v, requests=%d", location, requests.Load())
	}
	resolver.now = func() time.Time { return time.Now().UTC().Add(6 * 24 * time.Hour) }
	if location := resolver.lookup(context.Background(), "8.8.8.8", "zh"); location.Status != "resolved" || requests.Load() != 3 {
		t.Fatalf("7-day primary cache was lost: %+v, requests=%d", location, requests.Load())
	}
	resolver.now = func() time.Time { return time.Now().UTC().Add(8 * 24 * time.Hour) }
	if location := resolver.lookup(context.Background(), "8.8.8.8", "zh"); location.Status != "resolved" || requests.Load() != 4 {
		t.Fatalf("expired lookup = %+v, requests=%d", location, requests.Load())
	}
}

func TestIPLocationPrimaryFailuresFallBackAndUseShortCache(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"bad_json", "<html>unavailable</html>", 200},
		{"error_payload", `{"success":false,"message":"Invalid IP address"}`, 200},
		{"false_success_with_fields", `{"ip":"8.8.8.8","success":false,"country":"Wrong"}`, 200},
		{"empty_location", `{"ip":"8.8.8.8","success":true}`, 200},
		{"wrong_ip", `{"ip":"1.1.1.1","success":true,"country":"Wrong"}`, 200},
		{"missing_ip", `{"success":true,"country":"Wrong"}`, 200},
		{"upstream_error", "", 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			var primaryCalls, backupCalls atomic.Int32
			resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
				primaryCalls.Add(1)
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}, func(w http.ResponseWriter, r *http.Request) {
				backupCalls.Add(1)
				if r.URL.RawQuery != "" || r.Header.Get("Accept") != "application/json" {
					t.Error("IPQuery must not receive unsupported language or primary query fields")
				}
				ipQueryTestResponse(w, r)
			})
			now := time.Now().UTC()
			resolver.now = func() time.Time { return now }
			first := resolver.lookup(context.Background(), "8.8.8.8", "zh")
			second := resolver.lookup(context.Background(), "8.8.8.8", "zh")
			if first.Status != "resolved" || first.Source != "ipquery" || first.Country != "Backup country" ||
				second != first || primaryCalls.Load() != 1 || backupCalls.Load() != 1 || !first.ExpiresAt.Equal(now.Add(10*time.Minute)) {
				t.Fatalf("fallback lookup = %+v, %+v, calls=%d/%d", first, second, primaryCalls.Load(), backupCalls.Load())
			}
			now = now.Add(11 * time.Minute)
			resolver.lookup(context.Background(), "8.8.8.8", "zh")
			if primaryCalls.Load() != 2 || backupCalls.Load() != 2 {
				t.Fatalf("fallback cache delayed primary recovery: calls=%d/%d", primaryCalls.Load(), backupCalls.Load())
			}
		})
	}
}

func TestIPLocationBackupFailuresAreCachedWithoutInvalidatingLogs(t *testing.T) {
	for _, body := range []string{"<html>unavailable</html>", `{"error":"Invalid IP address"}`,
		`{"ip":"8.8.8.8","location":{},"isp":{}}`, `{"ip":"1.1.1.1","location":{"country":"Wrong"}}`,
		`{"location":{"country":"Wrong"}}`} {
		t.Run(body, func(t *testing.T) {
			var primaryCalls, backupCalls atomic.Int32
			resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
				primaryCalls.Add(1)
				w.WriteHeader(503)
			}, func(w http.ResponseWriter, r *http.Request) {
				backupCalls.Add(1)
				fmt.Fprint(w, body)
			})
			engine := &Engine{ipLocations: resolver}
			for range 2 {
				result, err := engine.IPLocations([]string{"8.8.8.8"}, "en")
				if err != nil || result["8.8.8.8"].Status != "unavailable" {
					t.Fatalf("failed enrichment must still return usable log IPs: %+v, err=%v", result, err)
				}
			}
			if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
				t.Fatalf("failure cache lost: calls=%d/%d", primaryCalls.Load(), backupCalls.Load())
			}
		})
	}
}

func TestIPLocationPrimaryRateLimitIsSharedAndAutomaticallyRecovers(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	var limited atomic.Bool
	resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		if limited.Load() {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			return
		}
		fmt.Fprintf(w, `{"ip":%q,"success":true,"country":"Primary country"}`, strings.TrimPrefix(r.URL.Path, "/"))
	}, func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		ipQueryTestResponse(w, r)
	})
	now := time.Now().UTC()
	resolver.now = func() time.Time { return now }
	resolver.lookup(context.Background(), "8.8.4.4", "en")
	limited.Store(true)
	first := resolver.lookup(context.Background(), "8.8.8.8", "en")
	resolver.lookup(context.Background(), "1.1.1.1", "en")
	resolver.lookup(context.Background(), "1.1.1.1", "zh")
	warm := resolver.lookup(context.Background(), "8.8.4.4", "en")
	if first.Source != "ipquery" || !first.ExpiresAt.Equal(now.Add(2*time.Minute)) || warm.Source != "ipwhois" ||
		primaryCalls.Load() != 2 || backupCalls.Load() != 3 {
		t.Fatalf("shared primary cooldown lost: first=%+v, warm=%+v, calls=%d/%d", first, warm, primaryCalls.Load(), backupCalls.Load())
	}
	now = now.Add(2*time.Minute + time.Second)
	limited.Store(false)
	recovered := resolver.lookup(context.Background(), "8.8.8.8", "en")
	if recovered.Source != "ipwhois" || primaryCalls.Load() != 3 || backupCalls.Load() != 3 {
		t.Fatalf("primary did not resume at Retry-After: %+v, calls=%d/%d", recovered, primaryCalls.Load(), backupCalls.Load())
	}
}

func TestIPLocationProviderCooldownsHonorTheirOwnQuotaAndRetryHints(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, test := range []struct {
		name, primaryHint, backupHint string
		primaryPause, backupPause     time.Duration
	}{
		{"missing_hints", "", "", 24 * time.Hour, 10 * time.Minute},
		{"seconds_and_date", "120", now.Add(3 * time.Minute).Format(http.TimeFormat), 2 * time.Minute, 3 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls [2]atomic.Int32
			limitedHandler := func(provider int, hint string) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					calls[provider].Add(1)
					w.Header().Set("Retry-After", hint)
					w.WriteHeader(429)
				}
			}
			resolver := testIPLocationResolver(t, limitedHandler(ipWhoisProvider, test.primaryHint), limitedHandler(ipQueryProvider, test.backupHint))
			resolver.now = func() time.Time { return now }
			first := resolver.lookup(context.Background(), "8.8.8.8", "zh")
			second := resolver.lookup(context.Background(), "1.1.1.1", "en")
			if first.Status != "rate_limited" || second.Status != "rate_limited" || calls[0].Load() != 1 || calls[1].Load() != 1 ||
				!resolver.retryAt[0].Equal(now.Add(test.primaryPause)) || !resolver.retryAt[1].Equal(now.Add(test.backupPause)) {
				t.Fatalf("provider cooldowns = %v, calls=%d/%d", resolver.retryAt, calls[0].Load(), calls[1].Load())
			}
			resolver.now = func() time.Time { return now.Add(test.backupPause + time.Second) }
			resolver.lookup(context.Background(), "1.1.1.1", "en")
			wantPrimary := int32(1)
			if test.primaryPause <= test.backupPause {
				wantPrimary = 2
			}
			if calls[0].Load() != wantPrimary || calls[1].Load() != 2 {
				t.Fatalf("independent cooldown recovery = %d/%d, want %d/2", calls[0].Load(), calls[1].Load(), wantPrimary)
			}
		})
	}
}

func TestIPLocationTimeoutFallsBackAndPrivateAddressesNeverLeaveServer(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		<-r.Context().Done()
	}, func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		ipQueryTestResponse(w, r)
	})
	resolver.client.Timeout = 50 * time.Millisecond
	engine := &Engine{ipLocations: resolver}
	result, err := engine.IPLocations([]string{"8.8.8.8", "10.0.0.1", "127.0.0.1", "::1", "fc00::1", "100.64.0.1", "203.0.113.1"}, "zh")
	if err != nil || result["8.8.8.8"].Source != "ipquery" || primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
		t.Fatalf("timeout fallback = %+v, err=%v, calls=%d/%d", result, err, primaryCalls.Load(), backupCalls.Load())
	}
	for ip, location := range result {
		if ip != "8.8.8.8" && location.Status != "local" {
			t.Errorf("private/reserved IP %s was sent for lookup: %+v", ip, location)
		}
	}
	if _, err := engine.IPLocations([]string{"example.com"}, "en"); err == nil {
		t.Fatal("lookup accepted a hostname instead of an IP")
	}
	if _, err := engine.IPLocations(make([]string, 21), "en"); err == nil {
		t.Fatal("lookup accepted an unbounded batch")
	}
}

func TestIPLocationBackupCooldownDoesNotBlockHealthyPrimary(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	resolver := testIPLocationResolver(t, func(w http.ResponseWriter, r *http.Request) {
		if primaryCalls.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"ip":%q,"success":true,"country":"Primary country"}`, strings.TrimPrefix(r.URL.Path, "/"))
	}, func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(429)
	})
	if first := resolver.lookup(context.Background(), "8.8.8.8", "en"); first.Status != "rate_limited" {
		t.Fatalf("backup rate limit = %+v", first)
	}
	if next := resolver.lookup(context.Background(), "1.1.1.1", "en"); next.Source != "ipwhois" || primaryCalls.Load() != 2 || backupCalls.Load() != 1 {
		t.Fatalf("backup cooldown blocked healthy primary: %+v, calls=%d/%d", next, primaryCalls.Load(), backupCalls.Load())
	}
}
