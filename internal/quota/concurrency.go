package quota

import "time"

const (
	ConcurrencyLimitReached = "key_concurrency_limit_reached"
	ConcurrencyUnavailable  = "key_concurrency_unavailable"
)

// BeginRequest reserves one slot for the host-generated request ID before CPA
// starts routing. Accounting callbacks and upstream retries cannot free it.
func (engine *Engine) BeginRequest(rawAPIKey, requestID, captureID, model, clientIP string, now time.Time) Admission {
	engine.adminMu.RLock()
	defer engine.adminMu.RUnlock()
	engine.configMu.RLock()
	fingerprint := FingerprintAPIKey(rawAPIKey, engine.config.KeyHMACSecret)
	engine.configMu.RUnlock()
	engine.policiesMu.RLock()
	keyID, managed := engine.policiesByHash[fingerprint]
	policy := engine.policiesByID[keyID]
	engine.policiesMu.RUnlock()
	if !managed || policy.Disabled {
		return bypass()
	}

	limit := policy.concurrencyLimit()
	if requestID == "" {
		if limit == 0 {
			return bypass()
		}
		captured := engine.claimCapturedRequestContent(captureID, keyID, now)
		return engine.blockAdmission(keyID, "", model, captured.Content, normalizeClientIP(clientIP), now,
			ConcurrencyUnavailable, "CPA did not provide a request lifecycle ID", httpStatusServiceUnavailable, ContentFilterMatch{})
	}
	if engine.reserveRequest(requestID, fingerprint, limit) {
		return Admission{Allowed: true, KeyID: keyID}
	}
	captured := engine.claimCapturedRequestContent(captureID, keyID, now)
	return engine.blockAdmission(keyID, "", model, captured.Content, normalizeClientIP(clientIP), now,
		ConcurrencyLimitReached, "This API Key has reached its concurrent request limit", httpStatusTooManyRequests, ContentFilterMatch{})
}

func (engine *Engine) reserveRequest(requestID, keyHash string, limit int) bool {
	engine.concurrencyMu.Lock()
	defer engine.concurrencyMu.Unlock()
	if _, admitted := engine.activeRequests[requestID]; admitted {
		return true
	}
	if limit > 0 && engine.activeByKeyHash[keyHash] >= limit {
		return false
	}
	engine.activeRequests[requestID] = keyHash
	engine.activeByKeyHash[keyHash]++
	return true
}

// CompleteRequest releases an admitted ID on CPA's terminal event, including
// cancellation and operations such as count_tokens that produce no usage.
func (engine *Engine) CompleteRequest(requestID string) {
	engine.concurrencyMu.Lock()
	defer engine.concurrencyMu.Unlock()
	keyHash, admitted := engine.activeRequests[requestID]
	if !admitted {
		return
	}
	delete(engine.activeRequests, requestID)
	if engine.activeByKeyHash[keyHash] == 1 {
		delete(engine.activeByKeyHash, keyHash)
	} else {
		engine.activeByKeyHash[keyHash]--
	}
}
