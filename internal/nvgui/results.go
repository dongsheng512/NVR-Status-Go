package nvgui

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nvrstatus/internal/model"
	"nvrstatus/internal/util"
)

func (a *App) content() {
	c := ui.Current()
	bar := c.TitleBar()

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Gap(8),
		s.Background(s.Palette.Background),
		s.Dynamic(func() s.Attr {
			b := bar.Get()
			top := float32(10)
			if b.Right > 0 {
				top = b.Height + 6
			}
			return s.Padding(top, 18, 18, 18)
		}),
	).Children(func() {
		a.resultHeader()
		ui.Show(func() bool { return a.report.Get() == nil }, a.emptyState, func() {
			ui.Show(func() bool {
				r := a.report.Get()
				return r != nil && r.Error != ""
			}, a.errorState, func() {
				a.warnSection()
				a.diffSection()
				a.metrics()
				a.channelTable()
				a.drivesSection()
			})
		})
	})
	a.detailModal()
}

func (a *App) resultHeader() {
	c := ui.Current()
	ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Column().Style(s.Gap(1), s.Grow(1)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					if r := a.report.Get(); r != nil {
						return r.DeviceName
					}
					return "NVR 巡检"
				}).Style(s.FontSize(19), s.FontWeight(s.Bold))
				ui.Show(func() bool { return a.report.Get() != nil }, func() {
					ui.Text(func() string {
						if r := a.report.Get(); r != nil {
							return "● " + r.Health.Status
						}
						return ""
					}).Style(
						s.FontSize(11),
						s.Dynamic(func() s.Attr {
							if r := a.report.Get(); r != nil {
								return s.TextColor(statusColor(r.Health.Status))
							}
							return s.TextColor(s.Palette.TextMuted)
						}),
					)
				})
			})

			ui.Text(func() string {
				r := a.report.Get()
				if r == nil {
					return "选择设备后开始巡检"
				}
				var sub string
				if r.Error != "" {
					sub = fmt.Sprintf("%s · 连接失败", r.IP)
				} else {
					parts := []string{r.IP}
					if m := strings.TrimSpace(r.Info["型号"]); m != "" {
						parts = append(parts, m)
					}
					if fw := strings.TrimSpace(r.Info["固件版本"]); fw != "" {
						parts = append(parts, "固件 "+fw)
					}
					if up := strings.TrimSpace(r.SysStatus["运行时长"]); up != "" {
						parts = append(parts, "运行 "+up)
					}
					if mem := strings.TrimSpace(r.SysStatus["内存使用率"]); mem != "" {
						parts = append(parts, "内存 "+mem)
					}
					sub = strings.Join(parts, " · ")
				}
				reps := a.reports.Get()
				if len(reps) > 1 {
					ok := 0
					for _, item := range reps {
						if item.Error == "" {
							ok++
						}
					}
					sub = fmt.Sprintf("%d/%d 台成功 · %s", ok, len(reps), sub)
				}
				return sub
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})

		ui.Show(func() bool { return len(a.reports.Get()) > 1 }, func() {
			ui.Button(func() string {
				if v := a.resultDevice.Get(); v != "" {
					return v + "  ▾"
				}
				return "切换设备  ▾"
			}).Label("报告设备").Style(s.Width(180)).Menu(func(m *ui.Menu) {
				reps := a.reports.Peek()
				cur := a.resultDevice.Peek()
				for _, r := range reps {
					lbl := reportChoiceLabel(r, reps)
					m.Item(lbl).Checked(lbl == cur).OnClick(func() {
						a.selectReport(lbl)
					})
				}
			})
		})

		ui.Show(func() bool { return a.report.Get() != nil }, func() {
			ui.Button("导出").Menu(func(m *ui.Menu) {
				m.Item("CSV…").OnClick(a.exportCurrentCSV)
				m.Item("TXT…").OnClick(a.exportCurrentTXT)
			})
		})

		ui.Show(func() bool {
			r := a.report.Get()
			return r != nil && r.AVSaveDir != ""
		}, func() {
			ui.Button("样片目录").OnClick(func() {
				if r := a.report.Peek(); r != nil && r.AVSaveDir != "" {
					c.OpenURL(fileURL(r.AVSaveDir))
				}
			})
		})
	})
}

