package report

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"nvrstatus/internal/model"
)

func sampleReport() model.Report {
	yes := true
	no := false
	return model.Report{
		DeviceName: "NVR-A",
		IP:         "192.0.2.10",
		Info:       map[string]string{"型号": "DS-7608", "固件版本": "4.0", "设备名称": "NVR-A"},
		SysStatus:  map[string]string{"运行时长": "3 天", "内存使用率": "40%"},
		Health: model.HealthSummary{
			Status:   model.StatusWarn,
			Warnings: []string{"通道 3 近期无录像"},
			Stats: model.HealthStats{
				ChannelTotal: 2, Online: 1, Offline: 1, CameraTotal: 2,
				PlanConfigured: 2, RecordingOK: 1, RecordingBad: 1,
				DiskOK: 1, DiskChecked: true,
			},
		},
		Cameras: []model.Camera{{ID: "1", Name: "前门", Online: "true"}, {ID: "2", Name: "后门", Online: "false"}},
		Records: []model.Record{
			{Channel: "1", Name: "前门", Online: "true", RecordingEnabled: &yes, HasAudio: &yes,
				RecordingMode: "连续录像", DiskStatus: model.StatusOK, DiskDetail: "近期有录像", RecordingOK: model.StatusOK},
			{Channel: "2", Name: "后门", Online: "false", RecordingEnabled: &yes, HasAudio: &no,
				RecordingMode: "移动侦测", DiskStatus: model.StatusBad, DiskDetail: "近60分钟无录像片段", RecordingOK: model.StatusBad},
		},
		Drives:          []model.Drive{{Name: "hdd1", CapacityTB: "10.0", UsedTB: "9.8", FreeTB: "0.2", Usage: "98.0%", Status: "ok"}},
		DiskOverwrite:   model.DiskOverwrite{Label: "已开启"},
		LookbackMinutes: 60,
		AVSeconds:       6,
		AVWorkers:       2,
	}
}

func TestRenderDevice(t *testing.T) {
	var buf bytes.Buffer
	r := sampleReport()
	RenderDevice(&buf, &r, true)
	out := buf.String()
	for _, want := range []string{"NVR-A", "警告", "DS-7608", "前门", "后门", "近期无录像", "98.0%", "循环覆盖: 已开启"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
}

func TestRenderSite(t *testing.T) {
	var buf bytes.Buffer
	reports := []model.Report{sampleReport()}
	RenderAll(&buf, reports, false)
	out := buf.String()
	for _, want := range []string{"NVR 站点巡检", "1/1 台成功", "完成: 1/1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
}

func TestRenderErrorReport(t *testing.T) {
	var buf bytes.Buffer
	r := model.Report{DeviceName: "bad", Error: "无法获取设备信息"}
	RenderDevice(&buf, &r, false)
	if !strings.Contains(buf.String(), "连接失败") || !strings.Contains(buf.String(), "无法获取设备信息") {
		t.Fatalf("unexpected: %s", buf.String())
	}
}

func TestRenderDiskUsageUnknownIsNotGreen(t *testing.T) {
	var buf bytes.Buffer
	r := sampleReport()
	r.Health.Stats.DiskUsageUnknown = 1
	r.Drives[0].Usage = "未知"
	RenderDevice(&buf, &r, false)
	out := buf.String()
	if !strings.Contains(out, "使用率未确认 1 块") {
		t.Fatalf("missing unknown usage note:\n%s", out)
	}
	if strings.Contains(out, "硬盘\t正常") {
		t.Fatalf("disk row says 正常 while usage is unknown:\n%s", out)
	}
}

func TestRenderSiteWorstStatus(t *testing.T) {
	good := sampleReport()
	good.Health.Status = "良好"
	good.Health.Warnings = nil

	var buf bytes.Buffer
	RenderSite(&buf, []model.Report{good})
	if !strings.Contains(buf.String(), "✓ 良好") {
		t.Fatalf("all-good site should show ✓ 良好, got:\n%s", buf.String())
	}

	warn := sampleReport()
	warn.Health.Status = "警告"
	buf.Reset()
	RenderSite(&buf, []model.Report{good, warn})
	if !strings.Contains(buf.String(), "! 警告") {
		t.Fatalf("site with warning should show ! 警告, got:\n%s", buf.String())
	}
}

func TestUsageBarAndParseFloatRejectNaNInf(t *testing.T) {
	if got := parseFloat("NaN"); got != 0 {
		t.Fatalf("parseFloat(NaN) = %v, want 0", got)
	}
	if got := parseFloat("Inf"); got != 0 {
		t.Fatalf("parseFloat(Inf) = %v, want 0", got)
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5, 150} {
		bar := usageBar(v, 10)
		if bar == "" {
			t.Fatalf("usageBar(%v) returned empty", v)
		}
	}
}

func TestIsProblemExcludesSkipped(t *testing.T) {
	r := model.Record{
		Channel:     "1",
		Online:      "true",
		DiskStatus:  model.StatusSkip,
		RecordingOK: model.StatusSkip,
	}
	if isProblem(r, false) {
		t.Fatal("skipped channel (--no-search) should not be flagged as a problem")
	}
}

func TestDriveStatusAndFirstWarningBullet(t *testing.T) {
	if got := driveStatus("normal"); got != "正常" {
		t.Fatalf("driveStatus(normal) = %q, want 正常", got)
	}
	for _, s := range []string{"", "unknown", "未知"} {
		if got := driveStatus(s); got != "未知" {
			t.Fatalf("driveStatus(%q) = %q, want 未知", s, got)
		}
	}

	r := sampleReport()
	r.Drives[0].Status = "normal"
	r.Drives[0].UsedTB = "5.0"
	r.Drives[0].FreeTB = "5.0"
	r.Drives[0].Usage = "50.0%"
	r.Health.Warnings = []string{"第一条预警", "第二条预警"}
	var buf bytes.Buffer
	RenderSite(&buf, []model.Report{r})
	if !strings.Contains(buf.String(), "主要风险   • ") {
		t.Fatalf("first warning missing bullet:\n%s", buf.String())
	}

	buf.Reset()
	RenderDevice(&buf, &r, false)
	if !hasCheckRow(buf.String(), "硬盘", "正常") {
		t.Fatalf("normal drive status should yield 正常:\n%s", buf.String())
	}

	r.Drives[0].Status = "unknown"
	buf.Reset()
	RenderDevice(&buf, &r, false)
	if !hasCheckRow(buf.String(), "硬盘", "未知") {
		t.Fatalf("unknown drive status should yield 未知:\n%s", buf.String())
	}
}

func hasCheckRow(out, label, verdict string) bool {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == label && fields[1] == verdict {
			return true
		}
	}
	return false
}
