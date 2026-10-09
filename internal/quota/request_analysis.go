package quota

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const requestAnalysisTimeout = 5 * time.Second

// Request analysis reads retained terminal logs, never changes admission or
// recalculates prices. Ignored callbacks are not additional user requests.
const requestBucketSQL = `SELECT l.key_id,l.client_ip,(l.requested_at/3600000)*3600000,
COUNT(*),SUM(CASE WHEN l.decision='completed' THEN 1 ELSE 0 END),
SUM(CASE WHEN l.decision='failed' THEN 1 ELSE 0 END),SUM(CASE WHEN l.decision='blocked' THEN 1 ELSE 0 END),
SUM(l.units),SUM(l.cost_micros),SUM(CASE WHEN l.reason LIKE '%unpriced%' THEN 1 ELSE 0 END),MIN(l.requested_at),MAX(l.requested_at)
FROM request_logs l WHERE l.requested_at>=? AND l.requested_at<? AND l.decision IN ('completed','failed','blocked')
AND (?='' OR l.key_id=?) GROUP BY l.key_id,l.client_ip,(l.requested_at/3600000)*3600000`

type requestBucket struct {
	KeyID, IP                                                  string
	Hour, First, Last                                          time.Time
	Requests, Success, Failed, Blocked, Tokens, Cost, Unpriced int64
}

type RequestOverview struct {
	Requests    int64 `json:"requests"`
	Success     int64 `json:"success"`
	Failed      int64 `json:"failed"`
	Blocked     int64 `json:"blocked"`
	Tokens      int64 `json:"tokens"`
	CostMicros  int64 `json:"cost_micros"`
	Unpriced    int64 `json:"unpriced_requests"`
	DistinctIPs int   `json:"distinct_ips"`
	NewIPs      int   `json:"new_ips"`
	MissingIP   int64 `json:"missing_ip_requests"`
	Located     int64 `json:"located_requests"`
}

type RequestPoint struct {
	At       time.Time `json:"at"`
	Requests int64     `json:"requests"`
	Failed   int64     `json:"failed"`
	IPs      int       `json:"ips"`
}

type RequestIP struct {
	IP         string     `json:"ip"`
	Keys       []string   `json:"keys"`
	Requests   int64      `json:"requests"`
	Tokens     int64      `json:"tokens"`
	CostMicros int64      `json:"cost_micros"`
	First      time.Time  `json:"first"`
	Last       time.Time  `json:"last"`
	New        bool       `json:"new"`
	Common     bool       `json:"common"`
	Location   IPLocation `json:"location"`
}

type RequestBaseline struct {
	KeyID      string `json:"key_id"`
	Requests   int64  `json:"requests"`
	ActiveDays int    `json:"active_days"`
	HourlyP95  int64  `json:"hourly_p95"`
	IPsP95     int64  `json:"ips_p95"`
	Learning   bool   `json:"learning"`
}

type RequestDistribution struct {
	Name     string `json:"name"`
	Requests int64  `json:"requests"`
	Code     string `json:"country_code,omitempty"`
}

