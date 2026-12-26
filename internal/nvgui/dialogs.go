package nvgui

import (
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"nvrstatus/internal/export"
	"nvrstatus/internal/history"
	"nvrstatus/internal/model"
	"nvrstatus/internal/util"
)

// dialogs mounts every modal/alert the app can show once inside View.
func (a *App) dialogs() {
	a.profileDialogModal()
	a.deviceFormModal()
	a.settingsDialog()
	a.confirmModal()
	a.historyModal()
}

// ---- scan settings --------------------------------------------------------

func formatSettingNumber(v, step float64) string {
	decimals := 0
	if str := strconv.FormatFloat(step, 'f', -1, 64); strings.Contains(str, ".") {
		decimals = len(str) - strings.IndexByte(str, '.') - 1
	}
	return strconv.FormatFloat(v, 'f', decimals, 64)
}

func snapSettingNumber(v, lo, hi, step float64) float64 {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	if step > 0 {
		v = lo + math.Round((v-lo)/step)*step
		if v > hi {
			v = hi
		}
		if v < lo {
			v = lo
		}
	}
	return v
}

// stepperField renders a unified macOS-style numeric field with an embedded
// vertical stepper inside the right edge of the border.
func stepperField(value *ui.Signal[float64], lo, hi, step float64, label string, width float32) ui.Element {
	shown := value.Peek()
	text := ui.NewSignal(formatSettingNumber(shown, step))
	ui.Watch(value.Get, func(v, _ float64) {
		if v != shown {
			shown = v
			text.Set(formatSettingNumber(v, step))
		}
	})

	box := ui.Row().Style(
		s.Width(width),
		s.Height(30),
		s.Align(s.Stretch),
		s.Radius(6),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface),
		s.Overflow(s.Clip),
		s.NoShrink(true),
		s.FocusWithin(s.BorderColor(s.Palette.Accent)),
	)
	box.Children(func() {
		ui.TextInput(text).
			OnChange(func() {
				raw := strings.TrimSpace(text.Peek())
				if v, err := strconv.ParseFloat(raw, 64); err == nil && v >= lo && v <= hi {
					snapped := snapSettingNumber(v, lo, hi, step)
					shown = snapped
					if snapped != value.Peek() {
						value.Set(snapped)
					}
				}
			}).
			Label(label).
			FocusRing(false).
			Style(
				s.Grow(1),
				s.MinWidth(0),
				s.BorderWidth(0),
				s.Background(s.Transparent),
				s.Padding(0, 6),
				s.FontSize(12),
				s.FontFeatures("tnum"),
			).
			OnFocus(func(in bool) {
				if !in {
					shown = value.Peek()
					text.Set(formatSettingNumber(shown, step))
				}
			}).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods != 0 {
					return false
				}
				switch k.Key {
				case ui.KeyUp:
					next := snapSettingNumber(value.Peek()+step, lo, hi, step)
					shown = next
					value.Set(next)
					text.Set(formatSettingNumber(next, step))
					return true
				case ui.KeyDown:
					next := snapSettingNumber(value.Peek()-step, lo, hi, step)
					shown = next
					value.Set(next)
					text.Set(formatSettingNumber(next, step))
					return true
				}
				return false
			})

		ui.Box().Style(s.Width(1), s.AlignSelf(s.Stretch), s.Background(s.Palette.Border.Alpha(0.6)))

		ui.Stepper(value, lo, hi, step).
			Label(label+" 微调").
			OnChange(func() {
				shown = value.Peek()
				text.Set(formatSettingNumber(shown, step))
			}).
			Style(
				s.Width(22),
				s.NoShrink(true),
				s.BorderWidth(0),
				s.Background(s.Transparent),
				s.Radius(0),
			)
	})
	return box
}