func reportChoiceLabel(r model.Report, all []model.Report) string {
	dups := 0
	for _, other := range all {
		if other.DeviceName == r.DeviceName {
			dups++
		}
	}
	if dups > 1 && r.IP != "" {
		return fmt.Sprintf("%s (%s)", r.DeviceName, r.IP)
	}
	return r.DeviceName
}

func (a *App) selectReport(label string) {
	reps := a.reports.Peek()
	for i := range reps {
		if reportChoiceLabel(reps[i], reps) == label || reps[i].DeviceName == label {
			rep := reps[i]
			a.warnExpanded.Set(false)
			a.report.Set(&rep)
			a.resultDevice.Set(reportChoiceLabel(rep, reps))
			if m := a.diffs.Peek(); m != nil {
				a.diff.Set(m[rep.IP])
			} else {
				a.diff.Set(nil)
			}
			a.selectedRecKey.Set("")
			return
		}
	}
}

func (a *App) errorState() {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
		ui.Text("巡检失败").Style(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(s.Palette.Danger))
		ui.Text(func() string {
			if r := a.report.Get(); r != nil {
				return r.Error
			}
			return ""
		}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Text("请检查设备 IP、账号密码与网络连通性").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		ui.PrimaryButton("重试").OnClick(a.startScan)
	})
}

func (a *App) emptyState() {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
		ui.Text("还没有巡检结果").Style(s.FontSize(17), s.FontWeight(s.Bold))
		ui.Text("在左侧切换巡检设备并点击「开始巡检」").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		if a.ffmpegAvailable() {
			ui.Text("深度抽检可用（已找到 ffmpeg/ffprobe）").Style(s.FontSize(11), s.TextColor(s.Palette.Success))
		} else {
			ui.Text("未找到 ffmpeg/ffprobe：深度抽检将自动降级").Style(s.FontSize(11), s.TextColor(s.Palette.Warning))
		}
	})
}

type noticeItem struct {
	text  string
	color s.Color
}

func collectNotices(r *model.Report) (title string, hasAlarms bool, items []noticeItem) {
	if r == nil {
		return "", false, nil
	}
	warns := r.Health.Warnings
	alarms := r.Alarms
	total := len(warns) + len(alarms)
	if total == 0 {
		return "", false, nil
	}
	items = make([]noticeItem, 0, total)
	for _, al := range alarms {
		desc := strings.TrimSpace(strings.Join(nonEmpty(al.Type, al.Disk, al.Description), " · "))
		if desc == "" {
			desc = "设备活动报警"
		}
		items = append(items, noticeItem{text: "[报警] " + desc, color: s.Palette.Danger})
	}
	for _, w := range warns {
		items = append(items, noticeItem{text: w, color: s.Palette.Warning})
	}
	hasAlarms = len(alarms) > 0
	if hasAlarms {
		if len(warns) > 0 {
			title = fmt.Sprintf("活动报警 %d 条 · 预警 %d 条", len(alarms), len(warns))
		} else {
			title = fmt.Sprintf("活动报警 %d 条", len(alarms))
		}
	} else {
		title = fmt.Sprintf("预警 %d 条", len(warns))
	}
	return title, hasAlarms, items
}

type noticeSummary struct {
	title     string
	hasAlarms bool
	items     []noticeItem
}