type RequestAlert struct {
	ID         int64     `json:"id"`
	KeyID      string    `json:"key_id"`
	Kind       string    `json:"kind"`
	IP         string    `json:"ip"`
	Observed   int64     `json:"observed"`
	Baseline   int64     `json:"baseline"`
	Threshold  int64     `json:"threshold"`
	WindowFrom time.Time `json:"window_from"`
	WindowTo   time.Time `json:"window_to"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
}

type RequestAnalysisSnapshot struct {
	From       time.Time             `json:"from"`
	To         time.Time             `json:"to"`
	Overview   RequestOverview       `json:"overview"`
	Points     []RequestPoint        `json:"points"`
	IPs        []RequestIP           `json:"ips"`
	Baselines  []RequestBaseline     `json:"baselines"`
	Countries  []RequestDistribution `json:"countries"`
	ISPs       []RequestDistribution `json:"isps"`
	Alerts     []RequestAlert        `json:"alerts"`
	IPTotal    int                   `json:"ip_total"`
	Page       int                   `json:"page"`
	TotalPages int                   `json:"total_pages"`
	AlertTotal int                   `json:"alert_total"`
	Monitor    RequestMonitorStatus  `json:"monitor"`
}

func (store *Store) loadRequestBuckets(ctx context.Context, keyID string, from, to time.Time) ([]requestBucket, error) {
	db, bounded, release := store.analysisReader(ctx)
	defer release()
	rows, err := db.QueryContext(bounded, requestBucketSQL, from.UnixMilli(), to.UnixMilli(), keyID, keyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]requestBucket, 0)
	for rows.Next() {
		var b requestBucket
		var hour, first, last int64
		if err := rows.Scan(&b.KeyID, &b.IP, &hour, &b.Requests, &b.Success, &b.Failed, &b.Blocked, &b.Tokens, &b.Cost, &b.Unpriced, &first, &last); err != nil {
			return nil, err
		}
		b.Hour, b.First, b.Last = time.UnixMilli(hour).UTC(), time.UnixMilli(first).UTC(), time.UnixMilli(last).UTC()
		result = append(result, b)
	}
	return result, rows.Err()
}

type requestHistory struct {
	baseline RequestBaseline
	ips      map[string]int64
	ipDays   map[string]map[string]bool
	hours    map[int64]int64
	hourIPs  map[int64]map[string]bool
	days     map[string]bool
}

func requestHistories(buckets []requestBucket) map[string]*requestHistory {
	result := make(map[string]*requestHistory)
	for _, b := range buckets {
		h := result[b.KeyID]
		if h == nil {
			h = &requestHistory{baseline: RequestBaseline{KeyID: b.KeyID}, ips: map[string]int64{}, ipDays: map[string]map[string]bool{}, hours: map[int64]int64{}, hourIPs: map[int64]map[string]bool{}, days: map[string]bool{}}
			result[b.KeyID] = h
		}
		day, hour := b.Hour.Format("2006-01-02"), b.Hour.Unix()
		h.baseline.Requests += b.Requests
		h.days[day] = true
		h.hours[hour] += b.Requests
		if b.IP != "" {
			h.ips[b.IP] += b.Requests
			if h.ipDays[b.IP] == nil {
				h.ipDays[b.IP] = map[string]bool{}
			}
			h.ipDays[b.IP][day] = true
			if h.hourIPs[hour] == nil {
				h.hourIPs[hour] = map[string]bool{}
			}
			h.hourIPs[hour][b.IP] = true
		}
	}
	for _, h := range result {
		h.baseline.ActiveDays = len(h.days)
		counts, ips := []int64{}, []int64{}
		for hour, count := range h.hours {
			counts = append(counts, count)
			ips = append(ips, int64(len(h.hourIPs[hour])))
		}
		h.baseline.HourlyP95 = requestPercentile(counts)
		h.baseline.IPsP95 = requestPercentile(ips)
		h.baseline.Learning = h.baseline.Requests < 50 || h.baseline.ActiveDays < 3
	}
	return result
}

func requestPercentile(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return values[int(math.Ceil(float64(len(values))*.95))-1]
}

// Compare a complete rolling hour with the previous seven days of active
// hours. Minimum volume and a mature baseline suppress one-off/VPN changes.
func detectRequestAlerts(history, current []requestBucket, from, to time.Time) []RequestAlert {
	histories := requestHistories(history)
	counts, ips := map[string]int64{}, map[string]map[string]int64{}
	for _, b := range current {
		counts[b.KeyID] += b.Requests
		if ips[b.KeyID] == nil {
			ips[b.KeyID] = map[string]int64{}
		}
		if b.IP != "" {
			ips[b.KeyID][b.IP] += b.Requests
		}
	}
	result := make([]RequestAlert, 0)
	for key, count := range counts {
		h := histories[key]
		if h == nil || h.baseline.Learning {
			continue
		}
		add := func(kind, ip string, observed, baseline, threshold int64) {
			result = append(result, RequestAlert{KeyID: key, Kind: kind, IP: ip, Observed: observed, Baseline: baseline, Threshold: threshold, WindowFrom: from, WindowTo: to, FirstSeen: to, LastSeen: to})
		}
		for ip, n := range ips[key] {
			if h.ips[ip] == 0 && n >= 20 {
				add("new_ip_volume", ip, n, 0, 20)
			}
		}
		ipThreshold := max(int64(4), h.baseline.IPsP95*2)
		if count >= 30 && int64(len(ips[key])) >= ipThreshold {
			add("many_ips", "", int64(len(ips[key])), h.baseline.IPsP95, ipThreshold)
		}
		threshold := max(int64(50), h.baseline.HourlyP95*3)
		if count >= threshold {
			add("traffic_spike", "", count, h.baseline.HourlyP95, threshold)
		}
	}
	sort.Slice(result, func(i, j int) bool { a, b := result[i], result[j]; return a.KeyID+a.Kind+a.IP < b.KeyID+b.Kind+b.IP })
	return result
}

func aggregateRequestAnalysis(current, history []requestBucket, from, to time.Time) RequestAnalysisSnapshot {
	s := RequestAnalysisSnapshot{From: from, To: to, IPs: []RequestIP{}, Points: []RequestPoint{}, Baselines: []RequestBaseline{}, Countries: []RequestDistribution{}, ISPs: []RequestDistribution{}, Alerts: []RequestAlert{}}
	histories := requestHistories(history)
	ipMap, keyIPs, pointIPs := map[string]*RequestIP{}, map[string]map[string]bool{}, map[int64]map[string]bool{}
	pointMap := map[int64]*RequestPoint{}
	step := time.Hour
	if to.Sub(from) > 48*time.Hour {
		step = 24 * time.Hour
	}
	for at := from.Truncate(step); at.Before(to); at = at.Add(step) {
		p := RequestPoint{At: at}
		pointMap[at.Unix()] = &p
	}
	keys := map[string]bool{}
	for _, b := range history {
		keys[b.KeyID] = true
	}
	for _, b := range current {
		keys[b.KeyID] = true
		s.Overview.Requests += b.Requests
		s.Overview.Success += b.Success
		s.Overview.Failed += b.Failed
		s.Overview.Blocked += b.Blocked
		s.Overview.Tokens += b.Tokens
		s.Overview.CostMicros += b.Cost
		s.Overview.Unpriced += b.Unpriced
		at := b.Hour.Truncate(step).Unix()
		p := pointMap[at]
		if p != nil {
			p.Requests += b.Requests
			p.Failed += b.Failed
		}
		if b.IP == "" {
			s.Overview.MissingIP += b.Requests
			continue
		}
		if pointIPs[at] == nil {
			pointIPs[at] = map[string]bool{}
		}
		pointIPs[at][b.IP] = true
		ip := ipMap[b.IP]
		if ip == nil {
			ip = &RequestIP{IP: b.IP, Keys: []string{}, First: b.First, Last: b.Last}
			ipMap[b.IP] = ip
			keyIPs[b.IP] = map[string]bool{}
		}
		ip.Requests += b.Requests
		ip.Tokens += b.Tokens
		ip.CostMicros += b.Cost
		if b.First.Before(ip.First) {
			ip.First = b.First
		}
		if b.Last.After(ip.Last) {
			ip.Last = b.Last
		}
		keyIPs[b.IP][b.KeyID] = true
		h := histories[b.KeyID]
		if h == nil || h.ips[b.IP] == 0 {
			ip.New = true
		} else if h.ips[b.IP] >= 10 && len(h.ipDays[b.IP]) >= 2 {
			ip.Common = true
		}
	}
	for key := range keys {
		h := histories[key]
		if h == nil {
			s.Baselines = append(s.Baselines, RequestBaseline{KeyID: key, Learning: true})
		} else {
			s.Baselines = append(s.Baselines, h.baseline)
		}
	}
	sort.Slice(s.Baselines, func(i, j int) bool { return s.Baselines[i].KeyID < s.Baselines[j].KeyID })
	for at, p := range pointMap {
		p.IPs = len(pointIPs[at])
		s.Points = append(s.Points, *p)
	}
	sort.Slice(s.Points, func(i, j int) bool { return s.Points[i].At.Before(s.Points[j].At) })
	for _, ip := range ipMap {
		for key := range keyIPs[ip.IP] {
			ip.Keys = append(ip.Keys, key)
		}
		sort.Strings(ip.Keys)
		if ip.New {
			s.Overview.NewIPs++
		}
		s.IPs = append(s.IPs, *ip)
	}
	sort.Slice(s.IPs, func(i, j int) bool {
		if s.IPs[i].Requests == s.IPs[j].Requests {
			return s.IPs[i].IP < s.IPs[j].IP
		}
		return s.IPs[i].Requests > s.IPs[j].Requests
	})
	s.Overview.DistinctIPs = len(s.IPs)
	return s
}

// Local geography is weighted by ALL matching requests, not by the visible
// IP page. Offline queries fill the full distribution without external calls.
func (engine *Engine) requestDistributions(s *RequestAnalysisSnapshot, language string) {
	countries, isps := map[string]int64{}, map[string]int64{}
	countryNames := map[string]string{}
	if engine.ipLocations != nil {
		r := engine.ipLocations
		// One response uses one database revision, even if an update completes
		// concurrently. This mutex is unrelated to request admission/billing.
		r.mu.Lock()
		defer r.mu.Unlock()
		for i := range s.IPs {
			ip := &s.IPs[i]
			ip.Location = r.lookupLocked(ip.IP)
			if ip.Location.Status != "resolved" {
				continue
			}
			s.Overview.Located += ip.Requests
			if ip.Location.Country != "" {
				// Country identity is stable regardless of the UI display language.
				key := "name:" + ip.Location.Country
				if ip.Location.CountryCode != "" {
					key = "code:" + ip.Location.CountryCode
				}
				countries[key] += ip.Requests
				if countryNames[key] == "" || ip.Location.Country < countryNames[key] {
					countryNames[key] = ip.Location.Country
				}
			}
			if ip.Location.ISP != "" {
				isps[ip.Location.ISP] += ip.Requests
			}
		}
	}
	convert := func(values map[string]int64, names map[string]string) []RequestDistribution {
		items := []RequestDistribution{}
		for name, count := range values {
			code := ""
			if names != nil {
				if strings.HasPrefix(name, "code:") {
					code = strings.TrimPrefix(name, "code:")
				}
				name = names[name]
			}
			items = append(items, RequestDistribution{Name: name, Requests: count, Code: code})
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].Requests == items[j].Requests {
				return items[i].Name < items[j].Name
			}
			return items[i].Requests > items[j].Requests
		})
		return items
	}
	s.Countries, s.ISPs = convert(countries, countryNames), convert(isps, nil)
}

func (engine *Engine) RequestAnalysis(keyID string, from, to time.Time, page int, language, source string) (RequestAnalysisSnapshot, error) {
	now := time.Now().UTC()
	keyID = strings.TrimSpace(keyID)
	if to.IsZero() {
		to = now
	}
	if from.IsZero() {
		from = to.Add(-24 * time.Hour)
	}
	if !to.After(from) || to.Sub(from) > automaticLogRetention || from.Before(now.Add(-automaticLogRetention-time.Minute)) || to.After(now.Add(time.Minute)) {
		return RequestAnalysisSnapshot{}, fmt.Errorf("request analysis range must be within the last 30 days")
	}
	if err := engine.flushPending(); err != nil {
		return RequestAnalysisSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestAnalysisTimeout)
	defer cancel()
	current, err := engine.store.loadRequestBuckets(ctx, keyID, from, to)
	if err != nil {
		return RequestAnalysisSnapshot{}, err
	}
	history, err := engine.store.loadRequestBuckets(ctx, keyID, maxTime(from.Add(-7*24*time.Hour), now.Add(-automaticLogRetention)), from)
	if err != nil {
		return RequestAnalysisSnapshot{}, err
	}
	s := aggregateRequestAnalysis(current, history, from, to)
	// Include learning Keys with no requests yet, not just keys which happen
	// to have terminal logs in the chosen range.
	known := map[string]bool{}
	for _, b := range s.Baselines {
		known[b.KeyID] = true
	}
	engine.policiesMu.RLock()
	for id := range engine.policiesByID {
		if !known[id] && (keyID == "" || keyID == id) {
			s.Baselines = append(s.Baselines, RequestBaseline{KeyID: id, Learning: true})
		}
	}
	engine.policiesMu.RUnlock()
	sort.Slice(s.Baselines, func(i, j int) bool { return s.Baselines[i].KeyID < s.Baselines[j].KeyID })
	engine.requestDistributions(&s, language)
	// Ranking filters apply after full-range metrics/distributions, before
	// pagination. They must not reinterpret the current page as all IPs.
	if source != "" {
		if source != "new" && source != "common" {
			return RequestAnalysisSnapshot{}, fmt.Errorf("invalid IP source filter")
		}
		filtered := make([]RequestIP, 0)
		for _, ip := range s.IPs {
			if source == "new" && ip.New || source == "common" && ip.Common {
				filtered = append(filtered, ip)
			}
		}
		s.IPs = filtered
	}
	s.IPTotal = len(s.IPs)
	s.TotalPages = (s.IPTotal + 19) / 20
	s.Page = max(1, min(page, max(1, s.TotalPages)))
	start := (s.Page - 1) * 20
	s.IPs = s.IPs[start:min(start+20, s.IPTotal)]
	s.Alerts, s.AlertTotal, err = engine.store.requestAlerts(ctx, keyID, from, to)
	if err != nil {
		return RequestAnalysisSnapshot{}, err
	}
	s.Monitor = engine.RequestMonitorStatus()
	return s, nil
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

type RequestMonitorStatus struct {
	Enabled     bool      `json:"enabled"`
	LastChecked time.Time `json:"last_checked"`
	LastError   string    `json:"last_error"`
	AlertCount  int       `json:"alert_count"`
}

func (engine *Engine) RequestMonitorStatus() RequestMonitorStatus {
	engine.requestMonitorMu.Lock()
	defer engine.requestMonitorMu.Unlock()
	return engine.requestMonitor
}

func (engine *Engine) SetRequestMonitor(enabled bool) (RequestMonitorStatus, error) {
	engine.requestMonitorMu.Lock()
	defer engine.requestMonitorMu.Unlock()
	if engine.usageClosed.Load() {
		return engine.requestMonitor, fmt.Errorf("plugin is closing")
	}
	_, err := engine.store.db.Exec(`INSERT INTO plugin_metadata(name,value,updated_at) VALUES('request_monitor',?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, fmt.Sprint(enabled), time.Now().UnixMilli())
	if err != nil {
		return engine.requestMonitor, err
	}
	engine.requestMonitor.Enabled = enabled
	engine.LogOperational("info", "request_monitor_configured", fmt.Sprintf("请求异常监测已设置 enabled=%t；仅提醒，不封禁", enabled), "", "")
	return engine.requestMonitor, nil
}

