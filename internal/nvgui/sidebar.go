package nvgui

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) sidebar() {
	c := ui.Current()
	bar := c.TitleBar()

	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Stretch),
		s.Background(s.Palette.Surface),
	).Children(func() {
		// With the native title bar hidden the sidebar runs to the window's
		// top edge. Keep the brand header inline with the traffic lights as
		// the window's drag handle.
		ui.Row().Style(
			s.Dynamic(func() s.Attr {
				b := bar.Get()
				h := b.Height + 20
				if h < 46 {
					h = 46
				}
				return s.Of(
					s.MinHeight(h),
					s.Padding(0, b.Right+14, 0, b.Left+10),
				)
			}),
			s.Align(s.Center),
		).DragWindow().Children(func() {
			a.header()
		})

		ui.Column().Style(
			s.Grow(1),
			s.Padding(0, 14, 14, 14),
			s.Gap(10),
		).Children(func() {
			a.profileBar()
			ui.Divider()
			a.deviceSection()
			ui.Divider()
			a.settingsBar()
			a.actions()
			a.logSection()
			a.footer()
		})
	})
}

func (a *App) header() {
	ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Gap(1), s.Grow(1)).Children(func() {
			ui.Text("NVR Status").Style(s.FontSize(19), s.FontWeight(s.Bold))
			ui.Text("海康 NVR 状态巡检").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})
		if a.ffmpegAvailable() {
			ui.Badge("ffmpeg").Tooltip("深度抽检可用")
		} else {
			ui.Badge("lite").Tooltip("未找到 ffmpeg/ffprobe，深度抽检将自动降级")
		}
	})
}

func (a *App) profileBar() {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Button(func() string {
			p := a.profile.Get()
			if p == "" {
				return "默认档案  ▾"
			}
			return p + "  ▾"
		}).Label("配置档案").Style(s.Grow(1)).Menu(func(m *ui.Menu) {
			names := a.profiles.Peek()
			cur := a.profile.Peek()
			for _, name := range names {
				n := name
				m.Item(n).Checked(n == cur).OnClick(func() {
					if n != a.profile.Peek() {
						a.saveProfile()
						a.applyProfile(n)
					}
				})
			}
		})
		ui.Button("新建").Style(s.NoShrink(true)).OnClick(a.beginNewProfile)
		ui.Button("管理").Style(s.NoShrink(true)).Menu(func(m *ui.Menu) {
			m.Item("另存为…").OnClick(a.beginSaveAsProfile)
			m.Item("重命名…").OnClick(a.beginRenameProfile)
			m.Separator()
			m.Item("导入档案…").OnClick(a.importProfile)
			m.Item("导出当前档案…").OnClick(a.exportProfile)
			m.Separator()
			m.Item("删除当前档案").Disabled(len(a.profiles.Peek()) <= 1).OnClick(a.askDeleteProfile)
		})
	})
}

func (a *App) deviceSection() {
	ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text(func() string {
			return fmt.Sprintf("设备 · %d", len(a.devices.Get()))
		}).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
		ui.Spacer()
		ui.Button("添加").Style(s.FontSize(11)).OnClick(a.beginAddDevice)
		ui.Button("管理设备").Style(s.FontSize(11)).Menu(func(m *ui.Menu) {
			idx := a.selectedDev.Peek()
			devs := a.devices.Peek()
			valid := idx >= 0 && idx < len(devs)
			m.Item("编辑当前设备…").Disabled(!valid).OnClick(func() {
				a.beginEditDevice(idx)
			})
			m.Item("删除当前设备").Disabled(!valid).OnClick(func() {
				a.askDeleteDevice(idx)
			})
		})
	})

	ui.Show(func() bool { return len(a.devices.Get()) == 0 }, func() {
		ui.Text("还没有设备，先添加一台 NVR").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	}, func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button(a.currentTargetLabel).
				Tooltip("点击切换巡检设备").
				Style(s.Grow(1)).
				Menu(func(m *ui.Menu) {
					devs := a.devices.Peek()
					curTarget := a.target.Peek()
					healthMap := a.lastHealth.Peek()
					allLabel := fmt.Sprintf("全部设备（%d 台）", len(devs))
					m.Item(allLabel).Checked(curTarget == allDevices).OnClick(func() {
						a.target.Set(allDevices)
						a.selectedDev.Set(-1)
						a.saveSettings()
					})
					m.Separator()
					for i, d := range devs {
						idx := i
						name := deviceName(d, idx)
						label := fmt.Sprintf("%s  ·  %s", name, d.IP)
						if h := healthMap[d.IP]; h != "" {
							label += "  [" + h + "]"
						}
						m.Item(label).Checked(curTarget == name).OnClick(func() {
							a.selectedDev.Set(idx)
							a.target.Set(name)
							a.saveSettings()
						})
					}
				})
			ui.Show(func() bool { return a.currentTargetStatus() != "" }, func() {
				ui.Text(a.currentTargetStatus).Style(
					s.FontSize(10),
					s.Dynamic(func() s.Attr {
						return s.TextColor(statusColor(a.currentTargetStatus()))
					}),
				)
			})
		})
	})
}

func (a *App) currentTargetLabel() string {
	devs := a.devices.Get()
	t := a.target.Get()
	if t == "" || t == allDevices {
		return fmt.Sprintf("%s（%d 台）  ▾", allDevices, len(devs))
	}
	for i, d := range devs {
		if deviceName(d, i) == t {
			return fmt.Sprintf("%s · %s  ▾", t, d.IP)
		}
	}
	return t + "  ▾"
}

