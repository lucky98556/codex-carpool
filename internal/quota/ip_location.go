package quota

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ipLocationCacheLimit = 2048

// IPLocation is display-only information; it never participates in admission
// or billing. User IPs are resolved locally and never sent to a geo provider.
type IPLocation struct {
	Status      string    `json:"status"`
	Source      string    `json:"source,omitempty"`
	Country     string    `json:"country,omitempty"`
	CountryCode string    `json:"country_code,omitempty"`
	Region      string    `json:"region,omitempty"`
	City        string    `json:"city,omitempty"`
	ISP         string    `json:"isp,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type ipLocationResolver struct {
	mu        sync.Mutex
	cache     map[string]IPLocation
	database  *ipRegionDatabase
	directory string
	status    IPLocationDatabaseStatus
	runMu     sync.Mutex
	client    *http.Client
	apiURL    string
	rawURL    string
	ctx       context.Context
	cancel    context.CancelFunc
	closed    bool
	now       func() time.Time
}

func newIPLocationResolver(databasePath string) *ipLocationResolver {
	ctx, cancel := context.WithCancel(context.Background())
	r := &ipLocationResolver{
		cache: make(map[string]IPLocation), ctx: ctx, cancel: cancel,
		client: &http.Client{Timeout: 2 * time.Minute},
		apiURL: "https://api.github.com/repos/lionsoul2014/ip2region",
		rawURL: "https://raw.githubusercontent.com/lionsoul2014/ip2region",
		now:    func() time.Time { return time.Now().UTC() },
	}
	if databasePath != "" {
		r.directory = filepath.Join(filepath.Dir(databasePath), "ip2region")
	}
	var err error
	r.database, err = bundledIPRegionDatabase()
	if err != nil {
		r.status.LastError = err.Error()
	}
	if r.database != nil {
		r.setDatabaseStatus("embedded")
	}
	// A corrupt/missing local update must not prevent quota startup or discard
	// the bundled offline database. No network request is made during startup.
	if err := r.loadDatabaseUpdate(); err != nil {
		r.status.LastError = err.Error()
	}
	return r
}

// Keep the existing API language argument; raw offline data and caches are
// language-independent. The panel translates country labels for display.
func (engine *Engine) IPLocations(rawIPs []string, language string) (map[string]IPLocation, error) {
	if engine == nil || engine.ipLocations == nil {
		return nil, fmt.Errorf("codex-carpool is not initialized")
	}
	if len(rawIPs) > 20 {
		return nil, fmt.Errorf("at most 20 IP addresses may be queried at once")
	}
	results := make(map[string]IPLocation, len(rawIPs))
	for _, raw := range rawIPs {
		ip := normalizeClientIP(raw)
		if ip == "" {
			return nil, fmt.Errorf("invalid IP address")
		}
		results[ip] = engine.ipLocations.lookup(context.Background(), ip, language)
	}
	return results, nil
}

func (r *ipLocationResolver) lookup(_ context.Context, ip, _ string) IPLocation {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lookupLocked(ip)
}

func (r *ipLocationResolver) lookupLocked(ip string) IPLocation {
	now := r.now()
	if location, ok := r.cache[ip]; ok && location.ExpiresAt.After(now) {
		return location
	}
	location := IPLocation{Status: "unavailable", Source: "ip2region", ExpiresAt: now.Add(7 * 24 * time.Hour)}
	if !isPublicClientIP(ip) {
		location.Status = "local"
	} else if r.database != nil {
		if region, err := r.database.search(ip); err == nil {
			location = parseIPRegion(region, location.ExpiresAt)
		}
	}
	if len(r.cache) >= ipLocationCacheLimit {
		// Bounded cache shared by all log/analysis views, independent of locale.
		for key := range r.cache {
			delete(r.cache, key)
			break
		}
	}
	r.cache[ip] = location
	return location
}

func parseIPRegion(region string, expires time.Time) IPLocation {
	location := IPLocation{Status: "unavailable", Source: "ip2region", ExpiresAt: expires}
	parts := strings.Split(region, "|")
	if len(parts) != 5 {
		return location
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		if parts[i] == "0" {
			parts[i] = ""
		}
	}
	location.Country, location.Region, location.City, location.ISP = parts[0], parts[1], parts[2], parts[3]
	location.CountryCode = strings.ToUpper(parts[4])
	if location.Country+location.Region+location.City+location.ISP != "" {
		location.Status = "resolved"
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