func (a *App) warnSection() {
	notices := ui.NewMemoFunc(func() noticeSummary {
		title, hasAlarms, items := collectNotices(a.report.Get())
		return noticeSummary{title: title, hasAlarms: hasAlarms, items: items}
	}, nil)

	ui.Show(func() bool {
		return len(notices.Get().items) > 0
	}, func() {
		ui.Column().Style(
			s.Padding(10),
			s.Gap(4),
			s.Radius(8),
			s.Dynamic(func() s.Attr {
				if notices.Get().hasAlarms {
					return s.Background(s.Palette.Danger.Alpha(0.10))
				}
				return s.Background(s.Palette.Warning.Alpha(0.12))
			}),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					return notices.Get().title
				}).Style(
					s.FontSize(12),
					s.FontWeight(s.Bold),
					s.Dynamic(func() s.Attr {
						if notices.Get().hasAlarms {
							return s.TextColor(s.Palette.Danger)
						}
						return s.TextColor(s.Palette.Warning)
					}),
				)
				ui.Spacer()
				ui.Show(func() bool {
					return len(notices.Get().items) > 2
				}, func() {
					ui.Button(func() string {
						n := len(notices.Get().items)
						if a.warnExpanded.Get() {
							return "收起"
						}
						return fmt.Sprintf("展开全部 (%d)", n)
					}).Style(s.FontSize(10)).OnClick(func() {
						a.warnExpanded.Set(!a.warnExpanded.Peek())
					})
				})
			})

			ui.Dynamic(func() {
				items := notices.Get().items
				if len(items) == 0 {
					return
				}
				expanded := a.warnExpanded.Get()
				shown := items
				if !expanded && len(shown) > 2 {
					shown = shown[:2]
				}
				ui.RichText(func() {
					for i, it := range shown {
						if i > 0 {
							ui.Text("\n")
						}
						ui.Text("• " + it.text).Style(s.TextColor(it.color))
					}
				}).Style(s.FontSize(11))
				if !expanded && len(items) > 2 {
					ui.Text(fmt.Sprintf("…另有 %d 条", len(items)-2)).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
				}
			})
		})
	})
}

func nonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if str := strings.TrimSpace(p); str != "" {
			out = append(out, str)
		}
	}
	return out
}

func (a *App) diffSection() {
	ui.Show(func() bool { return a.diff.Get() != nil }, func() {
		ui.Column().Style(
			s.Padding(8, 10),
			s.Gap(2),
			s.Radius(6),
			s.Background(s.Palette.Surface),
		).Children(func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				ui.Text("与上次相比").Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if d := a.diff.Get(); d != nil {
						return d.Summary()
					}
					return ""
				}).Style(
					s.FontSize(10),
					s.Dynamic(func() s.Attr {
						if d := a.diff.Get(); d != nil {
							return s.TextColor(statusColor(d.HealthAfter))
						}
						return s.TextColor(s.Palette.TextMuted)
					}),
				)
			})
			ui.Show(func() bool {
				d := a.diff.Get()
				return d != nil && len(d.NewIssues) > 0
			}, func() {
				ui.Text(func() string {
					if d := a.diff.Get(); d != nil {
						return "新增: " + strings.Join(d.NewIssues, "；")
					}
					return ""
				}).Style(s.FontSize(9), s.TextColor(s.Palette.Danger), s.SingleLine(true))
			})
			ui.Show(func() bool {
				d := a.diff.Get()
				return d != nil && len(d.Resolved) > 0
			}, func() {
				ui.Text(func() string {
					if d := a.diff.Get(); d != nil {
						return "恢复: " + strings.Join(d.Resolved, "；")
					}
					return ""
				}).Style(s.FontSize(9), s.TextColor(s.Palette.Success), s.SingleLine(true))
			})
		})
	})
}