func (a *App) currentTargetStatus() string {
	t := a.target.Get()
	if t == "" || t == allDevices {
		return ""
	}
	devs := a.devices.Get()
	healthMap := a.lastHealth.Get()
	for i, d := range devs {
		if deviceName(d, i) == t || d.Name == t {
			return healthMap[d.IP]
		}
	}
	return ""
}

func (a *App) settingsBar() {
	c := ui.Current()

	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Button(a.settingsButtonLabel).
			Tooltip("打开扫描设置").
			Style(s.FontSize(11), s.Grow(1)).
			OnClick(func() { a.settingsOpen.Set(true) })
	})

	ui.Segmented(a.modeSeg, "快速巡检", "深度巡检").
		FillEqually().
		Label("巡检模式").
		Tooltip("快速巡检：查在线/录像计划/落盘；深度巡检：增加短时 RTSP 音视频抽检").
		OnChange(func() {
			if a.modeSeg.Peek() == 0 {
				a.avSave.Set(false)
			}
			a.saveProfile()
			if a.scanning.Peek() || a.singleCheck.Peek() {
				c.Toast("模式已保存，修改在下一次巡检生效")
			}
		})

	ui.Show(func() bool { return a.scanning.Get() || a.singleCheck.Get() }, func() {
		ui.Text("巡检进行中，修改在下一次巡检生效").Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted))
	})

	ui.Show(func() bool { return a.modeSeg.Get() == 1 && !a.ffmpegAvailable() }, func() {
		ui.Text("ffmpeg 缺失，深度抽检将自动降级").Style(s.FontSize(9), s.TextColor(s.Palette.Warning))
	})
}

func (a *App) settingsButtonLabel() string {
	unit := a.lookbackUnit.Get()
	val := a.lookbackValue.Get()
	w := int(a.workers.Get())
	return fmt.Sprintf("设置 · %d分 · %d并发", lookbackMinutes(val, unit), w)
}

func (a *App) actions() {
	ui.Show(func() bool { return a.scanning.Get() || a.singleCheck.Get() }, func() {
		ui.ProgressBar(func() float64 {
			return clampFloat(a.progress.Get(), 0, 1)
		}).Label(a.progressLabel)
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		ui.Show(func() bool { return a.scanning.Get() || a.singleCheck.Get() }, func() {
			ui.Button("取消巡检").
				Style(
					s.Grow(1),
					s.Background(s.Palette.Danger),
					s.TextColor(s.Palette.AccentText),
				).
				OnClick(a.cancelRunning)
		}, func() {
			ui.PrimaryButton("开始巡检").
				Disabled(func() bool { return len(a.devices.Get()) == 0 }).
				Style(s.Grow(1)).
				OnClick(a.startScan)
		})
	})
}

func (a *App) logSection() {
	c := ui.Current()
	ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text("日志").Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
		ui.Spacer()
		ui.Button("复制").Style(s.FontSize(10)).OnClick(func() {
			c.WriteClipboard(a.logText())
			c.Toast("日志已复制")
		})
		ui.Button("清空").Style(s.FontSize(10)).OnClick(func() {
			a.clearLogs()
		})
	})

	ui.Show(a.logExpanded, func() {
		l := ui.List(a.logs, func(e logLine) int { return e.ID }, func(e logLine, _ ui.ListRow) {
			ui.Text(e.Text).Style(
				s.FontSize(10),
				s.TextColor(logColor(e.Level)),
				s.SingleLine(true),
			)
		}).RowHeight(18).FollowEnd()
		a.logList = l
		ui.OnCleanup(func() {
			if a.logList == l {
				a.logList = nil
			}
		})
		l.Label("巡检日志").
			Style(s.Grow(1), s.Font("monospace"), s.BreakAll(true)).
			Children(func() {
				ui.Text("巡检日志会显示在这里").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			})
		ui.Show(func() bool {
			return len(a.logs.Get()) > 0 && !l.AtEnd()
		}, func() {
			ui.Row().Style(s.Justify(s.End)).Children(func() {
				ui.Button("回到底部").Style(s.FontSize(10)).OnClick(func() {
					l.ScrollToEnd()
				})
			})
		})
	}, func() {
		ui.Spacer().Style(s.Grow(1))
	})
}

func (a *App) footer() {
	ui.Divider()
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Select(a.themeMode, []string{"跟随系统", "浅色", "深色"}).
			Label("主题").
			Style(s.Width(110))
		ui.Spacer()
		ui.Button("历史报告").Style(s.FontSize(11)).OnClick(a.openHistory)
	})
}

func logColor(level string) s.Color {
	switch level {
	case "error":
		return s.Palette.Danger
	case "warn":
		return s.Palette.Warning
	case "ok":
		return s.Palette.Success
	case "step":
		return s.Palette.Accent
	default:
		return s.Palette.TextMuted
	}
}

func statusColor(status string) s.Color {
	switch status {
	case "正常", "良好", "在线", "是":
		return s.Palette.Success
	case "警告", "未知", "跳过", "未确认":
		return s.Palette.Warning
	case "异常", "严重", "离线", "否", "未配置", "失败":
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func (a *App) logText() string {
	a.flushLogsSync()
	var b strings.Builder
	for _, l := range a.logs.Peek() {
		fmt.Fprintln(&b, l.Text)
	}
	return b.String()
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
