package quota

import (
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNormalizeClientIPForLogs(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{" 8.8.8.8 ", "8.8.8.8"},
		{"::ffff:8.8.8.8", "8.8.8.8"},
		{"2001:4860:4860:0:0:0:0:8888", "2001:4860:4860::8888"},
		{"10.0.0.12", "10.0.0.12"},
		{"", ""}, {"example.com", ""}, {"8.8.8.8:443", ""},
		{"8.8.8.8, 1.1.1.1", ""}, {"fe80::1%eth0", ""},
	} {
		if got := normalizeClientIP(test.raw); got != test.want {
			t.Errorf("normalizeClientIP(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestRequestIPFollowsTerminalLogWithoutWhitelistOrBudgetEnforcement(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		for _, failed := range []bool{false, true} {
			name := "enforced"
			if !enabled {
				name = "track_only"
			}
			if failed {
				name += "_failed"
			}
			t.Run(name, func(t *testing.T) {
				engine := newTestEngine(t, KeyPolicy{ID: "managed", Name: "Managed", Enabled: enabled})
				defer func() { _ = engine.Close() }()
				now := time.Now().UTC().Truncate(time.Millisecond)
				capture := engine.CaptureRequestContent("managed-key", "gpt-5", "application/json", []byte(`{"prompt":"IP log test"}`), now)
				admission := engine.AdmitCapturedFromIP("managed-key", "gpt-5", capture, " ::ffff:8.8.8.8 ", now, []SchedulerCandidate{{AuthID: "account-a"}})
				if enabled && !admission.Allowed || !enabled && !admission.Bypass {
					t.Fatalf("admission = %+v", admission)
				}
				record := CompletedUsage{APIKey: "managed-key", AuthID: "account-a", Model: "gpt-5", RequestedAt: now,
					Provider: "openai", Generate: true, InputTokens: 80, CachedTokens: 20, OutputTokens: 20, TotalTokens: 100}
				if failed {
					record.Failed, record.FailureStatus = true, 502
					record.InputTokens, record.CachedTokens, record.OutputTokens, record.TotalTokens = 0, 0, 0, 0
				}
				engine.RecordUsage(record)
				global, err := engine.DecisionLogPage("", "", "8.8.8.8", 1, 10)
				if err != nil || global.Total != 1 || global.Logs[0].ClientIP != "8.8.8.8" || global.Logs[0].RequestContent != "IP log test" {
					t.Fatalf("global IP search = %+v, err=%v", global, err)
				}
				key, err := engine.DecisionLogPageInRange("managed", "", "8.8.8", now.Add(-time.Second), now.Add(time.Second), 1, 10)
				if err != nil || key.Total != 1 || key.Logs[0].ClientIP != global.Logs[0].ClientIP || key.Logs[0].CostMicros != 0 {
					t.Fatalf("Key IP search = %+v, err=%v", key, err)
				}
				if !failed && key.Logs[0].Units != 100 {
					t.Fatalf("IP logging changed Token settlement: %+v", key.Logs[0])
				}
			})
		}
	}
}

func TestRequestIPSchemaUpgradeKeepsOldLogsAndPendingMarkers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native plugin database lock is Linux-only")
	}
	path := filepath.Join(t.TempDir(), "ip-upgrade.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := store.FlushUsageAndLogs(nil, []DecisionLog{{KeyID: "managed", RequestedAt: now, Decision: "completed"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplacePendingRequests([]pendingRequest{{KeyID: "managed", Model: "gpt-5", RequestedAt: now}}); err != nil {
		t.Fatal(err)
	}
	// Re-create the pre-IP schema while retaining rows to exercise additive migration.
	for _, table := range []string{"request_logs", "pending_request_markers"} {
		if _, err := store.db.Exec("ALTER TABLE " + table + " DROP COLUMN client_ip"); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	logs, err := store.ListDecisionLogs("managed", 10)
	if err != nil || len(logs) != 1 || logs[0].ClientIP != "" {
		t.Fatalf("migrated logs = %+v, err=%v", logs, err)
	}
	markers, err := store.LoadPendingRequests(now)
	if err != nil || len(markers) != 1 || markers[0].ClientIP != "" {
		t.Fatalf("migrated markers = %+v, err=%v", markers, err)
	}
}