func (a *App) metrics() {
	ui.Row().Style(s.Gap(8)).Children(func() {
		a.metricCard("摄像头在线",
			func() string {
				r := a.report.Get()
				if r == nil {
					return "—"
				}
				st := r.Health.Stats
				return fmt.Sprintf("%d/%d", st.Online, st.CameraTotal)
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return ""
				}
				st := r.Health.Stats
				return joinNonZero("离线", st.Offline, "未确认", st.Unconfirmed, "检测异常", st.DetectBad)
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return "未知"
				}
				return toneForCount(r.Health.Stats.Offline)
			},
		)
		a.metricCard("录像",
			func() string {
				r := a.report.Get()
				if r == nil {
					return "—"
				}
				st := r.Health.Stats
				return fmt.Sprintf("%d/%d", st.RecordingOK, st.ChannelTotal)
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return ""
				}
				st := r.Health.Stats
				return joinNonZero("异常", st.RecordingBad, "未知", st.RecordingUnknown, "跳过", st.RecordingSkip)
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return "未知"
				}
				return toneForCount(r.Health.Stats.RecordingBad)
			},
		)
		a.metricCard("落盘",
			func() string {
				r := a.report.Get()
				if r == nil {
					return "—"
				}
				st := r.Health.Stats
				return fmt.Sprintf("%d/%d", st.DiskOK, diskCheckedCount(st))
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return ""
				}
				st := r.Health.Stats
				return joinNonZero("异常", st.DiskBad, "未知", st.DiskUnknown, "跳过", st.DiskSkip)
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return "未知"
				}
				return toneForCount(r.Health.Stats.DiskBad)
			},
		)
		a.metricCard("硬盘",
			func() string {
				r := a.report.Get()
				if r == nil {
					return "—"
				}
				return fmt.Sprintf("%d 块", len(r.Drives))
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return ""
				}
				st := r.Health.Stats
				tip := r.DiskOverwrite.Label
				if st.DiskUsageUnknown > 0 {
					tip = fmt.Sprintf("%s · 使用率未确认 %d 块", tip, st.DiskUsageUnknown)
				}
				return tip
			},
			func() string {
				r := a.report.Get()
				if r == nil {
					return "未知"
				}
				st := r.Health.Stats
				tone := overwriteTone(r.DiskOverwrite.Enabled)
				if st.DiskUsageUnknown > 0 {
					if st.DiskUsageUnknown >= len(r.Drives) {
						tone = model.StatusWarn
					} else {
						tone = model.StatusUnknown
					}
				}
				return tone
			},
		)
	})
}

func diskCheckedCount(st model.HealthStats) int {
	n := st.DiskOK + st.DiskBad + st.DiskUnknown
	if n == 0 {
		n = st.ChannelTotal
	}
	return n
}

func (a *App) metricCard(title string, valueFn, tipFn, toneFn func() string) {
	ui.Column().Tooltip(tipFn).Style(
		s.Grow(1),
		s.Padding(10),
		s.Gap(2),
		s.Radius(8),
		s.Background(s.Palette.Surface),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
		ui.Text(valueFn).Style(
			s.FontSize(16),
			s.FontWeight(s.Bold),
			s.FontFeatures("tnum"),
			s.Dynamic(func() s.Attr {
				return s.TextColor(statusColor(toneFn()))
			}),
		)
		ui.Show(func() bool { return tipFn() != "" }, func() {
			ui.Text(tipFn).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
	})
}

func joinNonZero(pairs ...any) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		label, _ := pairs[i].(string)
		n, _ := pairs[i+1].(int)
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	if len(parts) == 0 {
		return "全部正常"
	}
	return strings.Join(parts, " · ")
}

func toneForCount(n int) string {
	if n > 0 {
		return "异常"
	}
	return "正常"
}

func overwriteTone(v *bool) string {
	if v == nil {
		return "未知"
	}
	if *v {
		return "正常"
	}
	return "警告"
}

func (a *App) visibleRecords() []model.Record {
	r := a.report.Get()
	if r == nil {
		return nil
	}
	query := strings.ToLower(strings.TrimSpace(a.channelFilter.Get()))
	onlyProb := a.onlyProblem.Get()
	sortOrder := a.tableSort.Get()
	return filterAndSortRecords(r.Records, r.DeepAVCheck, query, onlyProb, sortOrder)
}

