package quota

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

// Small valid XDB snapshots keep update tests deterministic and offline.
func testIPXDB(version *xdb.Version, region string) []byte {
	const indexEnd = xdb.HeaderInfoLength + 256*256*8
	start := indexEnd + len(region)
	b := make([]byte, start+version.SegmentIndexSize)
	binary.LittleEndian.PutUint16(b, 3)
	binary.LittleEndian.PutUint16(b[2:], 1)
	binary.LittleEndian.PutUint32(b[8:], uint32(start))
	binary.LittleEndian.PutUint32(b[12:], uint32(start))
	binary.LittleEndian.PutUint16(b[16:], uint16(version.Id))
	binary.LittleEndian.PutUint16(b[18:], 4)
	for offset := xdb.HeaderInfoLength; offset < indexEnd; offset += 8 {
		binary.LittleEndian.PutUint32(b[offset:], uint32(start))
		binary.LittleEndian.PutUint32(b[offset+4:], uint32(start))
	}
	copy(b[indexEnd:], region)
	for i := 0; i < version.Bytes; i++ {
		b[start+version.Bytes+i] = 255
	}
	binary.LittleEndian.PutUint16(b[start+version.Bytes*2:], uint16(len(region)))
	binary.LittleEndian.PutUint32(b[start+version.Bytes*2+2:], uint32(indexEnd))
	return b
}

func testIPDatabase(t *testing.T, region string) (ipDatabaseManifest, []byte, []byte) {
	t.Helper()
	v4, v6 := testIPXDB(xdb.IPv4, region), testIPXDB(xdb.IPv6, region)
	m := ipDatabaseManifest{Revision: strings.Repeat("a", 40), Date: time.Now().UTC(), V4SHA: gitBlobSHA(v4), V6SHA: gitBlobSHA(v6), V4Bytes: int64(len(v4)), V6Bytes: int64(len(v6))}
	return m, v4, v6
}

func TestIPLocationBundledDatabasesWorkOfflineAndShareLocaleCache(t *testing.T) {
	r := newIPLocationResolver("")
	t.Cleanup(r.close)
	if r.database == nil {
		t.Fatalf("bundled database invalid: %+v", r.status)
	}
	engine := &Engine{ipLocations: r}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			for _, language := range []string{"zh", "en"} {
				result, err := engine.IPLocations([]string{"8.8.8.8", "::ffff:8.8.8.8", "2001:4860:4860::8888"}, language)
				if err != nil || len(result) != 2 || result["8.8.8.8"].Source != "ip2region" || result["8.8.8.8"].Status != "resolved" || result["2001:4860:4860::8888"].Status != "resolved" {
					t.Errorf("offline lookup=%+v, err=%v", result, err)
				}
			}
		})
	}
	group.Wait()
	if len(r.cache) != 2 {
		t.Fatalf("same IP has multiple language caches: %d", len(r.cache))
	}
	for _, ip := range []string{"10.0.0.1", "127.0.0.1", "::1", "fc00::1", "100.64.0.1", "203.0.113.1"} {
		if l := r.lookup(context.Background(), ip, "zh"); l.Status != "local" {
			t.Fatalf("local lookup=%+v", l)
		}
	}
	if _, err := engine.IPLocations([]string{"example.com"}, "en"); err == nil {
		t.Fatal("accepted hostname")
	}
	if _, err := engine.IPLocations(make([]string, 21), "en"); err == nil {
		t.Fatal("accepted unbounded batch")
	}
}

func TestIPLocationParserAndBoundedCache(t *testing.T) {
	l := parseIPRegion(" 中国 | 广东省 | 深圳市 | 电信 | cn ", time.Now())
	if l.Status != "resolved" || l.CountryCode != "CN" || l.City != "深圳市" || l.ISP != "电信" {
		t.Fatalf("parsed=%+v", l)
	}
	for _, raw := range []string{"", "0|0|0|0|0", "old|five|field|legacy", "<html>"} {
		if parseIPRegion(raw, time.Now()).Status != "unavailable" {
			t.Fatalf("accepted unknown region %q", raw)
		}
	}
	r := newIPLocationResolver("")
	t.Cleanup(r.close)
	for i := 0; i < ipLocationCacheLimit+10; i++ {
		r.lookup(context.Background(), fmt.Sprintf("11.0.%d.%d", i/256, i%256), "zh")
	}
	if len(r.cache) > ipLocationCacheLimit {
		t.Fatal("cache grew without bound")
	}
}