func (a *App) settingsDialog() {
	c := ui.Current()
	ui.Watch(a.settingsOpen.Get, func(open, prev bool) {
		if prev && !open {
			a.saveProfile()
		}
	})

	ui.Dialog(a.settingsOpen, func(panel ui.Element) {
		panel.Label("扫描设置").Style(s.Width(600), s.Gap(14))
		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text("扫描设置").Style(s.FontSize(15), s.FontWeight(s.Bold))
			ui.Spacer()
			if a.ffmpegAvailable() {
				ui.Badge("ffmpeg 可用")
			} else {
				ui.Badge("ffmpeg 缺失").Tooltip("未找到 ffmpeg/ffprobe，深度抽检将自动降级")
			}
		})

		ui.ScrollView().Style(s.MaxHeight(520)).Children(func() {
			ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
				a.settingsBasics()
				a.settingsDeepAV()
			})
		})

		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button("恢复默认").Style(s.FontSize(11)).OnClick(func() {
				a.resetScanOptions()
				c.Toast("已恢复默认扫描设置")
			})
			ui.Show(func() bool { return a.scanning.Get() || a.singleCheck.Get() }, func() {
				ui.Text("巡检进行中，修改在下一次巡检生效").Style(s.FontSize(10), s.TextColor(s.Palette.Warning))
			}, func() {
				ui.Text("设置会随当前档案保存").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			})
			ui.Spacer()
			ui.PrimaryButton("完成").Style(s.MinWidth(90)).OnClick(func() {
				// ui.Watch on a.settingsOpen persists once as the dialog closes.
				a.settingsOpen.Set(false)
				if a.scanning.Peek() || a.singleCheck.Peek() {
					c.Toast("设置已保存，修改在下一次巡检生效")
				}
			})
		})
	})
}

func (a *App) resetScanOptions() {
	a.applyOptions(model.DefaultScanOptions())
	a.saveProfile()
}

func (a *App) settingsBasics() {
	settingsGroup("基础", func() {
		settingField("回溯窗口", func() {
			stepperField(a.lookbackValue, 1, 43200, 1, "回溯窗口", 88)
			ui.Select(a.lookbackUnit, []string{"分钟", "小时", "天"}).Label("回溯单位").Style(s.Width(84), s.Height(30))
		}, a.lookbackValue, 1, 43200, 1)

		ui.Row().Style(s.Gap(20), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text("落盘并发").Scrub(a.workers, 1, 16, 1).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(68), s.SingleLine(true))
				stepperField(a.workers, 1, 16, 1, "落盘检查并发", 82)
				unitLabel("1–16")
			})
			ui.Row().Style(s.Grow(1), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text("设备并发").Scrub(a.deviceWorkers, 1, 4, 1).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(68), s.SingleLine(true))
				stepperField(a.deviceWorkers, 1, 4, 1, "设备并发", 82)
				unitLabel("1–4 台")
			})
		})

		ui.Divider()
		ui.Switch(a.noSearch, "跳过落盘检索（最快，仅查计划与音频配置）").Style(s.FontSize(11))
	})
}

