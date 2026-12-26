// Package monitor holds the latest site scan and exposes it as JSON and
// Prometheus metrics. It is used by the headless nvr-agent command.
package monitor

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nvrstatus/internal/model"
	"nvrstatus/internal/util"
)

// Snapshot is a consistent view of the latest scan.
type Snapshot struct {
	ScannedAt time.Time      `json:"scanned_at"`
	Duration  float64        `json:"duration_seconds"`
	Reports   []model.Report `json:"reports"`
}

// Monitor stores the latest reports and their scan metadata.
type Monitor struct {
	mu       sync.RWMutex
	snapshot Snapshot
}

// New returns an empty monitor.
func New() *Monitor { return &Monitor{} }

// Update replaces the latest snapshot.
func (m *Monitor) Update(reports []model.Report, duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snapshot = Snapshot{
		ScannedAt: time.Now(),
		Duration:  duration.Seconds(),
		Reports:   append([]model.Report(nil), reports...),
	}
}

// Snapshot returns a copy of the latest scan.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := m.snapshot
	out.Reports = append([]model.Report(nil), m.snapshot.Reports...)
	return out
}

// Healthy reports false when any device failed or is in 严重 health.
func (s Snapshot) Healthy() bool {
	if len(s.Reports) == 0 {
		return false
	}
	for _, r := range s.Reports {
		if r.Error != "" || r.Health.Status == "严重" {
			return false
		}
	}
	return true
}

// Metrics renders the latest scan in Prometheus text exposition format.
func (s Snapshot) Metrics() string {
	deviceLabels := dedupeDeviceLabels(s.Reports)

	var b strings.Builder
	b.WriteString("# HELP nvr_scan_timestamp_seconds Unix time of the latest scan.\n")
	b.WriteString("# TYPE nvr_scan_timestamp_seconds gauge\n")
	var ts float64
	if !s.ScannedAt.IsZero() {
		ts = float64(s.ScannedAt.Unix())
	}
	fmt.Fprintf(&b, "nvr_scan_timestamp_seconds %.0f\n", ts)
	b.WriteString("# HELP nvr_scan_duration_seconds Duration of the latest scan.\n")
	b.WriteString("# TYPE nvr_scan_duration_seconds gauge\n")
	fmt.Fprintf(&b, "nvr_scan_duration_seconds %.3f\n", s.Duration)
	b.WriteString("# HELP nvr_up Whether the device responded (1) or failed (0).\n")
	b.WriteString("# TYPE nvr_up gauge\n")
	for i, r := range s.Reports {
		up := 1
		if r.Error != "" {
			up = 0
		}
		fmt.Fprintf(&b, "nvr_up{device=%s,ip=%s} %d\n", deviceLabels[i], label(r.IP), up)
	}
	b.WriteString("# HELP nvr_health_status Device health verdict as a one-hot gauge.\n")
	b.WriteString("# TYPE nvr_health_status gauge\n")
	for i, r := range s.Reports {
		status := r.Health.Status
		if status == "" {
			status = "未知"
		}
		fmt.Fprintf(&b, "nvr_health_status{device=%s,ip=%s,status=%s} 1\n",
			deviceLabels[i], label(r.IP), label(status))
	}
	b.WriteString("# HELP nvr_cameras_total Configured camera channels.\n")
	b.WriteString("# TYPE nvr_cameras_total gauge\n")
	for i, r := range s.Reports {
		fmt.Fprintf(&b, "nvr_cameras_total{device=%s,ip=%s} %d\n",
			deviceLabels[i], label(r.IP), r.Health.Stats.CameraTotal)
	}
	b.WriteString("# HELP nvr_cameras_online Camera channels online.\n")
	b.WriteString("# TYPE nvr_cameras_online gauge\n")
	for i, r := range s.Reports {
		fmt.Fprintf(&b, "nvr_cameras_online{device=%s,ip=%s} %d\n",
			deviceLabels[i], label(r.IP), r.Health.Stats.Online)
	}
	b.WriteString("# HELP nvr_channels_total Recording channels.\n")
	b.WriteString("# TYPE nvr_channels_total gauge\n")
	for i, r := range s.Reports {
		fmt.Fprintf(&b, "nvr_channels_total{device=%s,ip=%s} %d\n",
			deviceLabels[i], label(r.IP), r.Health.Stats.ChannelTotal)
	}
	b.WriteString("# HELP nvr_disk_usage_percent Disk usage by drive.\n")
	b.WriteString("# TYPE nvr_disk_usage_percent gauge\n")
	var unknown strings.Builder
	for i, r := range s.Reports {
		usedDrives := make(map[string]bool, len(r.Drives))
		for _, d := range r.Drives {
			driveLabel := uniqueLabel(usedDrives, d.Name)
			pct, ok := util.ParsePercent(d.Usage)
			if !ok {
				// Never report an unparsable usage as 0%: that reads as "empty
				// disk". Expose it as an explicit unknown instead.
				fmt.Fprintf(&unknown, "nvr_disk_usage_unknown{device=%s,ip=%s,drive=%s} 1\n",
					deviceLabels[i], label(r.IP), driveLabel)
				continue
			}
			fmt.Fprintf(&b, "nvr_disk_usage_percent{device=%s,ip=%s,drive=%s} %.1f\n",
				deviceLabels[i], label(r.IP), driveLabel, pct)
		}
	}
	b.WriteString("# HELP nvr_audio_probe_warnings Audio probe warnings.\n")
	b.WriteString("# TYPE nvr_audio_probe_warnings gauge\n")
	for i, r := range s.Reports {
		fmt.Fprintf(&b, "nvr_audio_probe_warnings{device=%s,ip=%s} %d\n",
			deviceLabels[i], label(r.IP), r.Health.Stats.AudioProbeWarn)
	}
	if unknown.Len() > 0 {
		b.WriteString("# HELP nvr_disk_usage_unknown Drives whose usage string could not be parsed.\n")
		b.WriteString("# TYPE nvr_disk_usage_unknown gauge\n")
		b.WriteString(unknown.String())
	}
	return b.String()
}

// dedupeDeviceLabels returns Prometheus-escaped device labels unique per IP.
func dedupeDeviceLabels(reports []model.Report) []string {
	out := make([]string, len(reports))
	used := make(map[string]bool, len(reports))
	for i, r := range reports {
		ipLabel := label(r.IP)
		cand := label(r.DeviceName)
		key := cand + "\x00" + ipLabel
		if !used[key] {
			used[key] = true
			out[i] = cand
			continue
		}
		for n := 2; ; n++ {
			cand = label(fmt.Sprintf("%s#%d", r.DeviceName, n))
			key = cand + "\x00" + ipLabel
			if !used[key] {
				used[key] = true
				out[i] = cand
				break
			}
		}
	}
	return out
}

// uniqueLabel returns a Prometheus-escaped label value not yet present in used.
func uniqueLabel(used map[string]bool, base string) string {
	cand := label(base)
	if !used[cand] {
		used[cand] = true
		return cand
	}
	for n := 2; ; n++ {
		cand = label(fmt.Sprintf("%s#%d", base, n))
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
}

// label renders a Prometheus label value. %q is not equivalent: the exposition
// format only allows \\, \" and \n, so Go's \t, \x00, \u... escapes would make
// the whole scrape fail. Control characters are dropped instead.
func label(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			// dropped: CR is not legal in a label value and would break parsing
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// SortedReports returns reports sorted by device name for stable output.
func (s Snapshot) SortedReports() []model.Report {
	out := append([]model.Report(nil), s.Reports...)
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceName < out[j].DeviceName })
	return out
}