func filterAndSortRecords(src []model.Record, deep bool, query string, onlyProb bool, sortOrder ui.SortOrder) []model.Record {
	var out []model.Record
	for _, r := range src {
		if onlyProb && !rowIsProblem(r, deep) {
			continue
		}
		if query != "" &&
			!strings.Contains(strings.ToLower(r.Channel), query) &&
			!strings.Contains(strings.ToLower(r.Name), query) {
			continue
		}
		out = append(out, r)
	}
	if sortOrder.Column != "" {
		sort.SliceStable(out, func(i, j int) bool {
			if sortOrder.Descending {
				i, j = j, i
			}
			switch sortOrder.Column {
			case "channel":
				return channelNum(out[i].Channel) < channelNum(out[j].Channel)
			case "name":
				return out[i].Name < out[j].Name
			case "online":
				return onlineLabel(out[i].Online) < onlineLabel(out[j].Online)
			case "recording":
				return statusRank(out[i].RecordingOK) < statusRank(out[j].RecordingOK)
			case "disk":
				return statusRank(out[i].DiskStatus) < statusRank(out[j].DiskStatus)
			case "video":
				return statusRank(out[i].VideoProbe) < statusRank(out[j].VideoProbe)
			case "audio_probe":
				return statusRank(out[i].AudioProbe) < statusRank(out[j].AudioProbe)
			default:
				return out[i].Channel < out[j].Channel
			}
		})
	}
	return out
}

