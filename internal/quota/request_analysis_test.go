package quota

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func analysisTestHistory(now time.Time, key string) []requestBucket {
	items := []requestBucket{}
	for day := 1; day <= 4; day++ {
		at := now.Add(-time.Duration(day) * 24 * time.Hour)
		items = append(items, requestBucket{KeyID: key, IP: "8.8.8.8", Hour: at.Truncate(time.Hour), First: at, Last: at, Requests: 20, Success: 20})
	}
	return items
}

func TestRequestAlertsRequireMatureRelativeBaseline(t *testing.T) {
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	history := analysisTestHistory(now, "key")
	tests := []struct {
		name             string
		history, current []requestBucket
		wantKinds        int
	}{
		{"learning", nil, []requestBucket{{KeyID: "key", IP: "1.1.1.1", Requests: 100}}, 0},
		{"normal common source", history, []requestBucket{{KeyID: "key", IP: "8.8.8.8", Requests: 20}}, 0},
		{"few requests new source", history, []requestBucket{{KeyID: "key", IP: "1.1.1.1", Requests: 2}}, 0},
		{"sustained new source", history, []requestBucket{{KeyID: "key", IP: "1.1.1.1", Requests: 20}}, 1},
		{"relative spike", history, []requestBucket{{KeyID: "key", IP: "8.8.8.8", Requests: 60}}, 1},
		{"other key never inherits baseline", history, []requestBucket{{KeyID: "other", IP: "1.1.1.1", Requests: 100}}, 0},
		{"no IP still detects volume not new source", history, []requestBucket{{KeyID: "key", Requests: 80}}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := detectRequestAlerts(tt.history, tt.current, now.Add(-time.Hour), now)
			if len(got) != tt.wantKinds {
				t.Fatalf("alerts=%+v", got)
			}
			for _, a := range got {
				if a.Observed < a.Threshold || a.WindowFrom.IsZero() {
					t.Fatalf("missing evidence: %+v", a)
				}
			}
		})
	}
	current := []requestBucket{}
	for i := 0; i < 4; i++ {
		current = append(current, requestBucket{KeyID: "key", IP: fmt.Sprintf("1.1.1.%d", i+1), Requests: 8})
	}
	alerts := detectRequestAlerts(history, current, now.Add(-time.Hour), now)
	if len(alerts) != 1 || alerts[0].Kind != "many_ips" {
		t.Fatalf("multi-IP alerts=%+v", alerts)
	}
	current[0].Requests = 1
	current[1].Requests = 1
	if got := detectRequestAlerts(history, current, now.Add(-time.Hour), now); len(got) != 0 {
		t.Fatalf("low volume IP change=%+v", got)
	}
}

func TestRequestAnalysisUsesWholeRangeAndStoredTotals(t *testing.T) {
	now := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	buckets := []requestBucket{}
	for i := 0; i < 25; i++ {
		at := now.Add(-time.Duration(i%3) * time.Hour)
		buckets = append(buckets, requestBucket{KeyID: "key", IP: fmt.Sprintf("8.8.8.%d", i), Requests: 3, Success: 1, Failed: 1, Blocked: 1, Tokens: 123, Cost: 77, First: at, Last: at, Hour: at.Truncate(time.Hour)})
	}
	buckets = append(buckets, requestBucket{KeyID: "key", Requests: 2, Failed: 2, Tokens: 7, Unpriced: 1, Hour: now, First: now, Last: now})
	s := aggregateRequestAnalysis(buckets, analysisTestHistory(now, "key"), now.Add(-3*time.Hour), now.Add(time.Hour))
	if s.Overview.Requests != 77 || s.Overview.Tokens != 3082 || s.Overview.CostMicros != 1925 || s.Overview.DistinctIPs != 25 || s.Overview.MissingIP != 2 || len(s.IPs) != 25 || s.Overview.Unpriced != 1 {
		t.Fatalf("snapshot=%+v", s)
	}
	var requests int64
	for _, p := range s.Points {
		requests += p.Requests
	}
	if requests != 77 {
		t.Fatalf("points=%+v", s.Points)
	}
	if len(s.Baselines) != 1 || s.Baselines[0].Learning {
		t.Fatalf("baseline=%+v", s.Baselines)
	}
	empty := aggregateRequestAnalysis(nil, analysisTestHistory(now, "key"), now, now.Add(time.Hour))
	if empty.Overview.Requests != 0 || len(empty.Baselines) != 1 || empty.Baselines[0].Learning {
		t.Fatalf("inactive Key lost mature source baseline: %+v", empty)
	}
}

