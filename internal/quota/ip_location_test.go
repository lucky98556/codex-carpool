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

func TestIPLocationLookupSharesCacheAcrossPagesAndExpires(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Accept") != "application/json" {
			t.Error("lookup must use IPQuery's single-IP JSON endpoint without legacy query fields")
		}
		fmt.Fprintf(w, `{"ip":%q,"location":{"country":"United States","state":"California","city":"Mountain View"},"isp":{"asn":"AS15169","isp":"Google"}}`, strings.TrimPrefix(r.URL.Path, "/"))
	}))
	defer server.Close()
	resolver := newIPLocationResolver()
	if resolver.endpoint != "https://api.ipquery.io/" {
		t.Fatalf("default IP lookup endpoint = %q", resolver.endpoint)
	}
	resolver.endpoint = server.URL + "/"
	engine := &Engine{ipLocations: resolver}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			result, err := engine.IPLocations([]string{"8.8.8.8", "::ffff:8.8.8.8", "2001:4860:4860::8888"})
			location := result["8.8.8.8"]
			if err != nil || len(result) != 2 || location.Country != "United States" || location.Region != "California" ||
				location.City != "Mountain View" || location.ISP != "Google" || result["2001:4860:4860::8888"].Status != "resolved" {
				t.Errorf("location lookup = %+v, err=%v", result, err)
			}
		})
	}
	group.Wait()
	if requests.Load() != 2 {
		t.Fatalf("concurrent duplicate IPs made %d requests, want 2", requests.Load())
	}
	resolver.now = func() time.Time { return time.Now().UTC().Add(6 * 24 * time.Hour) }
	if location := resolver.lookup(context.Background(), "8.8.8.8"); location.Status != "resolved" || requests.Load() != 2 {
		t.Fatalf("7-day cache was lost: %+v, requests=%d", location, requests.Load())
	}
	resolver.now = func() time.Time { return time.Now().UTC().Add(8 * 24 * time.Hour) }
	if location := resolver.lookup(context.Background(), "8.8.8.8"); location.Status != "resolved" || requests.Load() != 3 {
		t.Fatalf("expired lookup = %+v, requests=%d", location, requests.Load())
	}
}

func TestIPLocationFailuresAreCachedAndRateLimitPausesAllIPs(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"bad_json", "<html>unavailable</html>", 200},
		{"error_payload", `{"error":"Invalid IP address"}`, 200},
		{"empty_location", `{"ip":"8.8.8.8","location":{},"isp":{}}`, 200},
		{"wrong_ip", `{"ip":"1.1.1.1","location":{"country":"Wrong"}}`, 200},
		{"missing_ip", `{"location":{"country":"United States"}}`, 200},
		{"upstream_error", "", 503},
		{"rate_limit", "", 429},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Retry-After", "3600")
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			resolver := newIPLocationResolver()
			resolver.endpoint = server.URL + "/"
			first := resolver.lookup(context.Background(), "8.8.8.8")
			second := resolver.lookup(context.Background(), "8.8.8.8")
			if first.Status == "resolved" || second.Status != first.Status || requests.Load() != 1 {
				t.Fatalf("failure lookup = %+v, %+v, requests=%d", first, second, requests.Load())
			}
			if test.status == 429 {
				other := resolver.lookup(context.Background(), "1.1.1.1")
				if other.Status != "rate_limited" || requests.Load() != 1 || time.Until(other.ExpiresAt) < 59*time.Minute {
					t.Fatalf("global rate-limit cooldown = %+v, requests=%d", other, requests.Load())
				}
			}
		})
	}
}

func TestIPLocationTimeoutAndPrivateAddressesNeverBlockLogs(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		<-r.Context().Done()
	}))
	defer server.Close()
	resolver := newIPLocationResolver()
	resolver.endpoint = server.URL + "/"
	resolver.client.Timeout = 50 * time.Millisecond
	engine := &Engine{ipLocations: resolver}
	result, err := engine.IPLocations([]string{"8.8.8.8", "10.0.0.1", "127.0.0.1", "::1", "fc00::1", "100.64.0.1", "203.0.113.1"})
	if err != nil || result["8.8.8.8"].Status != "unavailable" || requests.Load() != 1 {
		t.Fatalf("timeout lookup = %+v, err=%v, requests=%d", result, err, requests.Load())
	}
	for ip, location := range result {
		if ip != "8.8.8.8" && location.Status != "local" {
			t.Errorf("private/reserved IP %s was sent for lookup: %+v", ip, location)
		}
	}
	if _, err := engine.IPLocations([]string{"example.com"}); err == nil {
		t.Fatal("lookup accepted a hostname instead of an IP")
	}
	if _, err := engine.IPLocations(make([]string, 21)); err == nil {
		t.Fatal("lookup accepted an unbounded batch")
	}
}

func TestIPQueryRateLimitDoesNotAssumeDailyQuota(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, test := range []struct {
		name, retryAfter string
		pause            time.Duration
	}{
		{"missing_hint", "", 10 * time.Minute},
		{"date_hint", now.Add(2 * time.Minute).Format(http.TimeFormat), 2 * time.Minute},
	} {
		t.Run(test.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if test.retryAfter != "" {
					w.Header().Set("Retry-After", test.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()
			resolver := newIPLocationResolver()
			resolver.endpoint = server.URL + "/"
			resolver.now = func() time.Time { return now }
			location := resolver.lookup(context.Background(), "8.8.8.8")
			if location.Status != "rate_limited" || !location.ExpiresAt.Equal(now.Add(test.pause)) {
				t.Fatalf("IPQuery rate-limit pause = %+v, want %s", location, test.pause)
			}
			if other := resolver.lookup(context.Background(), "1.1.1.1"); other.Status != "rate_limited" || requests.Load() != 1 {
				t.Fatalf("rate-limit pause was not shared: %+v, requests=%d", other, requests.Load())
			}
			resolver.now = func() time.Time { return now.Add(test.pause + time.Second) }
			resolver.lookup(context.Background(), "1.1.1.1")
			if requests.Load() != 2 {
				t.Fatalf("lookup did not resume after rate-limit pause, requests=%d", requests.Load())
			}
		})
	}
}