func (a *App) channelTable() {
	c := ui.Current()
	recordsMemo := ui.NewMemoFunc(a.visibleRecords, nil)

	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(func() string {
			r := a.report.Get()
			if r == nil {
				return "通道 · 0 路"
			}
			shown := len(recordsMemo.Get())
			total := len(r.Records)
			if shown != total {
				return fmt.Sprintf("通道 · %d/%d 路", shown, total)
			}
			return fmt.Sprintf("通道 · %d 路", total)
		}).Style(s.FontSize(12), s.FontWeight(s.Bold))
		ui.Spacer()
		ui.SearchField(a.channelFilter).
			Placeholder("筛选通道/名称…").
			Label("筛选通道").
			Style(s.FontSize(11), s.Width(170), s.Height(28))
		ui.Toggle(a.onlyProblem, "仅异常").Style(
			s.FontSize(11),
			s.Height(28),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Checked(s.Of(
				s.Background(s.Palette.Warning.Alpha(0.22)),
				s.TextColor(s.Palette.Warning),
				s.BorderColor(s.Palette.Warning),
			)),
		)
		ui.Button("单路抽检").
			Disabled(func() bool {
				return a.selectedRecKey.Get() == "" || a.scanning.Get() || a.singleCheck.Get()
			}).
			Tooltip("对选中的通道执行音视频抽检").
			Style(s.FontSize(11), s.Height(28)).
			OnClick(a.runSingleCheck)
		ui.Button("复制").
			Disabled(func() bool { return a.selectedRecKey.Get() == "" }).
			Style(s.FontSize(11), s.Height(28)).
			OnClick(func() {
				if rec, ok := a.selectedRecord(); ok {
					c.WriteClipboard(copyLine(rec))
					c.Toast("已复制通道信息")
				}
			})
	})

	ui.Show(func() bool { return len(recordsMemo.Get()) == 0 }, func() {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text("没有符合筛选的通道").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
	}, func() {
		ui.DynamicOn(func() bool {
			r := a.report.Get()
			return r != nil && r.DeepAVCheck
		}, func(deep bool) {
			cols := []ui.TableColumn{
				{Title: "通道", ID: "channel", Width: 50, Align: s.End, Sortable: true},
				{Title: "名称", ID: "name", Width: 132, Sortable: true},
				{Title: "在线", ID: "online", Width: 52, Align: s.Center, Sortable: true},
				{Title: "模式", ID: "mode", Width: 76},
				{Title: "音频", ID: "audio", Width: 52, Align: s.Center},
				{Title: "录像", ID: "recording", Width: 52, Align: s.Center, Sortable: true},
				{Title: "落盘", ID: "disk", Width: 52, Align: s.Center, Sortable: true},
			}
			if deep {
				cols = append(cols,
					ui.TableColumn{Title: "视频", ID: "video", Width: 48, Align: s.Center, Sortable: true},
					ui.TableColumn{Title: "音频抽检", ID: "audio_probe", Width: 72, Align: s.Center, Sortable: true},
				)
			}
			cols = append(cols, ui.TableColumn{Title: "详情", ID: "detail", Width: 220})
			detailCol := len(cols) - 1

			ui.Table(recordsMemo, recordKey, cols, func(r model.Record, col int) {
				if col == detailCol {
					summary := recordDetailSummary(r, deep)
					colColor := s.Palette.TextMuted
					if rowIsProblem(r, deep) && summary != "" {
						colColor = s.Palette.Warning
					}
					ui.Text(summary).Style(s.FontSize(10), s.TextColor(colColor), s.SingleLine(true))
					return
				}
				switch col {
				case 0:
					ui.Text(r.Channel).Style(s.SingleLine(true), s.FontFeatures("tnum"))
				case 1:
					ui.Text(r.Name).Style(s.SingleLine(true))
				case 2:
					lbl := onlineLabel(r.Online)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				case 3:
					ui.Text(r.RecordingMode).Style(s.SingleLine(true))
				case 4:
					lbl := audioLabel(r.HasAudio)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				case 5:
					lbl := statusOr(r.RecordingOK, model.StatusUnknown)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				case 6:
					lbl := statusOr(r.DiskStatus, model.StatusUnknown)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				case 7:
					lbl := statusOr(r.VideoProbe, model.StatusSkip)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				case 8:
					lbl := statusOr(r.AudioProbe, model.StatusSkip)
					ui.Text(lbl).Style(s.TextColor(statusColor(lbl)))
				}
			}).Sort(a.tableSort).
				Select(a.selectedRecKey).
				Columns(a.tableLayout).
				RowLabel(func(r model.Record) string { return r.Name }).
				OnActivate(func(r model.Record) {
					rec := r
					a.detailRec.Set(&rec)
				}).
				CellMenu(func(m *ui.Menu, r model.Record, _ int) {
					m.Item("查看详情").OnClick(func() {
						rec := r
						a.detailRec.Set(&rec)
					})
					m.Item("复制通道信息").OnClick(func() {
						c.WriteClipboard(copyLine(r))
						c.Toast("已复制通道信息")
					})
					m.Separator()
					m.Item("单路抽检").
						Disabled(a.scanning.Peek() || a.singleCheck.Peek()).
						OnClick(func() {
							a.selectedRecKey.Set(recordKey(r))
							a.runSingleCheck()
						})
				}).
				Label("通道列表").
				Style(s.Grow(1))
		})
	})
}

func statusRank(st string) int {
	switch st {
	case model.StatusBad, "严重", "离线":
		return 0
	case model.StatusWarn:
		return 1
	case model.StatusUnknown, "":
		return 2
	case model.StatusSkip:
		return 3
	case model.StatusOK, "良好", "在线":
		return 4
	default:
		return 5
	}
}

func recordDetailSummary(r model.Record, deep bool) string {
	probeIssue := func(v string) bool {
		return v != "" && v != model.StatusOK && v != model.StatusSkip
	}
	if deep && r.ProbeDetail != "" && (probeIssue(r.VideoProbe) || probeIssue(r.AudioProbe)) {
		return r.ProbeDetail
	}
	if r.DiskStatus != "" && r.DiskStatus != model.StatusOK && r.DiskStatus != model.StatusSkip && r.DiskDetail != "" {
		return r.DiskDetail
	}
	if r.Online == "false" {
		return "摄像头离线"
	}
	if r.HasAudio != nil && !*r.HasAudio {
		return "未开启音频录制"
	}
	if r.Resolution != "" {
		return r.Resolution
	}
	return r.DiskDetail
}

