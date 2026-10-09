package quota

import (
	"bytes"
	"context"
	"crypto/sha1"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

// Both databases are shipped inside the shared library; installation and
// normal lookups require neither an extra service nor an internet connection.
//
//go:embed geoassets/*.xdb geoassets/manifest.json geoassets/LICENSE.ip2region.md
var ipRegionAssets embed.FS

type ipDatabaseManifest struct {
	Revision string    `json:"revision"`
	Date     time.Time `json:"date"`
	V4SHA    string    `json:"v4_sha"`
	V6SHA    string    `json:"v6_sha"`
	V4Bytes  int64     `json:"v4_bytes"`
	V6Bytes  int64     `json:"v6_bytes"`
}

type IPLocationDatabaseStatus struct {
	Source          string     `json:"source"`
	Revision        string     `json:"revision"`
	DatabaseDate    time.Time  `json:"database_date"`
	Bytes           int64      `json:"bytes"`
	LastChecked     *time.Time `json:"last_checked,omitempty"`
	LatestRevision  string     `json:"latest_revision,omitempty"`
	UpdateAvailable bool       `json:"update_available"`
	Updating        bool       `json:"updating"`
	LastError       string     `json:"last_error,omitempty"`
}

type ipRegionDatabase struct {
	manifest ipDatabaseManifest
	v4, v6   *xdb.Searcher
	// Upstream searchers write ioCount and seek their reader. Serialize local
	// memory searches so shared engines are race-free.
	mu sync.Mutex
}

func (db *ipRegionDatabase) search(ip string) (string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if netip.MustParseAddr(ip).Is4() {
		return db.v4.Search(ip)
	}
	return db.v6.Search(ip)
}

func gitBlobSHA(data []byte) string {
	// Git uses this checksum as a blob identity; HTTPS is the trust boundary.
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(data))
	_, _ = h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

func validGitSHA(sha string) bool {
	b, err := hex.DecodeString(sha)
	return err == nil && len(b) == 20
}

func validateIPManifest(m ipDatabaseManifest) error {
	if !validGitSHA(m.Revision) || !validGitSHA(m.V4SHA) || !validGitSHA(m.V6SHA) || m.Date.IsZero() ||
		m.V4Bytes < 524544 || m.V6Bytes < 524544 || m.V4Bytes > 64<<20 || m.V6Bytes > 64<<20 {
		return fmt.Errorf("invalid ip2region database metadata")
	}
	return nil
}

// Check the supported layout and all index bounds before handing buffers to
// upstream searchers, which otherwise may panic on truncated/corrupt data.
func loadIPSearcher(data []byte, version *xdb.Version) (*xdb.Searcher, error) {
	const indexEnd = xdb.HeaderInfoLength + 256*256*8
	if len(data) < indexEnd {
		return nil, fmt.Errorf("truncated %s xdb", version.Name)
	}
	h, err := xdb.NewHeader(data)
	if err != nil {
		return nil, err
	}
	v, err := xdb.VersionFromHeader(h)
	if err != nil || v.Id != version.Id || h.IndexPolicy != xdb.VectorIndexPolicy ||
		(h.Version == xdb.Structure30 && h.RuntimePtrBytes != 4) {
		return nil, fmt.Errorf("unsupported %s xdb layout", version.Name)
	}
	start, end, step := int(h.StartIndexPtr), int(h.EndIndexPtr), version.SegmentIndexSize
	if start < indexEnd || end < start || end+step > len(data) || (end-start)%step != 0 {
		return nil, fmt.Errorf("invalid %s segment index", version.Name)
	}
	for offset := xdb.HeaderInfoLength; offset < indexEnd; offset += 8 {
		s, e := int(binary.LittleEndian.Uint32(data[offset:])), int(binary.LittleEndian.Uint32(data[offset+4:]))
		if s == 0 && e == 0 {
			continue
		}
		// Official databases can use a one-past-end sentinel in the final
		// vector. The bounds-checked memory reader below safely handles it.
		if s < start || e < s || e > end+step || (s-start)%step != 0 || (e-start)%step != 0 {
			return nil, fmt.Errorf("invalid %s vector index", version.Name)
		}
	}
	for offset := start; offset <= end; offset += step {
		length := int(binary.LittleEndian.Uint16(data[offset+version.Bytes*2:]))
		ptr := int(binary.LittleEndian.Uint32(data[offset+version.Bytes*2+2:]))
		if ptr < indexEnd || ptr+length > start {
			return nil, fmt.Errorf("invalid %s region pointer", version.Name)
		}
		if length > 0 && bytes.Count(data[ptr:ptr+length], []byte{'|'}) != 4 {
			return nil, fmt.Errorf("unsupported %s region fields", version.Name)
		}
	}
	return xdb.INewSearcher(version, ipMemoryReader{bytes.NewReader(data)}, data[xdb.HeaderInfoLength:indexEnd], nil), nil
}

// Keep the database entirely in memory while using normal bounded reads.
// Upstream's direct buffer slices may panic on a one-past-end sentinel.
type ipMemoryReader struct{ *bytes.Reader }

func (ipMemoryReader) Close() error { return nil }

func loadIPRegionDatabase(m ipDatabaseManifest, v4, v6 []byte) (*ipRegionDatabase, error) {
	if err := validateIPManifest(m); err != nil {
		return nil, err
	}
	if int64(len(v4)) != m.V4Bytes || int64(len(v6)) != m.V6Bytes || gitBlobSHA(v4) != m.V4SHA || gitBlobSHA(v6) != m.V6SHA {
		return nil, fmt.Errorf("ip2region database size/checksum mismatch")
	}
	db := &ipRegionDatabase{manifest: m}
	var err error
	if db.v4, err = loadIPSearcher(v4, xdb.IPv4); err != nil {
		return nil, err
	}
	if db.v6, err = loadIPSearcher(v6, xdb.IPv6); err != nil {
		return nil, err
	}
	return db, nil
}

var bundledIPRegionDatabase = sync.OnceValues(func() (*ipRegionDatabase, error) {
	metadata, err := ipRegionAssets.ReadFile("geoassets/manifest.json")
	if err != nil {
		return nil, err
	}
	var m ipDatabaseManifest
	if err := json.Unmarshal(metadata, &m); err != nil {
		return nil, err
	}
	v4, err := ipRegionAssets.ReadFile("geoassets/ip2region_v4.xdb")
	if err != nil {
		return nil, err
	}
	v6, err := ipRegionAssets.ReadFile("geoassets/ip2region_v6.xdb")
	if err != nil {
		return nil, err
	}
	return loadIPRegionDatabase(m, v4, v6)
})

func (r *ipLocationResolver) setDatabaseStatus(source string) {
	m := r.database.manifest
	r.status.Source, r.status.Revision, r.status.DatabaseDate = source, m.Revision, m.Date
	r.status.Bytes = m.V4Bytes + m.V6Bytes
}

func (r *ipLocationResolver) loadDatabaseUpdate() error {
	if r.directory == "" {
		return nil
	}
	metadata, err := os.ReadFile(filepath.Join(r.directory, "current.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var m ipDatabaseManifest
	if err := json.Unmarshal(metadata, &m); err != nil {
		return err
	}
	if err := validateIPManifest(m); err != nil {
		return err
	}
	// A new plugin's newer bundled data must not be downgraded by an old update.
	if r.database != nil && m.Date.Before(r.database.manifest.Date) {
		return nil
	}
	v4, err := os.ReadFile(filepath.Join(r.directory, m.Revision, "ip2region_v4.xdb"))
	if err != nil {
		return err
	}
	v6, err := os.ReadFile(filepath.Join(r.directory, m.Revision, "ip2region_v6.xdb"))
	if err != nil {
		return err
	}
	db, err := loadIPRegionDatabase(m, v4, v6)
	if err != nil {
		return err
	}
	r.database = db
	r.setDatabaseStatus("downloaded")
	return nil
}

func (r *ipLocationResolver) databaseStatus() IPLocationDatabaseStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *ipLocationResolver) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "codex-carpool-ip2region")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ip2region update source returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("ip2region download exceeded size limit")
	}
	return b, err
}