func TestRequestAnalysisGeographicCoverageUsesAllIPsOffline(t *testing.T) {
	now := time.Now().UTC()
	resolver := newIPLocationResolver("")
	defer resolver.close()
	resolver.cache["8.8.8.8"] = IPLocation{Status: "resolved", Country: "美国", ISP: "Google", ExpiresAt: now.Add(time.Hour)}
	e := &Engine{ipLocations: resolver}
	s := RequestAnalysisSnapshot{IPs: []RequestIP{{IP: "8.8.8.8", Requests: 30}, {IP: "1.1.1.1", Requests: 70}, {IP: "127.0.0.1", Requests: 10}}}
	e.requestDistributions(&s, "zh")
	if s.Overview.Located != 100 || s.IPs[1].Location.Status != "resolved" || s.IPs[2].Location.Status != "local" {
		t.Fatalf("coverage=%+v", s)
	}
	s.Overview.Located = 0
	e.requestDistributions(&s, "en")
	if s.Overview.Located != 100 {
		t.Fatal("display language changed offline geographic coverage")
	}
}

func TestRequestAnalysisMergesCountryCodesWithStableLabels(t *testing.T) {
	r := newIPLocationResolver("")
	defer r.close()
	for _, ip := range []string{"8.8.8.8", "1.1.1.1"} {
		r.cache[ip] = parseIPRegion("United States|California|City|Example ISP|us", time.Now().UTC().Add(time.Hour))
	}
	e := &Engine{ipLocations: r}
	for _, ips := range [][]RequestIP{
		{{IP: "8.8.8.8", Requests: 30}, {IP: "1.1.1.1", Requests: 70}},
		{{IP: "1.1.1.1", Requests: 70}, {IP: "8.8.8.8", Requests: 30}},
	} {
		s := RequestAnalysisSnapshot{IPs: ips}
		e.requestDistributions(&s, "zh")
		if s.Overview.Located != 100 || len(s.Countries) != 1 || s.Countries[0].Name != "United States" || s.Countries[0].Requests != 100 || len(s.ISPs) != 1 || s.ISPs[0].Requests != 100 {
			t.Fatalf("mixed-provider distribution = %+v", s)
		}
	}
}

func TestRequestAnalysisCountryCodesDoNotMergeUnrelatedNames(t *testing.T) {
	r := newIPLocationResolver("")
	defer r.close()
	for ip, location := range map[string]IPLocation{
		"8.8.8.8": {Status: "resolved", Source: "ip2region", Country: "同名地区", CountryCode: "CG"},
		"1.1.1.1": {Status: "resolved", Source: "ip2region", Country: "同名地区", CountryCode: "CD"},
		"9.9.9.9": {Status: "resolved", Country: "Legacy country"},
	} {
		location.ExpiresAt = time.Now().UTC().Add(time.Hour)
		r.cache[ip] = location
	}
	s := RequestAnalysisSnapshot{IPs: []RequestIP{{IP: "8.8.8.8", Requests: 30}, {IP: "1.1.1.1", Requests: 70}, {IP: "9.9.9.9", Requests: 5}}}
	e := &Engine{ipLocations: r}
	e.requestDistributions(&s, "zh")
	if len(s.Countries) != 3 || s.Overview.Located != 105 {
		t.Fatalf("different codes or legacy code-less countries were merged: %+v", s)
	}
}