func channelNum(str string) int {
	n := 0
	for _, r := range str {
		if r < '0' || r > '9' {
			return 1 << 30
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func rowIsProblem(r model.Record, deep bool) bool {
	if r.RecordingOK != "" && r.RecordingOK != model.StatusOK && r.RecordingOK != model.StatusSkip {
		return true
	}
	if r.DiskStatus != "" && r.DiskStatus != model.StatusOK && r.DiskStatus != model.StatusSkip {
		return true
	}
	if r.Online == "false" {
		return true
	}
	if r.HasAudio != nil && !*r.HasAudio {
		return true
	}
	if deep {
		if r.VideoProbe != "" && r.VideoProbe != model.StatusOK && r.VideoProbe != model.StatusSkip {
			return true
		}
		if r.AudioProbe != "" && r.AudioProbe != model.StatusOK && r.AudioProbe != model.StatusSkip {
			return true
		}
	}
	return false
}

func (a *App) drivesSection() {
	ui.Show(func() bool {
		r := a.report.Get()
		return r != nil && len(r.Drives) > 0
	}, func() {
		ui.Column().Style(
			s.Padding(8, 12),
			s.Gap(6),
			s.Radius(8),
			s.Background(s.Palette.Surface),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					if r := a.report.Get(); r != nil {
						return fmt.Sprintf("硬盘 · %d 块", len(r.Drives))
					}
					return "硬盘"
				}).Style(s.FontSize(12), s.FontWeight(s.Bold))
				ui.Spacer()
				ui.Text(func() string {
					if r := a.report.Get(); r != nil {
						return "循环覆盖: " + r.DiskOverwrite.Label
					}
					return ""
				}).Style(
					s.FontSize(10),
					s.Dynamic(func() s.Attr {
						if r := a.report.Get(); r != nil {
							return s.TextColor(statusColor(overwriteTone(r.DiskOverwrite.Enabled)))
						}
						return s.TextColor(s.Palette.TextMuted)
					}),
				)
			})

			ui.For(func() []model.Drive {
				if r := a.report.Get(); r != nil {
					return r.Drives
				}
				return nil
			}, func(d model.Drive) string { return d.Name + "|" + d.Type }, func(d model.Drive) {
				ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Text(d.Name).Style(s.FontSize(11), s.FontWeight(s.Bold), s.Width(72), s.SingleLine(true))
					ui.Text(d.Type).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.Width(52), s.SingleLine(true))
					capText := "—"
					if strings.TrimSpace(d.CapacityTB) != "" {
						capText = d.CapacityTB + " TB"
					}
					ui.Text(capText).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.Width(64), s.SingleLine(true))
					if pct, ok := util.ParsePercent(d.Usage); ok {
						ui.Meter(clampFloat(pct, 0, 100), 0, 100, &ui.MeterLevels{
							Warning:  85,
							Critical: 95,
						}).Label(d.Name + " 使用率").Style(s.Width(120))
					}
					ui.Text(d.Usage).Style(s.FontSize(10), s.TextColor(statusColor(usageTone(d.Usage))), s.Width(52))
					ui.Spacer()
					lbl := driveLabel(d.Status)
					ui.Text(lbl).Style(s.FontSize(10), s.TextColor(statusColor(lbl)))
				})
			})
		})
	})
}

func usageTone(usage string) string {
	pct, ok := util.ParsePercent(usage)
	if !ok {
		return "未知"
	}
	if pct >= 95 {
		return "警告"
	}
	return "正常"
}

func driveLabel(str string) string {
	switch strings.ToLower(strings.TrimSpace(str)) {
	case "ok", "normal":
		return "正常"
	case "sleep", "idle":
		return "休眠"
	case "", "unknown", "未知":
		return "未知"
	default:
		return "异常"
	}
}

