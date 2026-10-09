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

const (
	ipLocationCacheLimit = 2048
	ipWhoisProvider      = 0
	ipQueryProvider      = 1
)

// IPLocation is display-only information. It never participates in admission
// or billing, and an unavailable lookup does not invalidate a request log.
type IPLocation struct {
	Status    string    `json:"status"`
	Source    string    `json:"source,omitempty"`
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
	mu        sync.Mutex
	cache     map[string]*ipLocationEntry
	retryAt   [2]time.Time
	slots     chan struct{}
	client    *http.Client
	endpoints [2]string
	now       func() time.Time
}

func newIPLocationResolver() *ipLocationResolver {
	return &ipLocationResolver{
		cache: make(map[string]*ipLocationEntry), slots: make(chan struct{}, 4),
		client:    &http.Client{Timeout: 2 * time.Second},
		endpoints: [2]string{"https://ipwho.is/", "https://api.ipquery.io/"},
		now:       func() time.Time { return time.Now().UTC() },
	}
}

// IPLocations is called separately from log loading, only for addresses on the
// visible page. No external service is called on the model request path.
func (engine *Engine) IPLocations(rawIPs []string, language string) (map[string]IPLocation, error) {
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
			location := engine.ipLocations.lookup(ctx, ip, language)
			mu.Lock()
			results[ip] = location
			mu.Unlock()
		})
	}
	group.Wait()
	return results, nil
}

func ipLocationLanguage(language string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(language)), "zh") {
		return "zh-CN"
	}
	return "en"
}

func (resolver *ipLocationResolver) lookup(ctx context.Context, ip, language string) IPLocation {
	now := resolver.now()
	fallback := IPLocation{Status: "unavailable", ExpiresAt: now.Add(10 * time.Minute)}
	if !isPublicClientIP(ip) {
		return IPLocation{Status: "local", ExpiresAt: now.Add(7 * 24 * time.Hour)}
	}
	// Translated names belong to the display language, not to the stored log.
	language = ipLocationLanguage(language)
	cacheKey := ip + "|" + language
	resolver.mu.Lock()
	if entry := resolver.cache[cacheKey]; entry != nil {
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
	resolver.cache[cacheKey] = entry
	resolver.mu.Unlock()
	location := resolver.fetch(ctx, ip, language, fallback)
	resolver.mu.Lock()
	entry.location = location
	close(entry.done)
	entry.done = nil
	resolver.mu.Unlock()
	return location
}

func (resolver *ipLocationResolver) fetch(ctx context.Context, ip, language string, fallback IPLocation) IPLocation {
	select {
	case resolver.slots <- struct{}{}:
		defer func() { <-resolver.slots }()
	case <-ctx.Done():
		return fallback
	}
	primary := resolver.fetchProvider(ctx, ip, language, ipWhoisProvider, fallback)
	if primary.Status == "resolved" {
		return primary
	}
	location := resolver.fetchProvider(ctx, ip, language, ipQueryProvider, fallback)
	if location.Status != "resolved" && primary.Status == "rate_limited" {
		location.Status = "rate_limited"
	}
	// A fallback or failed lookup is short-lived. A daily primary cooldown must
	// not pin fallback names for seven days or delay recovery of either service.
	location.ExpiresAt = resolver.now().Add(10 * time.Minute)
	resolver.mu.Lock()
	for _, retryAt := range resolver.retryAt {
		if retryAt.After(resolver.now()) && retryAt.Before(location.ExpiresAt) {
			location.ExpiresAt = retryAt
		}
	}
	resolver.mu.Unlock()
	return location
}

func (resolver *ipLocationResolver) fetchProvider(ctx context.Context, ip, language string, provider int, fallback IPLocation) IPLocation {
	resolver.mu.Lock()
	retryAt := resolver.retryAt[provider]
	resolver.mu.Unlock()
	if resolver.now().Before(retryAt) {
		return IPLocation{Status: "rate_limited", ExpiresAt: retryAt}
	}
	endpoint := resolver.endpoints[provider] + ip
	if provider == ipWhoisProvider {
		endpoint += "?lang=" + language
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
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
		// The free ipwhois endpoint has a daily quota; IPQuery only documents
		// abuse limits. Cooldowns are provider-wide, never per IP or language.
		pause := 10 * time.Minute
		if provider == ipWhoisProvider {
			pause = 24 * time.Hour
		}
		retryAt := resolver.now().Add(pause)
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
			retryAt = resolver.now().Add(time.Duration(seconds) * time.Second)
		} else if at, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil && at.After(resolver.now()) {
			retryAt = at
		}
		resolver.mu.Lock()
		if retryAt.After(resolver.retryAt[provider]) {
			resolver.retryAt[provider] = retryAt
		}
		retryAt = resolver.retryAt[provider]
		resolver.mu.Unlock()
		return IPLocation{Status: "rate_limited", ExpiresAt: retryAt}
	}
	if response.StatusCode != http.StatusOK {
		return fallback
	}
	var payload struct {
		IP         string `json:"ip"`
		Success    bool   `json:"success"`
		Country    string `json:"country"`
		Region     string `json:"region"`
		City       string `json:"city"`
		Connection struct {
			ISP string `json:"isp"`
		} `json:"connection"`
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
	location := IPLocation{Status: "resolved", Source: "ipquery", Country: payload.Location.Country,
		Region: payload.Location.State, City: payload.Location.City, ISP: payload.ISP.ISP, ExpiresAt: fallback.ExpiresAt}
	if provider == ipWhoisProvider {
		if !payload.Success {
			return fallback
		}
		location = IPLocation{Status: "resolved", Source: "ipwhois", Country: payload.Country, Region: payload.Region,
			City: payload.City, ISP: payload.Connection.ISP, ExpiresAt: resolver.now().Add(7 * 24 * time.Hour)}
	}
	location.Country, location.Region = strings.TrimSpace(location.Country), strings.TrimSpace(location.Region)
	location.City, location.ISP = strings.TrimSpace(location.City), strings.TrimSpace(location.ISP)
	if location.Country+location.Region+location.City+location.ISP == "" {
		return fallback
	}
	return location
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
