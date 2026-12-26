// Package export writes inspection reports as Excel-friendly CSV (UTF-8 with
// BOM) and as plain text. It is a Go port of services/export_report.py.
package export

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nvrstatus/internal/model"
)

// CSV formula-injection prefixes. Excel/WPS executes text cells starting with
// any of these strings; such cells are prefixed with a single quote.
var formulaPrefixes = []string{"=", "+", "-", "@", "\t", "\r"}

// ExportCSV writes the report as UTF-8 CSV with a BOM. The record header uses
// the same columns as Python's _row_values; deep reports add the two probe
// columns.
func ExportCSV(path string, r model.Report) error {
	var buf bytes.Buffer
	buf.WriteString("\xEF\xBB\xBF")
	w := csv.NewWriter(&buf)
	w.UseCRLF = true

	write := func(cells ...any) error {
		row := make([]string, len(cells))
		for i, cell := range cells {
			row[i] = safeCell(cell)
		}
		if err := w.Write(row); err != nil {
			return fmt.Errorf("写入 CSV 行失败: %w", err)
		}
		return nil
	}
	writeAll := func(rows [][]any) error {
		for _, row := range rows {
			if err := write(row...); err != nil {
				return err
			}
		}
		return nil
	}

	if err := writeAll([][]any{
		{"# NVR 巡检报告"},
		{"导出时间", time.Now().Format("2006-01-02 15:04:05")},
		{"设备名称", r.DeviceName},
		{"型号", r.Info["型号"]},
		{"固件", r.Info["固件版本"]},
		{"健康状态", r.Health.Status},
	}); err != nil {
		return err
	}
	if r.Error != "" {
		if err := write("错误信息", r.Error); err != nil {
			return err
		}
	}
	for i, warning := range r.Health.Warnings {
		if err := write(fmt.Sprintf("预警%d", i+1), warning); err != nil {
			return err
		}
	}
	if err := write(); err != nil {
		return err
	}
	if err := write("汇总项", "数值"); err != nil {
		return err
	}
	for _, item := range summaryRows(r) {
		if err := write(item[0], item[1]); err != nil {
			return err
		}
	}
	if err := write(); err != nil {
		return err
	}

	header := []any{"通道", "名称", "在线", "录像含音频", "落盘状态", "录像是否正常"}
	if r.DeepAVCheck {
		header = append(header, "视频抽检", "音频抽检")
	}
	if err := write(header...); err != nil {
		return err
	}
	for _, record := range r.Records {
		values := recordValues(record, r.DeepAVCheck)
		cells := make([]any, len(values))
		for i, value := range values {
			cells[i] = value
		}
		if err := write(cells...); err != nil {
			return err
		}
	}

	if r.DiskOverwrite.Label != "" || r.DiskOverwrite.Detail != "" || r.DiskOverwrite.Source != "" {
		if err := write(); err != nil {
			return err
		}
		if err := write("循环覆盖", orDefault(r.DiskOverwrite.Label, "未知")); err != nil {
			return err
		}
		if r.DiskOverwrite.Detail != "" {
			if err := write("循环覆盖说明", r.DiskOverwrite.Detail); err != nil {
				return err
			}
		}
		if r.DiskOverwrite.Source != "" {
			if err := write("循环覆盖来源", r.DiskOverwrite.Source); err != nil {
				return err
			}
		}
	} else if r.Health.Stats.OverwriteLabel != "" {
		if err := write(); err != nil {
			return err
		}
		if err := write("循环覆盖", r.Health.Stats.OverwriteLabel); err != nil {
			return err
		}
	}

	if len(r.Drives) > 0 {
		if err := write(); err != nil {
			return err
		}
		if err := write("硬盘", "状态", "使用率", "已用TB", "容量TB", "剩余TB"); err != nil {
			return err
		}
		for _, drive := range r.Drives {
			if err := write(drive.Name, drive.Status, drive.Usage, drive.UsedTB, drive.CapacityTB, drive.FreeTB); err != nil {
				return err
			}
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return fmt.Errorf("写入 CSV 失败: %w", err)
	}
	if err := writeFileAtomic(path, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("保存 CSV 文件失败: %w", err)
	}
	return nil
}

// ExportTXT writes a plain-text report: a free-form summary (synthesized from r
// when summary is empty), followed by the per-channel table.
func ExportTXT(path string, r model.Report, summary string) error {
	head := strings.TrimSpace(summary)
	if head == "" {
		head = buildDefaultTXTSummary(r)
	}
	lines := []string{head, "", "【通道明细】"}
	header := []string{"通道", "名称", "在线", "录像含音频", "落盘状态", "录像是否正常"}
	if r.DeepAVCheck {
		header = append(header, "视频抽检", "音频抽检")
	}
	lines = append(lines, strings.Join(header, "\t"))
	for _, record := range r.Records {
		vals := recordValues(record, r.DeepAVCheck)
		for i, v := range vals {
			vals[i] = sanitizeTSVCell(v)
		}
		lines = append(lines, strings.Join(vals, "\t"))
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := writeFileAtomic(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("写入 TXT 失败: %w", err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".nvr-export-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("同步文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭文件失败: %w", err)
	}
	if runtime.GOOS != "windows" && mode != 0 {
		if err := os.Chmod(tmpName, mode); err != nil {
			return fmt.Errorf("设置文件权限失败: %w", err)
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("替换文件失败: %w", err)
	}
	return nil
}

func buildDefaultTXTSummary(r model.Report) string {
	var b []string
	b = append(b, fmt.Sprintf("NVR 巡检报告 · %s (%s)", orDefault(r.DeviceName, "NVR"), orDefault(r.IP, "—")))
	b = append(b, fmt.Sprintf("导出时间: %s", time.Now().Format("2006-01-02 15:04:05")))
	if r.Info["型号"] != "" || r.Info["固件版本"] != "" {
		b = append(b, fmt.Sprintf("型号/固件: %s / %s", orDefault(r.Info["型号"], "—"), orDefault(r.Info["固件版本"], "—")))
	}
	b = append(b, fmt.Sprintf("健康状态: %s", orDefault(r.Health.Status, "未知")))
	if r.Error != "" {
		b = append(b, fmt.Sprintf("错误信息: %s", r.Error))
	}
	if len(r.Health.Warnings) > 0 {
		b = append(b, "预警信息:")
		for _, w := range r.Health.Warnings {
			b = append(b, "  - "+w)
		}
	}
	if len(r.Drives) > 0 {
		b = append(b, fmt.Sprintf("硬盘 (%d 块, 循环覆盖: %s):", len(r.Drives), orDefault(r.DiskOverwrite.Label, "未知")))
		for _, d := range r.Drives {
			b = append(b, fmt.Sprintf("  - %s %s %sTB 使用率 %s 状态 %s", d.Name, d.Type, d.CapacityTB, d.Usage, d.Status))
		}
	}
	return strings.Join(b, "\n")
}

func sanitizeTSVCell(s string) string {
	return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s)
}

// summaryRows returns the ordered 汇总项 rows, using the same friendly labels
// as the Python exporter.
func summaryRows(r model.Report) [][2]any {
	stats := r.Health.Stats
	items := []struct {
		key   string
		value any
	}{
		{"摄像头总数", stats.CameraTotal},
		{"摄像头在线", stats.Online},
		{"摄像头离线", stats.Offline},
		{"计划已配置", stats.PlanConfigured},
		{"计划未配置", stats.PlanMissing},
		{"录像正常", stats.RecordingOK},
		{"录像异常", stats.RecordingBad},
		{"录像未知", stats.RecordingUnknown},
		{"含音频", stats.HasAudio},
		{"不含音频", stats.NoAudio},
		{"落盘正常", stats.DiskOK},
		{"落盘异常", stats.DiskBad},
		{"落盘未知", stats.DiskUnknown},
		{"硬盘使用率未知", stats.DiskUsageUnknown},
		{"视频抽检正常", stats.VideoProbeOK},
		{"视频抽检异常", stats.VideoProbeBad},
		{"音频抽检正常", stats.AudioProbeOK},
		{"音频抽检异常", stats.AudioProbeBad},
		{"音频抽检警告", stats.AudioProbeWarn},
		{"音频抽检未知", stats.AudioProbeUnknown},
	}
	labels := map[string]string{
		"落盘正常": "近期有录像",
		"落盘异常": "近期无录像",
		"落盘未知": "近期录像未知",
	}
	rows := make([][2]any, 0, len(items))
	for _, item := range items {
		label := item.key
		if friendly, ok := labels[label]; ok {
			label = friendly
		}
		rows = append(rows, [2]any{label, item.value})
	}
	return rows
}

// recordValues renders one record into the Python _row_values column order.
func recordValues(r model.Record, deep bool) []string {
	row := []string{
		r.Channel,
		r.Name,
		formatOnline(r.Online),
		formatBool(r.HasAudio),
		formatStatus(r.DiskStatus),
		formatStatus(r.RecordingOK),
	}
	if deep {
		row = append(row, formatStatus(r.VideoProbe), formatStatus(r.AudioProbe))
	}
	return row
}

func formatOnline(value string) string {
	switch value {
	case "true":
		return "是"
	case "false":
		return "否"
	default:
		return "—"
	}
}

func formatBool(value *bool) string {
	if value == nil {
		return "—"
	}
	if *value {
		return "是"
	}
	return "否"
}

func formatStatus(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

// safeCell escapes CSV formula injection: text beginning with = + - @ TAB or
// CR gets a leading apostrophe. Non-string values (numbers etc.) are passed
// through unchanged, matching the Python implementation.
func safeCell(value any) string {
	text, ok := value.(string)
	if !ok {
		return fmt.Sprint(value)
	}
	trimmed := strings.TrimLeft(text, " \t\r\n")
	for _, prefix := range formulaPrefixes {
		if strings.HasPrefix(text, prefix) || strings.HasPrefix(trimmed, prefix) {
			return "'" + text
		}
	}
	return text
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