func (a *App) detailModal() {
	c := ui.Current()
	ui.DialogFor(a.detailRec, func(r *model.Record, panel ui.Element) {
		panel.Label("通道详情").Style(s.Width(560), s.Gap(12))
		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("通道 %s · %s", r.Channel, r.Name)).Style(s.FontSize(15), s.FontWeight(s.Bold))
			ui.Spacer()
			recLbl := statusOr(r.RecordingOK, model.StatusUnknown)
			ui.Text(recLbl).Style(
				s.FontSize(12),
				s.TextColor(statusColor(recLbl)),
			)
		})
		ui.Form(func() {
			detailRow("在线", onlineLabel(r.Online), statusColor(onlineLabel(r.Online)))
			detailRow("录像模式", emptyDash(r.RecordingMode), s.Palette.Text)
			detailRow("录像时段", emptyDash(r.RecordingSchedule), s.Palette.Text)
			detailRow("含音频配置", audioLabel(r.HasAudio), statusColor(audioLabel(r.HasAudio)))
			diskLbl := statusOr(r.DiskStatus, "—")
			detailRow("落盘状态", diskLbl+" · "+emptyDash(r.DiskDetail), statusColor(diskLbl))
			videoLbl := statusOr(r.VideoProbe, "—")
			detailRow("视频抽检", videoLbl, statusColor(videoLbl))
			audioLbl := statusOr(r.AudioProbe, "—")
			detailRow("音频抽检", audioLbl, statusColor(audioLbl))
			if r.ProbeDetail != "" {
				detailRow("抽检详情", r.ProbeDetail, s.Palette.TextMuted)
			}
			if r.ProbeWindow != "" {
				detailRow("抽检时段", r.ProbeWindow, s.Palette.TextMuted)
			}
			if r.Resolution != "" {
				detailRow("分辨率", r.Resolution, s.Palette.Text)
			}
			if r.VideoCodec != "" {
				detailRow("视频编码", r.VideoCodec, s.Palette.Text)
			}
			if r.AudioCodec != "" {
				detailRow("音频编码", r.AudioCodec, s.Palette.Text)
			}
			if r.MeanVolumeDB != nil {
				detailRow("音量", fmt.Sprintf("%.1f dB", *r.MeanVolumeDB), s.Palette.Text)
			}
			if r.SavePath != "" {
				ui.Field("保存路径", func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
						ui.Text(r.SavePath).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.SingleLine(true))
						ui.Button("打开目录").Style(s.FontSize(10), s.NoShrink(true)).OnClick(func() {
							c.OpenURL(fileURL(filepath.Dir(r.SavePath)))
						})
					})
				})
			}
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("关闭").Style(s.MinWidth(80)).OnClick(func() { a.detailRec.Set(nil) })
			ui.PrimaryButton("单路抽检").
				Disabled(func() bool { return a.scanning.Get() || a.singleCheck.Get() }).
				Style(s.MinWidth(90)).
				OnClick(func() {
					a.selectedRecKey.Set(recordKey(*r))
					a.detailRec.Set(nil)
					a.runSingleCheck()
				})
		})
	})
}

func detailRow(label, value string, color s.Color) {
	ui.Field(label, func() {
		ui.Text(value).Style(s.FontSize(11), s.TextColor(color))
	})
}

func copyLine(r model.Record) string {
	return fmt.Sprintf("通道 %s %s 在线=%s 录像=%s 落盘=%s 视频=%s 音频=%s",
		r.Channel, r.Name, onlineLabel(r.Online), statusOr(r.RecordingOK, "未知"),
		statusOr(r.DiskStatus, "未知"), statusOr(r.VideoProbe, "跳过"), statusOr(r.AudioProbe, "跳过"))
}

func onlineLabel(v string) string {
	switch v {
	case "true":
		return "在线"
	case "false":
		return "离线"
	default:
		return "未知"
	}
}

func audioLabel(v *bool) string {
	if v == nil {
		return "未知"
	}
	if *v {
		return "是"
	}
	return "否"
}

func statusOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func emptyDash(v string) string {
	if v == "" {
		return "—"
	}
	return v
}