func (a *App) settingsDeepAV() {
	deepOn := ui.NewSignal(a.modeSeg.Peek() == 1)
	ui.Watch(a.modeSeg.Get, func(m, _ int) {
		deepOn.Set(m == 1)
	})

	ui.Column().Style(
		s.Gap(10),
		s.Padding(12),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Width(s.Fill)).Children(func() {
			ui.Text("深度音视频抽检").Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
			ui.Text("短时 RTSP 音视频抽检").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			ui.Spacer()
			ui.Text(func() string {
				if a.modeSeg.Get() == 1 {
					return "已启用"
				}
				return "已关闭"
			}).Style(
				s.FontSize(10),
				s.Dynamic(func() s.Attr {
					if a.modeSeg.Get() == 1 {
						return s.TextColor(s.Palette.Accent)
					}
					return s.TextColor(s.Palette.TextMuted)
				}),
			)
			ui.Switch(deepOn, "").
				Label("启用深度音视频抽检").
				Tooltip("需要 ffmpeg；缺失时自动降级").
				OnChange(func() {
					if deepOn.Peek() {
						a.modeSeg.Set(1)
					} else {
						a.modeSeg.Set(0)
						a.avSave.Set(false)
					}
				})
		})

		ui.Column().
			Disabled(func() bool { return a.modeSeg.Get() == 0 }).
			Style(s.Gap(10), s.Width(s.Fill), s.Disabled(s.Opacity(0.5))).
			Children(func() {
				settingsColumns(
					func() {
						colHeading("抽检参数")
						columnFieldScrub("每路时长", a.avSeconds, 3, 12, 1, func() {
							stepperField(a.avSeconds, 3, 12, 1, "每路抽检时长", 82)
							unitLabel("秒")
						})
						columnFieldScrub("抽检并发", a.avWorkers, 1, 3, 1, func() {
							stepperField(a.avWorkers, 1, 3, 1, "抽检并发", 82)
							unitLabel("1–3")
						})
						columnFieldScrub("最多通道", a.avLimit, 0, 256, 1, func() {
							stepperField(a.avLimit, 0, 256, 1, "最多抽检通道", 82)
							unitLabel("0 = 全部")
						})
						columnFieldScrub("静音阈值", a.silenceDB, -100, 0, 1, func() {
							stepperField(a.silenceDB, -100, 0, 1, "静音阈值", 82)
							unitLabel("dB")
						})
					},
					func() {
						colHeading("优先时段")
						columnField("优先时段", func() {
							ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
								stepperField(a.busyStart, 0, 23, 1, "优先开始时段", 62)
								unitLabel("–")
								stepperField(a.busyEnd, 1, 24, 1, "优先结束时段", 62)
								unitLabel("时")
							})
						})
						columnFieldScrub("抽检日", a.busyDaysAgo, 0, 30, 1, func() {
							stepperField(a.busyDaysAgo, 0, 30, 1, "抽检日", 82)
							unitLabel("0 = 今天")
						})
						ui.Text("优先在指定时段内查找录像片段，避免夜间空画面误报").Style(
							s.FontSize(10),
							s.TextColor(s.Palette.TextMuted),
						)
					},
				)

				ui.Divider()

				ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
					ui.Switch(a.avSave, "保存抽检片段到本机").Style(s.FontSize(11))
					ui.Row().
						Disabled(func() bool { return a.modeSeg.Get() == 0 || !a.avSave.Get() }).
						Style(s.Align(s.Center), s.Gap(8), s.Width(s.Fill)).
						Children(func() {
							ui.Text("保存目录").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(64), s.SingleLine(true))
							ui.TextInput(a.saveRoot).
								Placeholder("留空使用默认目录（应用数据目录/av_samples）").
								Label("保存目录").
								Tooltip(func() string {
									if v := a.saveRoot.Get(); v != "" {
										return v
									}
									return "留空使用默认目录（应用数据目录/av_samples）"
								}).
								Style(s.Grow(1), s.Height(30))
							ui.Button("选择…").
								Tooltip("选择保存抽检片段的文件夹").
								Style(s.NoShrink(true), s.Height(30), s.MinWidth(58)).
								OnClick(a.chooseSaveRoot)
						})
				})
			})
	})
}

var openFolderDialog = mygo.Dialog.Open

func (a *App) chooseSaveRoot() {
	current := a.saveRoot.Peek()
	go a.pickSaveRoot(current)
}

func (a *App) pickSaveRoot(current string) {
	paths, err := openFolderDialog(mygo.OpenDialogOptions{
		Title:             "选择抽检片段保存目录",
		ButtonLabel:       "选择",
		Message:           "抽检片段会保存在这个文件夹中；留空则使用应用数据目录。",
		DefaultPath:       current,
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	a.post(func() { a.applySaveRoot(paths[0]) })
}

func (a *App) applySaveRoot(path string) {
	if path == "" {
		return
	}
	a.saveRoot.Set(path)
	a.saveProfile()
	a.logf("已设置保存目录："+path, "ok")
}

func settingsGroup(title string, body func()) {
	ui.Column().Style(
		s.Gap(8),
		s.Padding(12),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Width(s.Fill),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
		body()
	})
}

func settingsColumns(left, right func()) {
	ui.Row().Style(s.Gap(16), s.Align(s.Start), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(8)).Children(left)
		ui.Box().Style(s.Width(1), s.AlignSelf(s.Stretch), s.Background(s.Palette.Border))
		ui.Column().Style(s.Grow(1), s.Gap(8)).Children(right)
	})
}

func colHeading(text string) {
	ui.Text(text).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Palette.Accent))
}

func columnField(label string, control func()) {
	fieldRow(64, label, control)
}

func columnFieldScrub(label string, sig *ui.Signal[float64], lo, hi, step float64, control func()) {
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(label).Scrub(sig, lo, hi, step).
			Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(64), s.SingleLine(true))
		ui.Row().Style(s.Grow(1), s.Gap(6), s.Align(s.Center)).Children(control)
	})
}

