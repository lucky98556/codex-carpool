package quota

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentRequestsReserveAtMostKeyLimit(t *testing.T) {
	engine := &Engine{activeRequests: make(map[string]string), activeByKeyHash: make(map[string]int)}
	const limit = 3
	var admitted atomic.Int32
	var requests sync.WaitGroup
	for i := range 32 {
		requests.Go(func() {
			if engine.reserveRequest(strconv.Itoa(i), "limited", limit) {
				admitted.Add(1)
			}
		})
	}
	requests.Wait()
	if got := admitted.Load(); got != limit {
		t.Fatalf("admitted %d concurrent requests, want %d", got, limit)
	}
	if !engine.reserveRequest("other-request", "other-key", 1) {
		t.Fatal("another Key could not use its own slot")
	}
}

func TestRequestSlotsAreReleasedOnlyByMatchingCompletion(t *testing.T) {
	engine := &Engine{activeRequests: make(map[string]string), activeByKeyHash: make(map[string]int)}
	if !engine.reserveRequest("first", "key", 0) || !engine.reserveRequest("first", "key", 1) {
		t.Fatal("an admitted request must reuse its slot after a limit change or retry")
	}
	engine.CompleteRequest("rejected")
	if engine.reserveRequest("second", "key", 1) {
		t.Fatal("another request consumed a slot before the first request finished")
	}
	engine.CompleteRequest("first")
	engine.CompleteRequest("first")
	if !engine.reserveRequest("second", "key", 1) || engine.reserveRequest("third", "key", 1) {
		t.Fatal("completion should free exactly one slot")
	}
}

func TestKeyConcurrencyUsesRequestLifecycleInBothModes(t *testing.T) {
	for _, mode := range []struct {
		name    string
		enabled bool
	}{{"track only", false}, {"budget enforced", true}} {
		t.Run(mode.name, func(t *testing.T) {
			limit := 1
			engine := newTestEngine(t, KeyPolicy{ID: "managed", Name: "Managed", Enabled: mode.enabled, ConcurrencyLimit: &limit})
			defer func() { _ = engine.Close() }()
			policy, err := engine.UpsertPolicy(KeyPolicy{ID: "managed", Name: "Renamed", Enabled: mode.enabled}, "")
			if err != nil || policy.concurrencyLimit() != limit {
				t.Fatalf("budget edit omitted the limit: policy=%+v, error=%v", policy, err)
			}
			stored, err := engine.store.LoadPolicies()
			if err != nil || len(stored) != 1 || stored[0].concurrencyLimit() != limit {
				t.Fatalf("stored limit did not round-trip: %+v, error=%v", stored, err)
			}
			now := time.Now().UTC()
			begin := func(id string, at time.Time) Admission {
				return engine.BeginRequest("managed-key", id, "", "gpt-5", "", at)
			}
			if got := begin("", now); got.Code != ConcurrencyUnavailable {
				t.Fatalf("missing lifecycle ID silently bypassed limit: %+v", got)
			}
			if got := begin("first", now); !got.Allowed {
				t.Fatalf("first request was not admitted: %+v", got)
			}
			first := engine.Admit("managed-key", "gpt-5", now, []SchedulerCandidate{{AuthID: "account-a"}})
			retry := engine.Admit("managed-key", "gpt-5", now.Add(time.Millisecond), []SchedulerCandidate{{AuthID: "account-b"}})
			for _, result := range []Admission{first, retry} {
				if result.Allowed != mode.enabled || result.Bypass == mode.enabled {
					t.Fatalf("routing was changed by concurrency: %+v", result)
				}
			}
			engine.RecordUsage(CompletedUsage{APIKey: "managed-key", Model: "gpt-5", AuthID: "account-a", RequestedAt: now, Failed: true})
			if got := begin("second", now.Add(time.Hour)); got.Code != ConcurrencyLimitReached {
				t.Fatalf("a usage callback or elapsed time released the still-active request: %+v", got)
			}
			engine.CompleteRequest("first")
			if got := begin("second", now.Add(time.Hour)); !got.Allowed {
				t.Fatalf("completion did not release the slot: %+v", got)
			}
			zero := 0
			policy.ConcurrencyLimit = &zero
			if _, err := engine.UpsertPolicy(policy, ""); err != nil {
				t.Fatal(err)
			}
			if got := begin("third", now.Add(time.Hour)); !got.Allowed {
				t.Fatalf("clearing the limit did not allow a new request: %+v", got)
			}
		})
	}
}