func (store *Store) loadRequestMonitor() (bool, error) {
	var value string
	err := store.db.QueryRow(`SELECT value FROM plugin_metadata WHERE name='request_monitor'`).Scan(&value)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if value != "true" && value != "false" {
		return false, fmt.Errorf("invalid request-monitor setting")
	}
	return value == "true", nil
}

func (engine *Engine) requestMonitorLoop() {
	defer close(engine.requestMonitorDone)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-engine.requestMonitorStop:
			return
		case now := <-ticker.C:
			engine.scanRequestMonitor(now.UTC())
		}
	}
}

func (engine *Engine) scanRequestMonitor(now time.Time) {
	engine.requestMonitorMu.Lock()
	defer engine.requestMonitorMu.Unlock()
	if engine.usageClosed.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestAnalysisTimeout)
	defer cancel()
	if engine.requestMonitor.Enabled {
		from := now.Add(-time.Hour)
		history, err := engine.store.loadRequestBuckets(ctx, "", from.Add(-7*24*time.Hour), from)
		var current []requestBucket
		if err == nil {
			current, err = engine.store.loadRequestBuckets(ctx, "", from, now)
		}
		if err == nil {
			alerts := detectRequestAlerts(history, current, from, now)
			active := []RequestAlert{}
			engine.policiesMu.RLock()
			for _, a := range alerts {
				if _, ok := engine.policiesByID[a.KeyID]; ok {
					active = append(active, a)
				}
			}
			engine.policiesMu.RUnlock()
			err = engine.store.saveRequestAlerts(ctx, active)
		}
		if err != nil {
			engine.requestMonitor.LastError = err.Error()
			return
		}
		engine.requestMonitor.LastChecked = now
		engine.requestMonitor.LastError = ""
	}
	var count int
	if err := engine.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM request_alerts WHERE last_seen>=?`, now.Add(-24*time.Hour).UnixMilli()).Scan(&count); err == nil {
		engine.requestMonitor.AlertCount = count
	}
}

// Alert and runtime-log insertion share a transaction. Repeated findings for
// the same Key/type/IP within six hours update the evidence without log spam.
func (store *Store) saveRequestAlerts(ctx context.Context, alerts []RequestAlert) error {
	if len(alerts) == 0 {
		return nil
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, a := range alerts {
		var id, first int64
		err = tx.QueryRowContext(ctx, `SELECT id,first_seen FROM request_alerts WHERE key_id=? AND kind=? AND subject=? AND last_seen>=? ORDER BY last_seen DESC LIMIT 1`, a.KeyID, a.Kind, a.IP, a.LastSeen.Add(-6*time.Hour).UnixMilli()).Scan(&id, &first)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			a.FirstSeen = time.UnixMilli(first).UTC()
		}
		payload, err := json.Marshal(a)
		if err != nil {
			return err
		}
		if id != 0 {
			_, err = tx.ExecContext(ctx, `UPDATE request_alerts SET last_seen=?,payload=? WHERE id=?`, a.LastSeen.UnixMilli(), string(payload), id)
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO request_alerts(key_id,kind,subject,first_seen,last_seen,payload) VALUES(?,?,?,?,?,?)`, a.KeyID, a.Kind, a.IP, a.FirstSeen.UnixMilli(), a.LastSeen.UnixMilli(), string(payload))
			if err == nil {
				_, err = tx.ExecContext(ctx, `INSERT INTO operational_logs(occurred_at,level,event,message,auth_id,key_id) VALUES(?,'warn','request_anomaly',?,'',?)`, a.LastSeen.UnixMilli(), fmt.Sprintf("请求异常 %s IP=%s：最近1小时=%d，历史基线=%d，触发阈值=%d；仅提醒", a.Kind, a.IP, a.Observed, a.Baseline, a.Threshold), a.KeyID)
			}
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (store *Store) requestAlerts(ctx context.Context, keyID string, from, to time.Time) ([]RequestAlert, int, error) {
	db, bounded, release := store.analysisReader(ctx)
	defer release()
	where := ` WHERE (?='' OR key_id=?) AND last_seen>=? AND last_seen<?`
	args := []any{keyID, keyID, from.UnixMilli(), to.UnixMilli()}
	var total int
	if err := db.QueryRowContext(bounded, `SELECT COUNT(*) FROM request_alerts`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.QueryContext(bounded, `SELECT id,payload FROM request_alerts`+where+` ORDER BY last_seen DESC,id DESC LIMIT 50`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []RequestAlert{}
	for rows.Next() {
		var id int64
		var payload string
		var a RequestAlert
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal([]byte(payload), &a); err != nil {
			return nil, 0, err
		}
		a.ID = id
		items = append(items, a)
	}
	return items, total, rows.Err()
}