func settingField(label string, control func(), sig *ui.Signal[float64], lo, hi, step float64) {
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(label).Scrub(sig, lo, hi, step).
			Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(68), s.SingleLine(true))
		ui.Row().Style(s.Grow(1), s.Gap(8), s.Align(s.Center)).Children(control)
	})
}

func fieldRow(labelW float32, label string, control func()) {
	ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Width(labelW), s.SingleLine(true))
		ui.Row().Style(s.Grow(1), s.Gap(6), s.Align(s.Center)).Children(control)
	})
}

func unitLabel(text string) {
	ui.Text(text).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
}

// ---- profile dialogs ------------------------------------------------------

func (a *App) beginNewProfile() {
	a.profileDraft.Set("新档案")
	a.profileErr.Set("")
	a.profileDialog.Set(profileDialogNew)
}

func (a *App) beginSaveAsProfile() {
	a.profileDraft.Set(a.profile.Peek() + " 副本")
	a.profileErr.Set("")
	a.profileDialog.Set(profileDialogSaveAs)
}

func (a *App) beginRenameProfile() {
	a.profileDraft.Set(a.profile.Peek())
	a.profileErr.Set("")
	a.profileDialog.Set(profileDialogRename)
}

func (a *App) profileDialogModal() {
	ui.DialogFor(a.profileDialog, func(kind profileDialogKind, panel ui.Element) {
		title := "新建档案"
		verb := "创建"
		switch kind {
		case profileDialogSaveAs:
			title, verb = "另存为档案", "保存"
		case profileDialogRename:
			title, verb = "重命名档案", "重命名"
		}
		panel.Label(title).Style(s.Width(380), s.Gap(14))
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold))
		ui.Field("档案名", func() {
			ui.TextInput(a.profileDraft).
				OnSubmit(a.commitProfileDialog).
				Label("档案名").
				AutoFocus()
		}).Error(a.profileErr)
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("取消").Style(s.MinWidth(80)).OnClick(func() {
				a.profileDialog.Set(profileDialogNone)
			})
			ui.PrimaryButton(verb).Style(s.MinWidth(80)).OnClick(a.commitProfileDialog)
		})
	})
}

func (a *App) commitProfileDialog() {
	name := strings.TrimSpace(a.profileDraft.Peek())
	if name == "" {
		a.profileErr.Set("档案名不能为空")
		return
	}
	if a.store == nil {
		return
	}
	curProfile := a.profile.Peek()
	switch a.profileDialog.Peek() {
	case profileDialogNew:
		created, err := a.store.CreateProfile(name, "")
		if err != nil {
			a.profileErr.Set(err.Error())
			return
		}
		a.reloadProfiles()
		a.applyProfile(created)
	case profileDialogSaveAs:
		a.saveProfile()
		created, err := a.store.CreateProfile(name, curProfile)
		if err != nil {
			a.profileErr.Set(err.Error())
			return
		}
		a.reloadProfiles()
		a.applyProfile(created)
	case profileDialogRename:
		if !a.store.RenameProfile(curProfile, name) {
			a.profileErr.Set("重命名失败：档案不存在或名称重复")
			return
		}
		active := a.store.ActiveName()
		a.profile.Set(active)
		a.reloadProfiles()
	}
	a.profileDialog.Set(profileDialogNone)
}

func (a *App) askDeleteProfile() {
	if len(a.profiles.Peek()) <= 1 {
		a.logf("至少保留一个档案", "warn")
		return
	}
	cur := a.profile.Peek()
	a.confirm.Set(confirmDeleteProfile)
	a.pendingProfile = cur
	a.confirmTitle.Set("删除配置档案")
	a.confirmText.Set(fmt.Sprintf("确定删除档案「%s」吗？此操作不可撤销。", cur))
	a.confirmOpen.Set(true)
}

func (a *App) importProfile() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:   "导入配置档案",
			Filters: []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		name, err := a.store.ImportProfile(paths[0], "")
		if err != nil {
			a.logFromWorker("导入档案失败: "+err.Error(), "error")
			return
		}
		a.post(func() {
			a.reloadProfiles()
			a.applyProfile(name)
			a.logf("已导入档案："+name, "ok")
		})
	}()
}

