// Package history archives inspection reports as JSON files and lists them for
// the GUI/CLI. It is a Go port of services/history.py, with the history
// directory rooted at <app data>/reports (same as the Python app).
package history

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nvrstatus/internal/config"
	"nvrstatus/internal/model"
	"nvrstatus/internal/util"
)

// MaxReports is the maximum number of archived reports kept on disk. Older
// files are pruned first.
var MaxReports = 500

var saveMu sync.Mutex

// dataDir is indirected so tests can redirect the archive without touching the
// real user data directory.
var dataDir = config.AppDataDir

// Dir returns the history directory, creating it if needed.
func Dir() string {
	path := filepath.Join(dataDir(), "reports")
	_ = os.MkdirAll(path, 0o755)
	return path
}

// ReportMeta is one row of the history listing.
type ReportMeta struct {
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	ModTime    time.Time `json:"mod_time"`
	DeviceName string    `json:"device_name"`
	IP         string    `json:"ip"`
	Health     string    `json:"health"`
	Channels   int       `json:"channels"`
}

// archivedReport is the on-disk representation: the report plus the two
// bookkeeping fields the Python version added.
type archivedReport struct {
	model.Report
	SavedAt string `json:"saved_at"`
	File    string `json:"_file"`
}

// SaveReport archives one report and returns the file path. Filenames follow
// the Python app: <timestamp>_<device>.json, with a numeric suffix on collision.
func SaveReport(r model.Report) (string, error) {
	dir := filepath.Join(dataDir(), "reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建历史报告目录失败: %w", err)
	}

	device := strings.TrimSpace(r.DeviceName)
	if device == "" {
		device = "NVR"
	}
	device = util.SafeFilename(device, 60)

	saveMu.Lock()
	defer saveMu.Unlock()

	now := time.Now()
	stamp := now.Format("20060102_150405")
	base := fmt.Sprintf("%s_%s", stamp, device)
	path := filepath.Join(dir, base+".json")
	for n := 1; ; n++ {
		if _, err := os.Stat(path); err != nil {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s_%d.json", base, n))
	}

	payload := archivedReport{
		Report:  r,
		SavedAt: now.Format("2006-01-02 15:04:05"),
		File:    filepath.Base(path),
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化巡检报告失败: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".report-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建临时巡检报告失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("写入巡检报告失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("同步巡检报告失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("关闭巡检报告失败: %w", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpName, 0o600); err != nil {
			return "", fmt.Errorf("设置巡检报告权限失败: %w", err)
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("保存巡检报告失败: %w", err)
	}
	prune(dir)
	return path, nil
}

// ListReports returns report metadata newest-first. Corrupt or unreadable
// files are skipped.
func ListReports() ([]ReportMeta, error) {
	dir := Dir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取历史报告目录失败: %w", err)
	}
	metas := make([]ReportMeta, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		meta, err := parseReportMetaFile(path)
		if err != nil {
			continue
		}
		meta.Path = path
		meta.Name = entry.Name()
		meta.ModTime = info.ModTime()
		if meta.Health == "" {
			meta.Health = "未知"
		}
		metas = append(metas, meta)
	}
	sort.Slice(metas, func(i, j int) bool {
		if metas[i].ModTime.Equal(metas[j].ModTime) {
			return compareReportNamesDesc(metas[i].Name, metas[j].Name)
		}
		return metas[i].ModTime.After(metas[j].ModTime)
	})
	return metas, nil
}

// parseReportMetaFile streams just the metadata fields out of an archived JSON
// report without allocating the records/cameras/drives arrays.
func parseReportMetaFile(path string) (ReportMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return ReportMeta{}, err
	}
	defer f.Close()

	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil {
		return ReportMeta{}, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return ReportMeta{}, fmt.Errorf("expected object start")
	}

	var meta ReportMeta
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return ReportMeta{}, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return ReportMeta{}, fmt.Errorf("expected string key")
		}
		switch key {
		case "device_name":
			if err := dec.Decode(&meta.DeviceName); err != nil {
				return ReportMeta{}, err
			}
		case "ip":
			if err := dec.Decode(&meta.IP); err != nil {
				return ReportMeta{}, err
			}
		case "health":
			var h struct {
				Status string `json:"健康状态"`
			}
			if err := dec.Decode(&h); err != nil {
				return ReportMeta{}, err
			}
			meta.Health = h.Status
		case "records":
			n, err := countJSONArray(dec)
			if err != nil {
				return ReportMeta{}, err
			}
			meta.Channels = n
		default:
			if err := skipJSONValue(dec); err != nil {
				return ReportMeta{}, err
			}
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return ReportMeta{}, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return ReportMeta{}, fmt.Errorf("expected object end")
	}
	if _, err := dec.Token(); err != io.EOF {
		return ReportMeta{}, fmt.Errorf("unexpected trailing token")
	}
	return meta, nil
}

func countJSONArray(dec *json.Decoder) (int, error) {
	tok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if tok == nil {
		return 0, nil
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return 0, fmt.Errorf("expected array start")
	}
	count := 0
	for dec.More() {
		if err := skipJSONValue(dec); err != nil {
			return 0, err
		}
		count++
	}
	endTok, err := dec.Token()
	if err != nil {
		return 0, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != ']' {
		return 0, fmt.Errorf("expected array end")
	}
	return count, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := t.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	_ = delim
	return nil
}

// compareReportNamesDesc orders same-second report filenames newest-first,
// treating an optional trailing _<number> collision suffix numerically so
// `_10.json` sorts ahead of `_2.json` and `_1.json` ahead of the unsuffixed file.
func compareReportNamesDesc(a, b string) bool {
	pa, na := splitReportSuffix(a)
	pb, nb := splitReportSuffix(b)
	if pa == pb && na != nb {
		return na > nb
	}
	return a > b
}

func splitReportSuffix(name string) (base string, suffix int) {
	ext := filepath.Ext(name)
	stem := name
	if strings.EqualFold(ext, ".json") {
		stem = name[:len(name)-len(ext)]
	}
	idx := strings.LastIndexByte(stem, '_')
	if idx > 0 && idx+1 < len(stem) {
		if n, err := strconv.Atoi(stem[idx+1:]); err == nil && n >= 0 {
			return stem[:idx], n
		}
	}
	return stem, 0
}

// LoadReport reads one archived report. Missing or corrupt files return an
// error.
func LoadReport(path string) (*model.Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取历史报告失败: %w", err)
	}
	var report model.Report
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("解析历史报告失败: %w", err)
	}
	return &report, nil
}

// prune deletes the oldest .json files until at most MaxReports remain.
func prune(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type file struct {
		path    string
		modTime time.Time
	}
	files := make([]file, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, file{path: filepath.Join(dir, entry.Name()), modTime: info.ModTime()})
	}
	if MaxReports <= 0 || len(files) <= MaxReports {
		return
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path < files[j].path
		}
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, old := range files[:len(files)-MaxReports] {
		_ = os.Remove(old.path)
	}
}