func TestIPDatabaseRejectsCorruptionAndWrongFamily(t *testing.T) {
	v4 := testIPXDB(xdb.IPv4, "Country|Region|City|ISP|US")
	if _, err := loadIPSearcher(v4, xdb.IPv6); err == nil {
		t.Fatal("accepted wrong family")
	}
	for _, mutate := range []func([]byte) []byte{
		func(b []byte) []byte { return b[:100] },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[256:], 0xffffffff); return b },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[len(b)-4:], 0xffffffff); return b },
		func(b []byte) []byte { binary.LittleEndian.PutUint16(b[18:], 8); return b },
	} {
		if _, err := loadIPSearcher(mutate(append([]byte(nil), v4...)), xdb.IPv4); err == nil {
			t.Fatal("accepted corrupt xdb")
		}
	}
}

func TestIPDatabaseUpdateIsPairedPersistentAndClearsCache(t *testing.T) {
	m, v4, v6 := testIPDatabase(t, "New country|Province|City|ISP|US")
	var downloads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/commits":
			if req.URL.Query().Get("path") != "data" {
				t.Error("revision query must target data")
			}
			fmt.Fprintf(w, `[{"sha":%q,"commit":{"committer":{"date":%q}}}]`, m.Revision, m.Date.Format(time.RFC3339Nano))
		case req.URL.Path == "/contents/data":
			if req.URL.Query().Get("ref") != m.Revision {
				t.Error("metadata not pinned")
			}
			fmt.Fprintf(w, `[{"name":"ip2region_v4.xdb","sha":%q,"size":%d},{"name":"ip2region_v6.xdb","sha":%q,"size":%d}]`, m.V4SHA, m.V4Bytes, m.V6SHA, m.V6Bytes)
		case req.URL.Path == "/"+m.Revision+"/data/ip2region_v4.xdb":
			downloads++
			w.Write(v4)
		case req.URL.Path == "/"+m.Revision+"/data/ip2region_v6.xdb":
			downloads++
			w.Write(v6)
		default:
			t.Errorf("unexpected request %s", req.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "quota.db")
	r := newIPLocationResolver(path)
	defer r.close()
	r.apiURL, r.rawURL = server.URL, server.URL
	r.lookup(context.Background(), "8.8.8.8", "zh")
	if _, err := r.checkDatabase(context.Background()); err != nil || !r.databaseStatus().UpdateAvailable || downloads != 0 {
		t.Fatalf("check err=%v,status=%+v", err, r.status)
	}
	if err := r.updateDatabase(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.status.Source != "downloaded" || r.status.UpdateAvailable || len(r.cache) != 0 || downloads != 2 {
		t.Fatalf("update status=%+v, downloads=%d", r.status, downloads)
	}
	if l := r.lookup(context.Background(), "8.8.8.8", "en"); l.Country != "New country" {
		t.Fatalf("old cache survived update: %+v", l)
	}
	if err := r.updateDatabase(context.Background()); err != nil || downloads != 2 {
		t.Fatalf("unchanged db downloaded again: err=%v,count=%d", err, downloads)
	}
	// Replace current.json a second time to cover Windows and Linux renames.
	metadata, _ := json.Marshal(m)
	if err := writeIPFile(filepath.Join(r.directory, "current.json"), metadata); err != nil {
		t.Fatal(err)
	}
	reopened := newIPLocationResolver(path)
	defer reopened.close()
	if reopened.lookup(context.Background(), "2001:4860:4860::8888", "zh").Country != "New country" {
		t.Fatal("update did not survive reopen")
	}
	if err := os.WriteFile(filepath.Join(r.directory, m.Revision, "ip2region_v6.xdb"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	broken := newIPLocationResolver(path)
	defer broken.close()
	if broken.status.Source != "embedded" || broken.status.LastError == "" || broken.lookup(context.Background(), "8.8.8.8", "zh").Status != "resolved" {
		t.Fatalf("corrupt override lost bundled fallback: %+v", broken.status)
	}
}

func TestIPDatabaseUpdateFailureRetainsActivePairAndPointer(t *testing.T) {
	for _, mode := range []string{"http_error", "hash_error", "layout_error", "write_error"} {
		t.Run(mode, func(t *testing.T) {
			m, v4, v6 := testIPDatabase(t, "New|Region|City|ISP|US")
			if mode == "hash_error" {
				v6[len(v6)-1] ^= 1
			}
			if mode == "layout_error" {
				binary.LittleEndian.PutUint16(v6[18:], 8)
				m.V6SHA = gitBlobSHA(v6)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if mode == "http_error" {
					w.WriteHeader(503)
					return
				}
				switch req.URL.Path {
				case "/commits":
					fmt.Fprintf(w, `[{"sha":%q,"commit":{"committer":{"date":%q}}}]`, m.Revision, m.Date.Format(time.RFC3339Nano))
				case "/contents/data":
					fmt.Fprintf(w, `[{"name":"ip2region_v4.xdb","sha":%q,"size":%d},{"name":"ip2region_v6.xdb","sha":%q,"size":%d}]`, m.V4SHA, m.V4Bytes, m.V6SHA, m.V6Bytes)
				case "/" + m.Revision + "/data/ip2region_v4.xdb":
					w.Write(v4)
				case "/" + m.Revision + "/data/ip2region_v6.xdb":
					w.Write(v6)
				default:
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			r := newIPLocationResolver(filepath.Join(t.TempDir(), "quota.db"))
			defer r.close()
			r.apiURL, r.rawURL = server.URL, server.URL
			if mode == "write_error" {
				if err := os.WriteFile(r.directory, []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := r.database
			r.lookup(context.Background(), "8.8.8.8", "zh")
			if err := r.updateDatabase(context.Background()); err == nil {
				t.Fatal("failure accepted")
			}
			if r.database != before || len(r.cache) != 1 {
				t.Fatal("failed update changed active database/cache")
			}
			if _, err := os.Stat(filepath.Join(r.directory, "current.json")); err == nil {
				t.Fatal("failed update published current.json")
			}
		})
	}
}

func TestIPDatabaseAsyncJobRejectsDuplicatesAndCancelsOnClose(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { close(started); <-req.Context().Done() }))
	defer server.Close()
	r := newIPLocationResolver(filepath.Join(t.TempDir(), "quota.db"))
	r.apiURL = server.URL
	engine := &Engine{ipLocations: r}
	engine.usageClosed.Store(true) // This portable lifecycle test has no SQLite store.
	status, err := engine.RunIPLocationDatabaseUpdate(false)
	if err != nil || !status.Updating {
		t.Fatalf("async start=%+v,err=%v", status, err)
	}
	<-started
	if _, err := engine.RunIPLocationDatabaseUpdate(true); err == nil {
		t.Fatal("accepted overlapping update")
	}
	if r.lookup(context.Background(), "8.8.8.8", "zh").Status != "resolved" {
		t.Fatal("check blocked offline lookups")
	}
	r.close()
	if s := r.databaseStatus(); s.Updating || s.LastError == "" || s.Source != "embedded" {
		t.Fatalf("shutdown=%+v", s)
	}
	if _, err := engine.RunIPLocationDatabaseUpdate(false); err == nil {
		t.Fatal("job started after close")
	}
}

func TestIPDatabaseManualCheckWritesRuntimeLog(t *testing.T) {
	engine := newTestEngine(t, KeyPolicy{ID: "managed", Name: "Managed", Enabled: true})
	defer engine.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	engine.ipLocations.apiURL = server.URL
	if _, err := engine.RunIPLocationDatabaseUpdate(false); err != nil {
		t.Fatal(err)
	}
	engine.ipLocations.runMu.Lock()
	engine.ipLocations.runMu.Unlock()
	logs, err := engine.OperationalLogPage("", "ip2region", 1, 10)
	if err != nil || len(logs.Logs) != 1 || logs.Logs[0].Event != "ip2region_database_update_failed" {
		t.Fatalf("runtime logs=%+v,err=%v", logs, err)
	}
}