func (a *App) exportProfile() {
	a.saveProfile()
	profile := a.profile.Peek()
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       "导出配置档案",
			DefaultPath: profile + ".json",
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || path == "" {
			return
		}
		if err := a.store.ExportProfile(profile, path); err != nil {
			a.logFromWorker("导出档案失败: "+err.Error(), "error")
			return
		}
		a.post(func() { a.logf("已导出档案："+path, "ok") })
	}()
}

// ---- device form ----------------------------------------------------------

func (a *App) beginAddDevice() {
	a.editingDevice = -1
	a.deviceErr.Set("")
	a.draftName.Set(fmt.Sprintf("NVR%d", len(a.devices.Peek())+1))
	a.draftIP.Set("")
	a.draftPort.Set("80")
	a.draftUser.Set("admin")
	a.draftPass.Set("")
	a.draftSSL.Set(false)
	a.deviceDialogOpen.Set(true)
}

func (a *App) beginEditDevice(i int) {
	devs := a.devices.Peek()
	if i < 0 || i >= len(devs) {
		return
	}
	d := devs[i]
	a.editingDevice = i
	a.deviceErr.Set("")
	a.draftName.Set(d.Name)
	a.draftIP.Set(d.IP)
	if d.Port == 0 {
		a.draftPort.Set("80")
	} else {
		a.draftPort.Set(strconv.Itoa(d.Port))
	}
	if d.Username == "" {
		a.draftUser.Set("admin")
	} else {
		a.draftUser.Set(d.Username)
	}
	a.draftPass.Set(d.Password)
	a.draftSSL.Set(d.SSL)
	a.deviceDialogOpen.Set(true)
}

func (a *App) deviceFormModal() {
	ui.Dialog(a.deviceDialogOpen, func(panel ui.Element) {
		title := "添加设备"
		verb := "添加"
		if a.editingDevice >= 0 {
			title, verb = "编辑设备", "保存"
		}
		panel.Label(title).Style(s.Width(430), s.Gap(14))
		ui.Text(title).Style(s.FontSize(15), s.FontWeight(s.Bold))
		ui.Form(func() {
			ui.Field("名称", func() {
				ui.TextInput(a.draftName).Placeholder("例如 NVR-A").OnSubmit(a.commitDeviceForm).Label("名称")
			})
			ui.Field("IP 地址", func() {
				ui.TextInput(a.draftIP).Placeholder("192.168.1.64 或域名").OnSubmit(a.commitDeviceForm).Label("IP 地址").AutoFocus()
			})
			ui.Field("端口", func() {
				ui.TextInput(a.draftPort).Placeholder("80").OnSubmit(a.commitDeviceForm).Label("端口")
			})
			ui.Field("用户名", func() {
				ui.TextInput(a.draftUser).Placeholder("admin").OnSubmit(a.commitDeviceForm).Label("用户名")
			})
			ui.Field("密码", func() {
				ui.TextInput(a.draftPass).Password(true).OnSubmit(a.commitDeviceForm).Label("密码")
			})
			ui.Field("", func() {
				ui.Toggle(a.draftSSL, "使用 HTTPS").Style(
					s.BorderWidth(1),
					s.BorderColor(s.Palette.Border),
					s.Checked(s.Of(
						s.Background(s.Palette.Accent),
						s.TextColor(s.Palette.AccentText),
						s.BorderColor(s.Palette.Accent),
					)),
				)
			})
		})
		ui.Show(func() bool { return a.deviceErr.Get() != "" }, func() {
			ui.Text(a.deviceErr).Style(s.FontSize(11), s.TextColor(s.Palette.Danger))
		})
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("取消").Style(s.MinWidth(80)).OnClick(func() { a.deviceDialogOpen.Set(false) })
			ui.PrimaryButton(verb).Style(s.MinWidth(80)).OnClick(a.commitDeviceForm)
		})
	})
}

func isValidHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
	}
	return true
}

