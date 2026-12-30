package app

import (
	"path"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const artMaxFileTabs = 16

// 标签只保留当前项目的相对路径。每次切换仍走原有读取流程，避免缓存过期内容。
func (st *artFilesState) openTab(file string) {
	if file == "" || c1ArtIsAbs(file) || c1ArtHasDotDot(file) || st.view.kind == artKindDir {
		return
	}
	if !slices.Contains(st.tabs, file) {
		if len(st.tabs) >= artMaxFileTabs {
			// 优先淘汰最旧的未修改标签，避免把未保存草稿挤出标签栏。
			if evict := slices.IndexFunc(st.tabs, func(p string) bool { return !st.isDirty(p) }); evict >= 0 {
				if st.docs != nil {
					delete(st.docs, st.tabs[evict])
				}
				st.tabs = slices.Delete(st.tabs, evict, evict+1)
			}
		}
		st.tabs = append(st.tabs, file)
	}
	st.revealTab = true
}

func (a *App) artSwitchTab(s *artState, file string) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	a.artSelectFile(s, file)
	if !s.explorerCollapsed {
		a.artRevealPath(s, file)
	}
}

// 关闭后台标签不触发文件读取；若存在未保存修改则先弹出确认。关闭当前标签优先显示右邻，其次左邻。
func (a *App) artCloseTab(s *artState, file string) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	if st.isDirty(file) {
		st.closeConfirmOpen = true
		st.closeConfirmPath = file
		return
	}
	a.artForceCloseTab(s, file)
}

func (a *App) artForceCloseTab(s *artState, file string) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	if st.docs != nil {
		delete(st.docs, file)
	}
	if st.closeConfirmPath == file {
		st.closeConfirmOpen, st.closeConfirmPath = false, ""
	}
	i := slices.Index(st.tabs, file)
	if i >= 0 {
		st.tabs = slices.Delete(st.tabs, i, i+1)
	}
	if st.view.path != file {
		return
	}
	if len(st.tabs) > 0 {
		if i < 0 || i == len(st.tabs) {
			i = len(st.tabs) - 1
		}
		a.artSwitchTab(s, st.tabs[i])
		return
	}
	st.view = artFileView{seq: st.view.seq + 1}
	st.selected, st.saveErr = "", ""
	st.extClient = nil
}

// artCloseOtherTabs 关闭除 keep 之外的其他标签；保留的脏标签先逐一提示。
func (a *App) artCloseOtherTabs(s *artState, keep string) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	var targets []string
	for _, f := range st.tabs {
		if f != keep {
			targets = append(targets, f)
		}
	}
	a.artCloseTabBatch(s, targets)
}

// artCloseRightTabs 关闭 file 右侧的所有标签。
func (a *App) artCloseRightTabs(s *artState, file string) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	idx := slices.Index(st.tabs, file)
	if idx < 0 || idx+1 >= len(st.tabs) {
		return
	}
	targets := append([]string(nil), st.tabs[idx+1:]...)
	a.artCloseTabBatch(s, targets)
}

// artCloseAllTabs 关闭全部标签页。
func (a *App) artCloseAllTabs(s *artState) {
	st := &s.files
	if st.editing || st.saving {
		return
	}
	targets := append([]string(nil), st.tabs...)
	a.artCloseTabBatch(s, targets)
}

func (a *App) artCloseTabBatch(s *artState, targets []string) {
	st := &s.files
	firstDirty := ""
	for _, f := range targets {
		if st.isDirty(f) {
			if firstDirty == "" {
				firstDirty = f
			}
			continue
		}
		a.artForceCloseTab(s, f)
	}
	if firstDirty != "" {
		st.closeConfirmOpen = true
		st.closeConfirmPath = firstDirty
	}
}

func artUnder(file, dir string) bool {
	return file == dir || strings.HasPrefix(file, dir+"/")
}

// 仅在工作区确认改名或移动成功后更新，避免将 src2 误认为 src 的子目录。
func (a *App) artMoveTabs(s *artState, old, dst string) {
	st := &s.files
	moved := func(file string) string {
		if artUnder(file, old) {
			return dst + strings.TrimPrefix(file, old)
		}
		return file
	}
	seen := make(map[string]bool, len(st.tabs))
	tabs := st.tabs[:0]
	for _, file := range st.tabs {
		next := moved(file)
		if !seen[next] {
			seen[next] = true
			tabs = append(tabs, next)
		}
		if next != file {
			if place, ok := st.places[file]; ok {
				st.places[next] = place
				delete(st.places, file)
			}
		}
	}
	st.tabs = tabs
	if st.docs != nil {
		nextDocs := make(map[string]*artCodeDoc, len(st.docs))
		for file, d := range st.docs {
			next := moved(file)
			if next != file && d.buf != nil {
				d.buf.SetLanguage(artEditorLang(next))
			}
			nextDocs[next] = d
		}
		st.docs = nextDocs
	}
	if st.closeConfirmPath != "" {
		st.closeConfirmPath = moved(st.closeConfirmPath)
	}
	st.selected = moved(st.selected)
	if next := moved(st.view.path); next != st.view.path {
		// 保留当前滚动位置，但文件类型可能已变，必须丢弃旧内容和解码结果。
		st.view = artFileView{path: next, seq: st.view.seq}
		a.artLoadFile(s, next, false)
		st.revealTab = true
	}
}