func TestRequestAnalysisStorePagesDrillsAndMonitorPersistence(t *testing.T) {
	engine := newTestEngine(t, KeyPolicy{ID: "managed", Name: "Managed", Enabled: true})
	defer engine.Close()
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 25; i++ {
		ip := fmt.Sprintf("8.8.8.%d", i)
		if _, err := engine.store.db.Exec(`INSERT INTO request_logs(key_id,client_ip,requested_at,decision,units,cost_micros) VALUES('managed',?,?,'completed',123,77)`, ip, now.Add(-time.Minute).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := engine.store.db.Exec(`INSERT INTO request_logs(key_id,client_ip,requested_at,decision,reason) VALUES('managed','8.8.8.1',?,'blocked','content_forbidden'),('managed','8.8.8.10',?,'ignored','unmatched_usage_callback')`, now.Add(-time.Minute).UnixMilli(), now.Add(-time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	s, err := engine.RequestAnalysis("managed", now.Add(-time.Hour), now, 2, "en", "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Overview.Requests != 26 || s.Overview.Tokens != 25*123 || s.IPTotal != 25 || len(s.IPs) != 5 || s.Page != 2 {
		t.Fatalf("snapshot=%+v", s)
	}
	filtered, err := engine.RequestAnalysis("managed", now.Add(-time.Hour), now, 1, "en", "common")
	if err != nil || filtered.IPTotal != 0 || filtered.Overview.Requests != 26 {
		t.Fatalf("ranking changed overview: %+v err=%v", filtered, err)
	}
	logs, err := engine.RequestLogPage("managed", "", "8.8.8.1", now.Add(-time.Hour), now, 1, 10)
	if err != nil || logs.Total != 2 {
		t.Fatalf("exact-IP drill=%+v err=%v", logs, err)
	}
	status, err := engine.SetRequestMonitor(false)
	if err != nil || status.Enabled {
		t.Fatalf("toggle=%+v %v", status, err)
	}
	loaded, err := engine.store.loadRequestMonitor()
	if err != nil || loaded {
		t.Fatalf("persisted switch=%t %v", loaded, err)
	}
	ctx := context.Background()
	a := RequestAlert{KeyID: "managed", Kind: "new_ip_volume", IP: "8.8.8.8", Observed: 20, Threshold: 20, WindowFrom: now.Add(-time.Hour), WindowTo: now, FirstSeen: now, LastSeen: now}
	if err := engine.store.saveRequestAlerts(ctx, []RequestAlert{a}); err != nil {
		t.Fatal(err)
	}
	a.Observed = 35
	a.LastSeen = now.Add(time.Minute)
	if err := engine.store.saveRequestAlerts(ctx, []RequestAlert{a}); err != nil {
		t.Fatal(err)
	}
	alerts, total, err := engine.store.requestAlerts(ctx, "managed", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || total != 1 || alerts[0].Observed != 35 {
		t.Fatalf("merged alerts=%+v total=%d err=%v", alerts, total, err)
	}
	var count int
	if err := engine.store.db.QueryRow(`SELECT COUNT(*) FROM operational_logs WHERE event='request_anomaly'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("runtime alert logs=%d err=%v", count, err)
	}
	engine.scanRequestMonitor(now)
	if engine.RequestMonitorStatus().LastChecked.IsZero() == false {
		t.Fatal("disabled monitor scanned requests")
	}
	_, err = engine.store.PruneRetention(now.Add(-time.Hour), now.Add(2*time.Hour), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, total, err = engine.store.requestAlerts(ctx, "", now.Add(-time.Hour), now.Add(3*time.Hour))
	if err != nil || total != 0 {
		t.Fatalf("expired alerts total=%d err=%v", total, err)
	}
}

func TestRequestMonitorScansTrackOnlyKeyDeduplicatesAndReopens(t *testing.T) {
	engine := newTestEngine(t, KeyPolicy{ID: "managed", Name: "Managed", Enabled: false})
	defer engine.Close()
	now := time.Now().UTC().Truncate(time.Second)
	logs := []DecisionLog{}
	for _, b := range analysisTestHistory(now, "managed") {
		for i := 0; i < 20; i++ {
			logs = append(logs, DecisionLog{KeyID: b.KeyID, ClientIP: b.IP, RequestedAt: b.Hour.Add(time.Duration(i) * time.Millisecond), Decision: "completed"})
		}
	}
	for i := 0; i < 25; i++ {
		logs = append(logs, DecisionLog{KeyID: "managed", ClientIP: "1.1.1.1", RequestedAt: now.Add(-5 * time.Minute), Decision: "blocked", Reason: "content_forbidden"})
	}
	if err := engine.store.FlushUsageAndLogs(nil, logs); err != nil {
		t.Fatal(err)
	}
	engine.scanRequestMonitor(now)
	engine.scanRequestMonitor(now.Add(time.Minute))
	s := engine.RequestMonitorStatus()
	if s.AlertCount != 1 || s.LastError != "" || s.LastChecked.IsZero() {
		t.Fatalf("monitor=%+v", s)
	}
	var count int
	if err := engine.store.db.QueryRow(`SELECT COUNT(*) FROM operational_logs WHERE event='request_anomaly'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("merged runtime logs=%d %v", count, err)
	}
	if _, err := engine.SetRequestMonitor(false); err != nil {
		t.Fatal(err)
	}
	// A failed settings write must not publish a new in-memory switch value.
	if _, err := engine.store.db.Exec(`CREATE TEMP TRIGGER reject_monitor BEFORE INSERT ON plugin_metadata WHEN NEW.name='request_monitor' BEGIN SELECT RAISE(ABORT,'test monitor write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if status, err := engine.SetRequestMonitor(true); err == nil || status.Enabled {
		t.Fatalf("failed toggle published status=%+v err=%v", status, err)
	}
	if _, err := engine.store.db.Exec(`DROP TRIGGER reject_monitor`); err != nil {
		t.Fatal(err)
	}
	cfg := engine.config
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.RequestMonitorStatus().Enabled {
		t.Fatal("disabled monitor did not survive reopen")
	}
	alerts, total, err := reopened.store.requestAlerts(context.Background(), "managed", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || total != 1 || alerts[0].Observed != 25 {
		t.Fatalf("reopened evidence=%+v total=%d err=%v", alerts, total, err)
	}
}