func (a *App) commitDeviceForm() {
	ip := strings.TrimSpace(a.draftIP.Peek())
	if ip == "" {
		a.deviceErr.Set("IP 地址不能为空")
		return
	}
	if !isValidHost(ip) {
		a.deviceErr.Set("IP 或域名格式不正确")
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(a.draftPort.Peek()))
	if err != nil || port < 1 || port > 65535 {
		a.deviceErr.Set("端口必须是 1–65535 之间的数字")
		return
	}
	user := strings.TrimSpace(a.draftUser.Peek())
	if user == "" {
		user = "admin"
	}
	d := model.Device{
		Name:     strings.TrimSpace(a.draftName.Peek()),
		IP:       ip,
		Port:     port,
		Username: user,
		Password: a.draftPass.Peek(),
		SSL:      a.draftSSL.Peek(),
	}
	if strings.ContainsAny(d.Name, "\r\n\x00") || strings.ContainsAny(d.Username, "\r\n\x00") {
		a.deviceErr.Set("设备名称或用户名包含非法控制字符")
		return
	}
	devs := slices.Clone(a.devices.Peek())
	editing := a.editingDevice >= 0 && a.editingDevice < len(devs)
	targetIdx := len(devs)
	if editing {
		targetIdx = a.editingDevice
	}
	wantName := deviceName(d, targetIdx)
	for i, existing := range devs {
		if editing && i == a.editingDevice {
			continue
		}
		if deviceName(existing, i) == wantName {
			a.deviceErr.Set("已存在同名设备，请使用不同的设备名称")
			return
		}
	}
	var selIdx int
	if editing {
		devs[a.editingDevice] = d
		selIdx = a.editingDevice
	} else {
		devs = append(devs, d)
		selIdx = len(devs) - 1
	}
	a.devices.Set(devs)
	a.selectedDev.Set(selIdx)
	a.deviceErr.Set("")
	a.deviceDialogOpen.Set(false)
	a.target.Set(deviceName(d, selIdx))
	a.rebuildTargets()
	a.saveProfile()
	a.logf("设备已保存："+deviceName(d, selIdx), "ok")
}

func (a *App) askDeleteDevice(i int) {
	devs := a.devices.Peek()
	if i < 0 || i >= len(devs) {
		return
	}
	a.confirm.Set(confirmDeleteDevice)
	a.pendingDevice = i
	name := deviceName(devs[i], i)
	a.confirmTitle.Set("删除设备")
	a.confirmText.Set(fmt.Sprintf("确定删除设备「%s」吗？", name))
	a.confirmOpen.Set(true)
}

func (a *App) confirmModal() {
	ui.AlertDialog(
		a.confirmOpen,
		a.confirmTitle,
		a.confirmText,
		ui.AlertButton{Label: "取消", OnClick: func() { a.confirm.Set(confirmNone) }},
		ui.AlertButton{Label: "删除", Destructive: true, OnClick: a.commitConfirm},
	)
}

func (a *App) commitConfirm() {
	switch a.confirm.Peek() {
	case confirmDeleteDevice:
		i := a.pendingDevice
		devs := slices.Clone(a.devices.Peek())
		if i >= 0 && i < len(devs) {
			name := deviceName(devs[i], i)
			devs = append(devs[:i], devs[i+1:]...)
			a.devices.Set(devs)
			a.selectedDev.Set(-1)
			a.target.Set(allDevices)
			a.rebuildTargets()
			a.saveProfile()
			a.logf("已删除设备："+name, "warn")
		}
	case confirmDeleteProfile:
		name := a.pendingProfile
		if a.store != nil && a.store.DeleteProfile(name) {
			a.reloadProfiles()
			a.applyProfile(a.store.ActiveName())
			a.logf("已删除档案："+name, "warn")
		}
	}
	a.confirm.Set(confirmNone)
}

// ---- history --------------------------------------------------------------

