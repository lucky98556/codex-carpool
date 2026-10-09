package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const ipLocationCacheLimit = 2048

// IPLocation is display-only information. It never participates in admission
// or billing, and an unavailable lookup does not invalidate a request log.
type IPLocation struct {
	Status    string    `json:"status"`
	Country   string    `json:"country,omitempty"`
	Region    string    `json:"region,omitempty"`
	City      string    `json:"city,omitempty"`
	ISP       string    `json:"isp,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ipLocationEntry struct {
	location IPLocation
	done     chan struct{}
}

type ipLocationResolver struct {
	mu       sync.Mutex
	cache    map[string]*ipLocationEntry
	retryAt  time.Time
	slots    chan struct{}
	client   *http.Client
	endpoint string
	now      func() time.Time
}

func newIPLocationResolver() *ipLocationResolver {
	return &ipLocationResolver{
		cache: make(map[string]*ipLocationEntry), slots: make(chan struct{}, 4),
		client: &http.Client{Timeout: 3 * time.Second}, endpoint: "https://api.ipquery.io/",
		now: func() time.Time { return time.Now().UTC() },
	}
}

// IPLocations is called separately from log loading, only for addresses on the
// visible page. No external service is called on the model request path.
func (engine *Engine) IPLocations(rawIPs []string) (map[string]IPLocation, error) {
	if engine == nil || engine.ipLocations == nil {
		return nil, fmt.Errorf("codex-carpool is not initialized")
	}
	if len(rawIPs) > 20 {
		return nil, fmt.Errorf("at most 20 IP addresses may be queried at once")
	}
	ips := make(map[string]bool)
	for _, raw := range rawIPs {
		ip := normalizeClientIP(raw)
		if ip == "" {
			return nil, fmt.Errorf("invalid IP address")
		}
		ips[ip] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(map[string]IPLocation, len(ips))
	var mu sync.Mutex
	var group sync.WaitGroup
	for ip := range ips {
		group.Go(func() {
			location := engine.ipLocations.lookup(ctx, ip)
			mu.Lock()
			results[ip] = location
			mu.Unlock()
		})
	}
	group.Wait()
	return results, nil
}

func (resolver *ipLocationResolver) lookup(ctx context.Context, ip string) IPLocation {
	now := resolver.now()
	fallback := IPLocation{Status: "unavailable", ExpiresAt: now.Add(10 * time.Minute)}
	if !isPublicClientIP(ip) {
		return IPLocation{Status: "local", ExpiresAt: now.Add(7 * 24 * time.Hour)}
	}
	resolver.mu.Lock()
	if entry := resolver.cache[ip]; entry != nil {
		if entry.done != nil {
			done := entry.done
			resolver.mu.Unlock()
			select {
			case <-done:
				resolver.mu.Lock()
				location := entry.location
				resolver.mu.Unlock()
				return location
			case <-ctx.Done():
				return fallback
			}
		}
		if now.Before(entry.location.ExpiresAt) {
			location := entry.location
			resolver.mu.Unlock()
			return location
		}
	}
	if now.Before(resolver.retryAt) {
		location := IPLocation{Status: "rate_limited", ExpiresAt: resolver.retryAt}
		resolver.mu.Unlock()
		return location
	}
	// Evict only completed entries; active lookups remain shared by all views.
	if len(resolver.cache) >= ipLocationCacheLimit {
		oldestIP := ""
		var oldest time.Time
		for candidate, entry := range resolver.cache {
			if entry.done == nil && (oldestIP == "" || entry.location.ExpiresAt.Before(oldest)) {
				oldestIP, oldest = candidate, entry.location.ExpiresAt
			}
		}
		if oldestIP == "" {
			resolver.mu.Unlock()
			return fallback
		}
		delete(resolver.cache, oldestIP)
	}
	entry := &ipLocationEntry{done: make(chan struct{})}
	resolver.cache[ip] = entry
	resolver.mu.Unlock()
	location := resolver.fetch(ctx, ip, fallback)
	resolver.mu.Lock()
	entry.location = location
	close(entry.done)
	entry.done = nil
	resolver.mu.Unlock()
	return location
}

func (resolver *ipLocationResolver) fetch(ctx context.Context, ip string, fallback IPLocation) IPLocation {
	select {
	case resolver.slots <- struct{}{}:
		defer func() { <-resolver.slots }()
	case <-ctx.Done():
		return fallback
	}
	resolver.mu.Lock()
	retryAt := resolver.retryAt
	resolver.mu.Unlock()
	if resolver.now().Before(retryAt) {
		return IPLocation{Status: "rate_limited", ExpiresAt: retryAt}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, resolver.endpoint+ip, nil)
	if err != nil {
		return fallback
	}
	request.Header.Set("Accept", "application/json")
	response, err := resolver.client.Do(request)
	if err != nil {
		return fallback
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		// IPQuery has abuse-prevention limits, not a fixed daily quota. Honor
		// its retry hint, or briefly pause lookups rather than assuming 24 hours.
		retryAt := fallback.ExpiresAt
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
			retryAt = resolver.now().Add(time.Duration(seconds) * time.Second)
		} else if at, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil && at.After(resolver.now()) {
			retryAt = at
		}
		resolver.mu.Lock()
		resolver.retryAt = retryAt
		resolver.mu.Unlock()
		return IPLocation{Status: "rate_limited", ExpiresAt: retryAt}
	}
	if response.StatusCode != http.StatusOK {
		return fallback
	}
	var payload struct {
		IP       string `json:"ip"`
		Location struct {
			Country string `json:"country"`
			State   string `json:"state"`
			City    string `json:"city"`
		} `json:"location"`
		ISP struct {
			ISP string `json:"isp"`
		} `json:"isp"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&payload); err != nil ||
		normalizeClientIP(payload.IP) != ip {
		return fallback
	}
	if strings.TrimSpace(payload.Location.Country+payload.Location.State+payload.Location.City+payload.ISP.ISP) == "" {
		return fallback
	}
	return IPLocation{Status: "resolved", Country: strings.TrimSpace(payload.Location.Country), Region: strings.TrimSpace(payload.Location.State),
		City: strings.TrimSpace(payload.Location.City), ISP: strings.TrimSpace(payload.ISP.ISP), ExpiresAt: resolver.now().Add(7 * 24 * time.Hour)}
}

func isPublicClientIP(ip string) bool {
	address, err := netip.ParseAddr(ip)
	if err != nil || !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	for _, reserved := range []string{"100.64.0.0/10", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		if netip.MustParsePrefix(reserved).Contains(address) {
			return false
		}
	}
	return true
}