func (r *ipLocationResolver) checkDatabase(ctx context.Context) (ipDatabaseManifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var m ipDatabaseManifest
	b, err := r.get(ctx, r.apiURL+"/commits?path=data&per_page=1", 1<<20)
	if err != nil {
		return m, err
	}
	var commits []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(b, &commits); err != nil || len(commits) == 0 || !validGitSHA(commits[0].SHA) {
		return m, fmt.Errorf("invalid ip2region revision response")
	}
	m.Revision, m.Date = commits[0].SHA, commits[0].Commit.Committer.Date
	// Pin both downloads to ONE immutable commit, not two moving master URLs.
	b, err = r.get(ctx, r.apiURL+"/contents/data?ref="+m.Revision, 1<<20)
	if err != nil {
		return m, err
	}
	var files []struct {
		Name string `json:"name"`
		SHA  string `json:"sha"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(b, &files); err != nil {
		return m, fmt.Errorf("invalid ip2region file metadata")
	}
	for _, file := range files {
		switch file.Name {
		case "ip2region_v4.xdb":
			m.V4SHA, m.V4Bytes = file.SHA, file.Size
		case "ip2region_v6.xdb":
			m.V6SHA, m.V6Bytes = file.SHA, file.Size
		}
	}
	if err := validateIPManifest(m); err != nil {
		return m, err
	}
	r.mu.Lock()
	now := r.now()
	r.status.LastChecked, r.status.LatestRevision = &now, m.Revision
	r.status.UpdateAvailable = r.database == nil || r.database.manifest.V4SHA != m.V4SHA || r.database.manifest.V6SHA != m.V6SHA
	r.status.LastError = ""
	r.mu.Unlock()
	return m, nil
}

// writeIPFile publishes only a complete file, including the manifest pointer.
func writeIPFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ip2region-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (r *ipLocationResolver) updateDatabase(ctx context.Context) error {
	m, err := r.checkDatabase(ctx)
	if err != nil {
		return err
	}
	if !r.databaseStatus().UpdateAvailable {
		return nil
	}
	v4, err := r.get(ctx, r.rawURL+"/"+m.Revision+"/data/ip2region_v4.xdb", m.V4Bytes)
	if err != nil {
		return err
	}
	v6, err := r.get(ctx, r.rawURL+"/"+m.Revision+"/data/ip2region_v6.xdb", m.V6Bytes)
	if err != nil {
		return err
	}
	db, err := loadIPRegionDatabase(m, v4, v6)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.directory == "" {
		return fmt.Errorf("ip2region update directory is not configured")
	}
	dir := filepath.Join(r.directory, m.Revision)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := writeIPFile(filepath.Join(dir, "ip2region_v4.xdb"), v4); err != nil {
		return err
	}
	if err := writeIPFile(filepath.Join(dir, "ip2region_v6.xdb"), v6); err != nil {
		return err
	}
	metadata, _ := json.Marshal(m)
	// Publish the on-disk pair BEFORE the in-memory pair. On failure/restart,
	// current.json still refers to the previous complete database snapshot.
	if err := writeIPFile(filepath.Join(r.directory, "current.json"), metadata); err != nil {
		return err
	}
	r.mu.Lock()
	r.database, r.cache = db, make(map[string]IPLocation)
	r.setDatabaseStatus("downloaded")
	r.status.UpdateAvailable = false
	r.mu.Unlock()
	return nil
}

func (engine *Engine) IPLocationDatabase() IPLocationDatabaseStatus {
	return engine.ipLocations.databaseStatus()
}

// Downloads run outside CPA's management-response deadline. The UI polls the
// status; neither closing that UI nor a lookup can expose a half-updated pair.
func (engine *Engine) RunIPLocationDatabaseUpdate(update bool) (IPLocationDatabaseStatus, error) {
	r := engine.ipLocations
	if !r.runMu.TryLock() {
		return r.databaseStatus(), fmt.Errorf("ip2region check/update already running")
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.runMu.Unlock()
		return r.databaseStatus(), fmt.Errorf("plugin is stopping")
	}
	r.status.Updating, r.status.LastError = true, ""
	status := r.status
	r.mu.Unlock()
	go func() {
		defer r.runMu.Unlock()
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Minute)
		defer cancel()
		var err error
		if update {
			err = r.updateDatabase(ctx)
		} else {
			_, err = r.checkDatabase(ctx)
		}
		level, event, message := "info", "ip2region_database_checked", "已检查 ip2region 数据库更新"
		if update {
			event, message = "ip2region_database_updated", "ip2region 数据库更新完成（或已为最新），IPv4 / IPv6 一致生效"
		}
		if err != nil {
			level, event, message = "warn", "ip2region_database_update_failed", "ip2region 检查/更新失败，保留原数据库："+err.Error()
		}
		engine.LogOperational(level, event, message, "", "")
		r.mu.Lock()
		r.status.Updating = false
		if err != nil {
			r.status.LastError = err.Error()
		}
		r.mu.Unlock()
	}()
	return status, nil
}

func (r *ipLocationResolver) close() {
	r.mu.Lock()
	r.closed = true
	r.cancel()
	r.mu.Unlock()
	r.runMu.Lock()
	r.runMu.Unlock()
}