func (a *App) historyModal() {
	ui.Dialog(a.historyOpen, func(panel ui.Element) {
		panel.Label("历史报告").Style(s.Width(720), s.Height(520), s.Gap(12))
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text("历史报告").Style(s.FontSize(15), s.FontWeight(s.Bold))
			ui.Spacer()
			ui.Button("刷新").Style(s.FontSize(11)).OnClick(func() {
				a.historySelPath.Set("")
				if list, err := history.ListReports(); err == nil {
					a.historyList.Set(list)
				} else {
					a.historyList.Set(nil)
				}
			})
			ui.Button("关闭").Style(s.FontSize(11)).OnClick(func() { a.historyOpen.Set(false) })
		})

		ui.List(a.historyList, func(meta history.ReportMeta) string { return meta.Path }, func(meta history.ReportMeta, r ui.ListRow) {
			r.Element().ContextMenu(func(m *ui.Menu) {
				m.Item("查看").OnClick(func() { a.loadHistoryByPath(meta.Path) })
				m.Item("导出 CSV…").OnClick(func() { a.exportHistoryCSVByPath(meta.Path) })
			})
			ui.Column().Style(s.Padding(6, 10), s.Gap(2), s.Width(s.Fill)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
					ui.Text(meta.DeviceName).Style(s.FontSize(12), s.FontWeight(s.Bold), s.SingleLine(true))
					ui.Text(meta.Health).Style(s.FontSize(11), s.TextColor(statusColor(meta.Health)))
					ui.Spacer()
					ui.Text(meta.ModTime.Format("2006-01-02 15:04")).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
				})
				ui.Text(fmt.Sprintf("%s · %d 路", meta.IP, meta.Channels)).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			})
		}).Select(a.historySelPath).
			RowLabel(func(meta history.ReportMeta) string { return meta.DeviceName }).
			OnActivate(func(meta history.ReportMeta) { a.loadHistoryByPath(meta.Path) }).
			Label("历史报告").
			Style(s.Grow(1)).
			Children(func() {
				ui.Text("暂无历史报告").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})

		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("查看").
				Disabled(func() bool { return a.historySelPath.Get() == "" }).
				Style(s.MinWidth(80)).
				OnClick(func() { a.loadHistoryByPath(a.historySelPath.Peek()) })
			ui.Button("导出 CSV…").
				Disabled(func() bool { return a.historySelPath.Get() == "" }).
				Style(s.MinWidth(90)).
				OnClick(func() { a.exportHistoryCSVByPath(a.historySelPath.Peek()) })
		})
	})
}

func (a *App) loadHistoryByPath(path string) {
	if path == "" {
		return
	}
	rep, err := history.LoadReport(path)
	if err != nil || rep == nil {
		a.logf("读取历史报告失败", "error")
		return
	}
	a.cancelRunning()
	a.nextScanSeq()
	a.scanning.Set(false)
	a.singleCheck.Set(false)
	a.closeScanDone()
	a.warnExpanded.Set(false)
	reps := []model.Report{*rep}
	a.report.Set(rep)
	a.reports.Set(reps)
	a.resultDevice.Set(reportChoiceLabel(*rep, reps))
	a.diff.Set(nil)
	a.diffs.Set(map[string]*history.Diff{})
	a.selectedRecKey.Set("")
	a.historyOpen.Set(false)
	a.logf("已加载历史报告："+rep.DeviceName, "ok")
}

func (a *App) exportHistoryCSVByPath(path string) {
	if path == "" {
		return
	}
	rep, err := history.LoadReport(path)
	if err != nil || rep == nil {
		a.logf("读取历史报告失败", "error")
		return
	}
	a.exportReportCSV(rep, util.SafeFilename(rep.DeviceName, 60)+"-history.csv")
}

// ---- export ---------------------------------------------------------------

func (a *App) exportCurrentCSV() {
	rep := a.report.Peek()
	if rep == nil {
		return
	}
	a.exportReportCSV(rep, util.SafeFilename(rep.DeviceName, 60)+"-"+util.SafeFilename(rep.IP, 60)+".csv")
}

func (a *App) exportCurrentTXT() {
	rep := a.report.Peek()
	if rep == nil {
		return
	}
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       "导出 TXT 报告",
			DefaultPath: util.SafeFilename(rep.DeviceName, 60) + "-" + util.SafeFilename(rep.IP, 60) + ".txt",
			Filters:     []mygo.FileFilter{{Name: "Text", Extensions: []string{"txt"}}},
		})
		if err != nil || path == "" {
			return
		}
		if err := export.ExportTXT(path, *rep, ""); err != nil {
			a.logFromWorker("导出 TXT 失败: "+err.Error(), "error")
			return
		}
		a.post(func() { a.logf("已导出 TXT："+path, "ok") })
	}()
}

func (a *App) exportReportCSV(rep *model.Report, defaultName string) {
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       "导出 CSV 报告",
			DefaultPath: defaultName,
			Filters:     []mygo.FileFilter{{Name: "CSV", Extensions: []string{"csv"}}},
		})
		if err != nil || path == "" {
			return
		}
		if err := export.ExportCSV(path, *rep); err != nil {
			a.logFromWorker("导出 CSV 失败: "+err.Error(), "error")
			return
		}
		a.post(func() { a.logf("已导出 CSV："+path, "ok") })
	}()
}