func (a *App) artDeleteTabs(s *artState, target string) {
	st := &s.files
	for file := range st.docs {
		if artUnder(file, target) {
			delete(st.docs, file)
		}
	}
	if st.closeConfirmPath != "" && artUnder(st.closeConfirmPath, target) {
		st.closeConfirmOpen, st.closeConfirmPath = false, ""
	}
	st.tabs = slices.DeleteFunc(st.tabs, func(file string) bool { return artUnder(file, target) })
	if artUnder(st.view.path, target) {
		st.saveSeq++
		st.editing, st.saving = false, false
		a.artForceCloseTab(s, st.view.path)
	}
}

// 同名时补上所在目录，悬停和辅助功能始终提供完整路径。
func artTabLabel(counts map[string]int, file string) string {
	base := path.Base(file)
	if counts[base] > 1 {
		return base + " · " + path.Dir(file)
	}
	return base
}

func (a *App) artFileTabs(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	if len(st.tabs) == 0 {
		return
	}
	var open, closeFile, closeOthers, closeRight string
	closeAll := false
	counts := make(map[string]int, len(st.tabs))
	for _, file := range st.tabs {
		counts[path.Base(file)]++
	}
	disabled := st.editing || st.saving
	ui.ScrollHorizontal(c.Key("art-file-tabs")).FillWidth().MinWidth(0).Height(30).Shrink(0).
		AlignItems(ui.Center).Background(p.Muted.Alpha(.25)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).
		Children(func() {
			for idx, file := range st.tabs {
				active := file == st.view.path
				tab := ui.Row(c.Key("art-file-tab:"+file)).Height(29).MaxWidth(190).Shrink(0).
					Padding(0, 4, 0, 8).Gap(4).AlignItems(ui.Center).BorderWidth(0, 1, 0, 0).BorderColor(p.Border)
				fg := p.MutedForeground
				if active {
					tab.Background(p.Background)
					fg = p.Foreground
					if st.revealTab {
						tab.ScrollIntoView()
						st.revealTab = false
					}
				} else if tab.Hovered() {
					tab.Background(rowHover(p))
					fg = p.Foreground
				}
				fPath := file
				hasRight := idx+1 < len(st.tabs)
				hasOthers := len(st.tabs) > 1
				tab.ContextMenu(func(m *ui.Menu) {
					if m.Item(artEditorT("artifactsUi.closeTab", "关闭", "Close")).Disabled(disabled).Chosen() {
						closeFile = fPath
					}
					if m.Item(artEditorT("artifactsUi.closeOtherTabs", "关闭其他标签页", "Close Others")).Disabled(disabled || !hasOthers).Chosen() {
						closeOthers = fPath
					}
					if m.Item(artEditorT("artifactsUi.closeRightTabs", "关闭右侧标签页", "Close to the Right")).Disabled(disabled || !hasRight).Chosen() {
						closeRight = fPath
					}
					if m.Item(artEditorT("artifactsUi.closeAllTabs", "全部关闭", "Close All")).Disabled(disabled).Chosen() {
						closeAll = true
					}
					m.Separator()
					if m.Item(artEditorT("fileExplorer.contextMenu.copyRelativePath", "复制相对路径", "Copy Relative Path")).Chosen() {
						c.WriteClipboard(fPath)
					}
				})
				tab.Children(func() {
					if active {
						ui.Box(c).Absolute().Left(0).Right(0).Top(0).Height(2).Background(p.Primary)
					}
					b := ui.ButtonBase(c.Key("open")).Height(28).MinWidth(0).Shrink(1).Gap(5).AlignItems(ui.Center).
						Label(file).Tooltip(file).Disabled(disabled)
					b.Children(func() {
						ui.Icon(c, artFileIcon(path.Base(file))).Size(13, 13).Shrink(0).TextColor(fg)
						ui.Text(c, artTabLabel(counts, file)).FontSize(textXs).LineHeight(lhXs).TextColor(fg).
							SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
					})
					if b.Clicked() {
						open = file
					}
					dirty := st.isDirty(file)
					if dirty && !tab.Hovered() {
						dot := ui.ButtonBase(c.Key("close")).Size(17, 17).Radius(radiusXs).
							Label(i18n.T("artifactsUi.closeTab", "Close tab")+" · "+file).
							Tooltip(artEditorT("artifactsUi.unsavedChanges", "未保存的更改", "Unsaved changes")).
							Disabled(disabled).Justify(ui.Center).AlignItems(ui.Center)
						dot.Children(func() {
							ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(p.Primary)
						})
						if dot.Clicked() || b.MiddleClicked() {
							closeFile = file
						}
					} else {
						x := artFIBtn{size: 17, radius: radiusXs, icon: 11, fg: p.MutedForeground, hoverFg: p.Foreground, disabled: disabled}
						if x.build(c.Key("close"), p, artFIX, i18n.T("artifactsUi.closeTab", "Close tab")+" · "+file).Clicked() || b.MiddleClicked() {
							closeFile = file
						}
					}
				})
			}
		})
	// 先完成这一帧的遍历，再改动标签切片。
	switch {
	case closeAll:
		a.artCloseAllTabs(s)
	case closeOthers != "":
		a.artCloseOtherTabs(s, closeOthers)
	case closeRight != "":
		a.artCloseRightTabs(s, closeRight)
	case closeFile != "":
		if closeFile == st.view.path {
			a.artUserCloseFile(s)
		} else {
			a.artCloseTab(s, closeFile)
		}
	case open != "":
		a.artSwitchTab(s, open)
	}
}
