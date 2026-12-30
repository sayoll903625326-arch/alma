package app

import (
	"context"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const artCodeEditorFontSize = 12

var (
	artFIFoldCode   = lucide(`<path d="M12 22v-6"></path><path d="M12 8V2"></path><path d="M4 12H2"></path><path d="M10 12H8"></path><path d="M16 12h-2"></path><path d="M22 12h-2"></path><path d="m15 19-3-3-3 3"></path><path d="m15 5-3 3-3-3"></path>`)
	artFIUnfoldCode = lucide(`<path d="M12 22v-6"></path><path d="M12 8V2"></path><path d="M4 12H2"></path><path d="M10 12H8"></path><path d="M16 12h-2"></path><path d="M22 12h-2"></path><path d="m15 16-3 3-3-3"></path><path d="m15 8-3-3-3 3"></path>`)
	artFIGitCompare = lucide(`<circle cx="18" cy="18" r="3"></circle><circle cx="6" cy="6" r="3"></circle><path d="M13 6h3a2 2 0 0 1 2 2v7"></path><path d="M11 18H8a2 2 0 0 1-2-2V9"></path>`)
)

// artEditorT 优先使用已有 i18n 词条，缺失时按界面语言回退到中英文，避免改动上游庞大的 locale JSON 文件。
func artEditorT(key, zh, en string, args ...any) string {
	fallback := en
	if strings.HasPrefix(i18n.Language(), "zh") {
		fallback = zh
	}
	return i18n.T(key, fallback, args...)
}

// artCodeDoc 保存单个工作区文本文件的编辑器会话，切标签时保留未保存草稿、光标、撤销历史、折叠和滚动位置。
type artCodeDoc struct {
	ed          editor.State
	buf         *editor.Buffer
	disk        string
	diskBuf     *editor.Buffer
	diff        editor.DiffState
	showDiff    bool
	saving      bool
	saveSeq     int
	saveErr     string
	external    bool
	byAI        bool
	aiWriting   bool
	aiUpdatedAt time.Time
	savedAt     time.Time
	lastY       float32
	initedY     bool
}

func (d *artCodeDoc) dirty() bool {
	return d != nil && d.buf != nil && d.buf.Modified()
}

func (d *artCodeDoc) text() string {
	if d == nil || d.buf == nil {
		return ""
	}
	var b strings.Builder
	_, _ = d.buf.WriteTo(&b)
	return b.String()
}

func (st *artFilesState) doc(file string) *artCodeDoc {
	if file == "" || st.docs == nil {
		return nil
	}
	return st.docs[file]
}

func (st *artFilesState) isDirty(file string) bool {
	return st.doc(file).dirty()
}

func (st *artFilesState) currentDoc() *artCodeDoc {
	return st.doc(st.view.path)
}

func (st *artFilesState) currentDocDirty() bool {
	return st.currentDoc().dirty()
}

// artCodeEditorFocused 判断焦点是否位于右侧工作区面板的代码编辑器区域内（含查找栏、跳转行栏与顶部工具栏）。
func (a *App) artCodeEditorFocused() bool {
	s := a.artS()
	if s == nil || !s.open || s.tab != artTabFiles {
		return false
	}
	st := &s.files
	if !st.inEditor {
		return false
	}
	v := &st.view
	if !a.artUseCodeEditor(s, v) || st.editing {
		return false
	}
	if (artIsMarkdown(v.path) || artIsDelimited(v.path)) && !st.mdCode {
		return false
	}
	return true
}

// artCodeEditorTextFocused 判断焦点是否位于代码编辑器正文内，用于仅在写代码时让渡 ⌘D、⌘L 等全局快捷键。
func (a *App) artCodeEditorTextFocused() bool {
	if !a.artCodeEditorFocused() {
		return false
	}
	d := a.artS().files.currentDoc()
	return d != nil && d.ed.Focused()
}

// artEditorLang 返回文件对应的代码高亮与编辑语言，涵盖主流编程语言与配置文件。
func artEditorLang(file string) *editor.Language {
	if l := editor.LanguageFor(file); l != nil {
		return l
	}
	return fa3FileLang(file)
}

// artUseCodeEditor 判断当前文件是否应直接使用可编辑代码编辑器。
func (a *App) artUseCodeEditor(s *artState, v *artFileView) bool {
	if v.kind != artKindText || v.content == nil || v.missing || v.loading || v.tooLarge() || v.content.Truncated {
		return false
	}
	if s.wsID == "" || c1ArtIsAbs(v.path) {
		return false
	}
	// AI 正在流式写入时：若用户已有未保存修改，仍留在编辑器内展示冲突提示；否则走流式只读跟随视图。
	if a.c1ArtViewStreaming(v) && !s.files.isDirty(v.path) {
		return false
	}
	return true
}

func (a *App) artEnsureDoc(s *artState, file, content string) *artCodeDoc {
	st := &s.files
	if st.docs == nil {
		st.docs = map[string]*artCodeDoc{}
	}
	d := st.docs[file]
	if d == nil {
		buf := editor.NewBuffer(content)
		buf.SetLanguage(artEditorLang(file))
		d = &artCodeDoc{
			buf:  buf,
			disk: content,
		}
		d.ed.Buffer = buf
		st.docs[file] = d
		return d
	}
	if d.buf == nil {
		d.buf = editor.NewBuffer(content)
		d.buf.SetLanguage(artEditorLang(file))
		d.ed.Buffer = d.buf
		d.disk = content
	}
	return d
}

// artLikelyFromAI 判断当前磁盘变更是否很可能由正在运行或刚完成的 AI 工具触发。
func (a *App) artLikelyFromAI(file string) bool {
	if a.c1ArtStreamFileAt(file) != nil {
		return true
	}
	if a.current != "" && a.generating[a.current] {
		return true
	}
	if a.c1Art().stream.viewPath == file {
		return true
	}
	return false
}

// artSyncDocFromDisk 将磁盘最新内容同步到编辑器缓冲；有未保存修改时不覆盖草稿，标记冲突来源（AI 或外部）。
func (a *App) artSyncDocFromDisk(s *artState, file, content string, fromAI bool) {
	st := &s.files
	if file == "" || s.wsID == "" || c1ArtIsAbs(file) {
		return
	}
	d := st.doc(file)
	if d == nil {
		a.artEnsureDoc(s, file, content)
		return
	}
	d.aiWriting = false
	if d.dirty() {
		if content != d.disk {
			d.disk = content
			if d.diskBuf != nil {
				d.diskBuf.Reset(content)
			}
			d.external = true
			if fromAI {
				d.byAI = true
			}
		}
		return
	}
	d.external = false
	d.byAI = false
	d.showDiff = false
	if content != d.disk || d.text() != content {
		d.disk = content
		if d.diskBuf != nil {
			d.diskBuf.Reset(content)
		}
		d.buf.Reset(content)
		d.buf.SetLanguage(artEditorLang(file))
		if fromAI {
			d.aiUpdatedAt = time.Now()
		}
	}
}

// artSaveDoc 将指定文件的编辑器内容异步写回工作区。
func (a *App) artSaveDoc(s *artState, file string, closeAfter bool) {
	st := &s.files
	d := st.doc(file)
	if d == nil || d.saving || s.cl(a) == nil || s.wsID == "" {
		return
	}
	d.saving = true
	d.saveErr = ""
	d.saveSeq++
	seq := d.saveSeq
	cl, wsID, text := s.cl(a), s.wsID, d.text()
	go func() {
		ctx, cancel := context.WithTimeout(artCtx(a), 30*time.Second)
		defer cancel()
		err := cl.ArtSaveFile(ctx, wsID, file, text)
		a.update(func() {
			if s.wsID != wsID || st.doc(file) != d || d.saveSeq != seq {
				return
			}
			d.saving = false
			if err != nil {
				d.saveErr = err.Error()
				return
			}
			d.disk = text
			if d.diskBuf != nil {
				d.diskBuf.Reset(text)
			}
			d.external = false
			d.byAI = false
			d.aiWriting = false
			d.showDiff = false
			d.savedAt = time.Now()
			if d.text() == text {
				d.buf.MarkSaved()
			}
			if st.view.path == file {
				if st.view.content != nil {
					cp := *st.view.content
					cp.Content = text
					cp.Size = int64(len(text))
					st.view.content = &cp
				} else {
					st.view.content = &api.ArtFileContent{Path: file, Content: text, Size: int64(len(text))}
				}
			}
			if closeAfter && !d.dirty() {
				a.artForceCloseTab(s, file)
			}
		})
	}()
}

// artRevertDoc 放弃未保存修改，恢复到磁盘（或 AI）最新内容。
func (a *App) artRevertDoc(s *artState, file string) {
	st := &s.files
	d := st.doc(file)
	if d == nil || d.saving {
		return
	}
	d.saveErr = ""
	d.external = false
	d.byAI = false
	d.aiWriting = false
	d.showDiff = false
	d.buf.Reset(d.disk)
	if st.view.path == file && st.view.content != nil {
		cp := *st.view.content
		cp.Content = d.disk
		cp.Size = int64(len(d.disk))
		st.view.content = &cp
	}
}

// artEditorTheme 根据当前 Alma 调色板与代码主题生成并缓存 editor.Theme。
func (a *App) artEditorTheme(p *theme.Palette, st *artFilesState) *editor.Theme {
	gen := a.x2ThemeGen(p)
	bg := fa3CodeBg(p)
	if st.edTheme != nil && st.edThemeDark == p.Dark && st.edThemeGen == gen && st.edThemeBg == bg && st.edThemePrimary == p.Primary {
		return st.edTheme
	}
	ct := editor.DefaultTheme(p.UI())
	pal := x2CodePal(p.Dark)
	ct.Background = bg
	ct.Text = pal[artRText]
	ct.LineNumber = p.MutedForeground.Alpha(0.45)
	ct.ActiveLineNumber = p.Foreground.Alpha(0.85)
	if p.Dark {
		ct.ActiveLine = p.Muted.Alpha(0.28)
		ct.Selection = p.Primary.Alpha(0.28)
		ct.InactiveSelection = p.Muted.Alpha(0.35)
		ct.Match = ui.Hex("#facc15").Alpha(0.28)
		ct.CurrentMatch = ui.Hex("#fb923c").Alpha(0.45)
	} else {
		ct.ActiveLine = p.Muted.Alpha(0.42)
		ct.Selection = p.Primary.Alpha(0.2)
		ct.InactiveSelection = p.Muted.Alpha(0.5)
		ct.Match = ui.Hex("#facc15").Alpha(0.38)
		ct.CurrentMatch = ui.Hex("#fb923c").Alpha(0.5)
	}
	ct.Cursor = p.Primary
	ct.MatchingBracket = p.Primary.Alpha(0.35)
	ct.IndentGuide = p.Border.Alpha(0.35)
	ct.ActiveIndentGuide = p.MutedForeground.Alpha(0.45)

	setTok := func(k editor.TokenKind, r artRole, italic bool) {
		ct.Tokens[k] = editor.TokenStyle{Color: pal[r], Italic: italic}
	}
	setTok(editor.TokenText, artRText, false)
	setTok(editor.TokenKeyword, artRKeyword, false)
	setTok(editor.TokenType, artRType, false)
	setTok(editor.TokenFunction, artRFunction, false)
	setTok(editor.TokenVariable, artRVariable, false)
	setTok(editor.TokenProperty, artRProperty, false)
	setTok(editor.TokenConstant, artRConstant, false)
	setTok(editor.TokenNumber, artRNumber, false)
	setTok(editor.TokenString, artRString, false)
	setTok(editor.TokenEscape, artREscape, false)
	setTok(editor.TokenRegexp, artREscape, false)
	setTok(editor.TokenComment, artRComment, true)
	setTok(editor.TokenOperator, artROperator, false)
	setTok(editor.TokenPunctuation, artRPunct, false)
	setTok(editor.TokenTag, artRTag, false)
	setTok(editor.TokenAttribute, artRAttribute, false)
	setTok(editor.TokenMeta, artRMeta, false)
	setTok(editor.TokenHeading, artRHeading, false)
	setTok(editor.TokenStrong, artRHeading, false)
	setTok(editor.TokenLink, artRLink, false)
	setTok(editor.TokenCode, artRCode, false)
	setTok(editor.TokenInserted, artRInserted, false)
	setTok(editor.TokenDeleted, artRDeleted, false)

	st.edTheme = ct
	st.edThemeDark = p.Dark
	st.edThemeGen = gen
	st.edThemeBg = bg
	st.edThemePrimary = p.Primary
	return ct
}

func artSaveShortcut(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyS {
		return false
	}
	if runtime.GOOS == "darwin" {
		return ev.Mods == ui.Super
	}
	return ev.Mods == ui.Ctrl
}

func artCloseTabShortcut(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || ev.Key != ui.KeyW {
		return false
	}
	if runtime.GOOS == "darwin" {
		return ev.Mods == ui.Super
	}
	return ev.Mods == ui.Ctrl
}

// artRenderFindBar 定制贴合 Alma 主题、适配窄侧栏且完整中文化的查找与替换浮层。
func (a *App) artRenderFindBar(c *ui.Context, p *theme.Palette, s *artState, file string, bar ui.Element, f *editor.FindBar) {
	maxW := float32(390)
	if s.files.editorBounds.W > 120 {
		maxW = min(400, max(240, s.files.editorBounds.W-24))
	}
	bar.MaxWidth(maxW).Gap(4).Padding(6).Background(p.Popover).Border(1, p.Border).Radius(radiusMd).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.22))

	toggleBtn := func(key string, on *bool, label, tip string) {
		b := ui.ToggleBase(c.Key(key), on).Size(20, 20).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).
			Label(tip).Tooltip(tip).KeepFocus()
		fg := p.MutedForeground
		if *on {
			b.Background(p.Primary.Alpha(0.18))
			fg = p.Primary
		} else if b.Hovered() {
			b.Background(rowHover(p))
			fg = p.Foreground
		}
		b.Children(func() {
			ui.Text(c, label).Font(theme.FontMono).FontSize(10.5).FontWeight(500).TextColor(fg).Unselectable()
		})
	}
	iconBtn := func(key, label, tip string) ui.Element {
		b := ui.ButtonBase(c.Key(key)).Size(20, 20).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).
			Label(tip).Tooltip(tip).KeepFocus()
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(rowHover(p))
			fg = p.Foreground
		}
		b.Children(func() {
			ui.Text(c, label).FontSize(11).TextColor(fg).Unselectable()
		})
		return b
	}

	count, cur := f.Matches()
	status := ""
	statusColor := p.MutedForeground
	switch {
	case f.Err() != nil:
		status = artEditorT("artifactsUi.invalidRegex", "正则无效", "Invalid")
		statusColor = p.Destructive
	case *f.Query() != "" && count == 0:
		status = artEditorT("artifactsUi.noResults", "无结果", "No results")
		statusColor = p.Destructive
	case count > 0:
		status = strconv.Itoa(cur+1) + "/" + strconv.Itoa(count)
	}

	bar.Children(func() {
		ui.Row(c.Key("fb-find")).FillWidth().Gap(3).AlignItems(ui.Center).Children(func() {
			if f.CanReplace() {
				arrow := artFIChevronRight
				if f.Replacing() {
					arrow = artFIChevronDown
				}
				tb := ui.ButtonBase(c.Key("fb-tog-rep")).Size(18, 20).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Center).
					Tooltip(artEditorT("artifactsUi.toggleReplace", "切换替换 (⌥⌘F)", "Toggle replace")).KeepFocus()
				if tb.Hovered() {
					tb.Background(rowHover(p))
				}
				tb.Children(func() {
					ui.Icon(c, arrow).Size(11, 11).TextColor(p.MutedForeground)
				})
				if tb.Clicked() {
					f.SetReplacing(!f.Replacing())
				}
			}
			in := ui.TextInputBase(c.Key("fb-q"), f.Query()).Grow(1).Shrink(1).MinWidth(80).Height(22).
				Placeholder(artEditorT("artifactsUi.findPlaceholder", "查找…", "Find…")).
				PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).
				Padding(2, 6).Background(p.Background).Border(1, p.Border).Radius(radiusSm).FontSize(textXs).
				Label(artEditorT("artifactsUi.find", "查找", "Find"))
			f.QueryInput(in)
			if in.Shortcut(ui.Cmd, ui.KeyS) {
				a.artSaveDoc(s, file, false)
			}
			toggleBtn("fb-case", f.CaseSensitive(), "Aa", artEditorT("projectSearch.matchCase", "区分大小写", "Match case"))
			toggleBtn("fb-word", f.WholeWord(), "ab", artEditorT("projectSearch.wholeWord", "全词匹配", "Match whole word"))
			toggleBtn("fb-regex", f.Regexp(), ".*", artEditorT("projectSearch.regex", "使用正则表达式", "Use regular expression"))
			if status != "" {
				ui.Text(c, status).Font(theme.FontMono).FontSize(10).TextColor(statusColor).FontFeatures("tnum").
					Padding(0, 2).NoWrap().Shrink(0).Unselectable()
			}
			if iconBtn("fb-prev", "↑", artEditorT("artifactsUi.prevMatch", "上一个匹配 (⇧↩)", "Previous match")).Clicked() {
				f.Previous()
			}
			if iconBtn("fb-next", "↓", artEditorT("artifactsUi.nextMatch", "下一个匹配 (↩)", "Next match")).Clicked() {
				f.Next()
			}
			if iconBtn("fb-close", "✕", artEditorT("common.close", "关闭 (Esc)", "Close")).Clicked() {
				f.Close()
			}
		})
		if f.Replacing() {
			ui.Row(c.Key("fb-rep")).FillWidth().Gap(3).Padding(0, 0, 0, 21).AlignItems(ui.Center).Children(func() {
				rin := ui.TextInputBase(c.Key("fb-r"), f.Replacement()).Grow(1).Shrink(1).MinWidth(80).Height(22).
					Placeholder(artEditorT("artifactsUi.replacePlaceholder", "替换为…", "Replace…")).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).
					Padding(2, 6).Background(p.Background).Border(1, p.Border).Radius(radiusSm).FontSize(textXs).
					Label(artEditorT("artifactsUi.replace", "替换", "Replace"))
				f.ReplacementInput(rin)
				if rin.Shortcut(ui.Cmd, ui.KeyS) {
					a.artSaveDoc(s, file, false)
				}
				r1 := ui.ButtonBase(c.Key("fb-r1")).Height(22).Padding(0, 6).Radius(radiusSm).Border(1, p.Border).Shrink(0).
					Tooltip(artEditorT("artifactsUi.replaceOne", "替换当前匹配 (↩)", "Replace")).KeepFocus()
				if r1.Hovered() {
					r1.Background(rowHover(p))
				}
				r1.Children(func() {
					ui.Text(c, artEditorT("artifactsUi.replace", "替换", "Replace")).FontSize(11).TextColor(p.Foreground).NoWrap()
				})
				if r1.Clicked() {
					f.Replace()
				}
				ra := ui.ButtonBase(c.Key("fb-ra")).Height(22).Padding(0, 6).Radius(radiusSm).Background(p.Primary.Alpha(0.15)).Shrink(0).
					Tooltip(artEditorT("artifactsUi.replaceAllTip", "全部替换 (⌘↩)", "Replace all")).KeepFocus()
				if ra.Hovered() {
					ra.Background(p.Primary.Alpha(0.24))
				}
				ra.Children(func() {
					ui.Text(c, artEditorT("artifactsUi.replaceAll", "全部替换", "Replace All")).FontSize(11).TextColor(p.Primary).NoWrap()
				})
				if ra.Clicked() {
					f.ReplaceAll()
				}
			})
		}
	})
}

// artRenderGoToLine 定制贴合 Alma 主题且中文化的行号跳转浮层。
func (a *App) artRenderGoToLine(c *ui.Context, p *theme.Palette, s *artState, bar ui.Element, g *editor.GoToLineBar) {
	maxW := float32(310)
	if s.files.editorBounds.W > 120 {
		maxW = min(320, max(220, s.files.editorBounds.W-24))
	}
	bar.Row().MaxWidth(maxW).Gap(6).AlignItems(ui.Center).Padding(6, 8).Background(p.Popover).
		Border(1, p.Border).Radius(radiusMd).Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.22))
	bar.Children(func() {
		ph := artEditorT("artifactsUi.gotoPlaceholder", "输入行号 (1-{{max}}) 或 行:列", "Line (1-{{max}}) or line:col", "max", strconv.Itoa(g.LineCount()))
		in := ui.TextInputBase(c.Key("gtl-in"), g.Text()).Grow(1).Shrink(1).MinWidth(130).Height(22).
			Placeholder(ph).PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).
			Padding(2, 6).Background(p.Background).Border(1, p.Border).Radius(radiusSm).FontSize(textXs).
			Label(artEditorT("artifactsUi.gotoLine", "跳转到行", "Go to line"))
		g.Input(in)
		cur := g.Cursor()
		ui.Text(c, strconv.Itoa(cur.Line+1)+"/"+strconv.Itoa(g.LineCount())).Font(theme.FontMono).
			FontSize(10.5).TextColor(p.MutedForeground).FontFeatures("tnum").NoWrap().Shrink(0).Unselectable()
	})
}

// artCodeConflictBanner 渲染 AI 流式写入或磁盘变更导致的冲突提醒条，并提供一键 Diff 对比。
func (a *App) artCodeConflictBanner(c *ui.Context, p *theme.Palette, s *artState, file string, d *artCodeDoc) {
	if !d.dirty() || (!d.external && !d.aiWriting) {
		return
	}
	fg := ui.Hex("#9a6700")
	bg := ui.Hex("#f59e0b").Alpha(0.11)
	borderCol := ui.Hex("#f59e0b").Alpha(0.35)
	if p.Dark {
		fg = ui.Hex("#fbbf24")
		bg = ui.Hex("#f59e0b").Alpha(0.14)
	}
	ui.Row(c.Key("art-ed-conflict")).Shrink(0).FillWidth().Padding(5, 9.75).Gap(6).AlignItems(ui.Center).
		Background(bg).BorderWidth(0, 0, 1, 0).BorderColor(borderCol).Children(func() {
		icon := artFIFileWarning
		if d.byAI || d.aiWriting {
			icon = artFIWandSparkles
		}
		ui.Icon(c, icon).Size(12, 12).TextColor(fg).Shrink(0)
		var msg string
		switch {
		case d.aiWriting:
			msg = artEditorT("artifactsUi.aiWritingConflict", "AI 正在修改此文件，已保护你的未保存更改，等待写入完成…", "AI is editing this file; your unsaved edits are protected…")
		case d.byAI:
			msg = artEditorT("artifactsUi.aiChangedConflict", "AI 已修改此文件，与你的未保存更改存在冲突。", "AI modified this file while you have unsaved edits.")
		default:
			msg = artEditorT("artifactsUi.fileChangedOnDisk", "文件已在磁盘上被修改，与你的未保存更改存在冲突。", "File changed on disk while you have unsaved edits.")
		}
		ui.Text(c, msg).FontSize(11).LineHeight(1.35).TextColor(fg).Grow(1).MinWidth(0)
		if d.external && !d.aiWriting {
			diffLabel := artEditorT("artifactsUi.compareDiff", "查看差异", "Compare Diff")
			if d.showDiff {
				diffLabel = artEditorT("artifactsUi.backToEditor", "返回编辑", "Back to Editor")
			}
			db := ui.ButtonBase(c.Key("ext-diff")).Radius(radiusSm).Padding(2, 6.5).Gap(3.5).AlignItems(ui.Center).
				Background(p.Primary.Alpha(0.16)).Shrink(0)
			if db.Hovered() {
				db.Background(p.Primary.Alpha(0.24))
			}
			db.Children(func() {
				ui.Icon(c, artFIGitCompare).Size(10.5, 10.5).TextColor(p.Primary)
				ui.Text(c, diffLabel).FontSize(11).TextColor(p.Primary).NoWrap()
			})
			if db.Clicked() {
				d.showDiff = !d.showDiff
				if d.showDiff {
					a.artPrepareConflictDiff(file, d)
				}
			}

			reloadLabel := artEditorT("artifactsUi.useDiskVersion", "采用磁盘版", "Use Disk")
			if d.byAI {
				reloadLabel = artEditorT("artifactsUi.useAIVersion", "采用 AI 版", "Use AI Version")
			}
			rb := ui.ButtonBase(c.Key("ext-reload")).Radius(radiusSm).Padding(2, 6).Border(1, p.Border).Shrink(0)
			if rb.Hovered() {
				rb.Background(rowHover(p))
			}
			rb.Children(func() {
				ui.Text(c, reloadLabel).FontSize(11).TextColor(p.Foreground).NoWrap()
			})
			if rb.Clicked() {
				a.artRevertDoc(s, file)
			}

			kb := ui.ButtonBase(c.Key("ext-keep")).Radius(radiusSm).Padding(2, 6).Shrink(0)
			if kb.Hovered() {
				kb.Background(rowHover(p))
			}
			kb.Children(func() {
				ui.Text(c, artEditorT("artifactsUi.keepMine", "保留我的", "Keep Mine")).FontSize(11).TextColor(p.MutedForeground).NoWrap()
			})
			if kb.Clicked() {
				d.external = false
				d.byAI = false
				d.showDiff = false
			}
		}
	})
}

func (a *App) artPrepareConflictDiff(file string, d *artCodeDoc) {
	if d.diskBuf == nil {
		d.diskBuf = editor.NewBuffer(d.disk)
		d.diskBuf.SetLanguage(artEditorLang(file))
	} else {
		var b strings.Builder
		_, _ = d.diskBuf.WriteTo(&b)
		if b.String() != d.disk {
			d.diskBuf.Reset(d.disk)
		}
	}
	d.diff.Old = d.diskBuf
	d.diff.New = d.buf
	d.diff.Editable = true
	d.diff.HunkActions = true
	d.diff.ExpandUnchanged = false
}

// artCodeEditor 渲染 VS Code 风格的直接可编辑代码编辑器（含查找替换、行号跳转、代码折叠、冲突 Diff 和状态栏）。
func (a *App) artCodeEditor(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.files
	v := &st.view
	file := v.path
	d := a.artEnsureDoc(s, file, v.content.Content)
	if d.buf.Language() == nil {
		if lang := artEditorLang(file); lang != nil {
			d.buf.SetLanguage(lang)
		}
	}

	// AI / 外部冲突提醒条
	a.artCodeConflictBanner(c, p, s, file, d)

	edTheme := a.artEditorTheme(p, st)
	d.ed.Font = ui.Font{Family: a.uiCodeFont(), Size: artCodeEditorFontSize}
	d.ed.LineHeight = 1.5
	d.ed.SoftWrap = st.wrap
	d.ed.NoFolding = false
	d.ed.ReadOnly = d.saving
	d.ed.Label = path.Base(file)
	d.ed.Theme = edTheme
	d.ed.RenderFindBar = func(fc *ui.Context, bar ui.Element, f *editor.FindBar) {
		a.artRenderFindBar(fc, p, s, file, bar, f)
	}
	d.ed.RenderGoToLine = func(gc *ui.Context, bar ui.Element, g *editor.GoToLineBar) {
		a.artRenderGoToLine(gc, p, s, bar, g)
	}
	d.ed.OnInput = func(ev ui.InputEvent) bool {
		if artSaveShortcut(ev) {
			a.artSaveDoc(s, file, false)
			return true
		}
		if artCloseTabShortcut(ev) {
			a.artUserCloseFile(s)
			return true
		}
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyZ && ev.Mods == ui.Alt {
			st.wrap = !st.wrap
			artPrefSet("alma.filePreview.wordWrap", st.wrap)
			return true
		}
		return false
	}
	d.ed.ContextMenu = func(m *ui.Menu) {
		selText := d.ed.SelectedText()
		hd := a.hdQuoteDraft()
		if selText != "" && (s.threadID != "" || hd != nil) {
			sel := d.ed.Selection()
			startLine := d.buf.Pos(min(sel.Anchor, sel.Head)).Line + 1
			endLine := d.buf.Pos(max(sel.Anchor, sel.Head)).Line + 1
			m.Separator()
			if m.Item(i18n.T("references.actions.quoteSelection", "Quote selection")).Chosen() {
				fq := &tkQuote{filePath: file, content: selText, start: startLine, end: endLine}
				if hd != nil {
					a.hdQuoteFile(hd, fq)
				} else {
					a.tkSetQuote(fq)
				}
			}
		}
		m.Separator()
		if m.Item(artEditorT("artifactsUi.findAndReplace", "查找与替换…", "Find and Replace…")).Chosen() {
			d.ed.Run(editor.FindReplace)
		}
		if m.Item(artEditorT("artifactsUi.gotoLineMenu", "跳转到行…", "Go to Line…")).Chosen() {
			d.ed.Run(editor.GoToLine)
		}
		m.Separator()
		if m.Item(artEditorT("artifactsUi.foldBlock", "折叠当前代码块", "Fold Block")).Chosen() {
			d.ed.Run(editor.Fold)
		}
		if m.Item(artEditorT("artifactsUi.unfoldBlock", "展开当前代码块", "Unfold Block")).Chosen() {
			d.ed.Run(editor.Unfold)
		}
		if m.Item(artEditorT("artifactsUi.foldAll", "全部折叠", "Fold All")).Chosen() {
			d.ed.Run(editor.FoldAll)
		}
		if m.Item(artEditorT("artifactsUi.unfoldAll", "全部展开", "Unfold All")).Chosen() {
			d.ed.Run(editor.UnfoldAll)
		}
	}

	// 处理全局搜索或外部跳转行与闪动高亮
	if st.gotoLine > 0 && st.gotoPath == file {
		line := max(1, min(st.gotoLine, d.buf.LineCount()))
		st.flashLine, st.flashAt = line, c.Now()
		st.gotoPath, st.gotoLine = "", 0
		d.showDiff = false
		d.ed.Unfold(line - 1)
		d.ed.GoTo(editor.Pos{Line: line - 1})
		d.ed.ScrollTo(line - 1)
	}
	d.ed.LineBackgrounds = nil
	if st.flashLine > 0 && !st.flashAt.IsZero() {
		age := c.Now().Sub(st.flashAt)
		if age < 1600*time.Millisecond {
			alpha := float32(0.24) * float32(1-float64(age)/float64(1600*time.Millisecond))
			d.ed.LineBackgrounds = []editor.LineBackground{{First: st.flashLine - 1, Last: st.flashLine - 1, Color: p.Primary.Alpha(alpha)}}
			c.After(50 * time.Millisecond)
		} else {
			st.flashLine = 0
		}
	}

	if d.showDiff && d.dirty() && d.external {
		a.artPrepareConflictDiff(file, d)
		d.diff.Font = d.ed.Font
		d.diff.LineHeight = 1.5
		d.diff.Wrap = st.wrap
		d.diff.Theme = edTheme
		if st.editorBounds.W > 0 && st.editorBounds.W < 640 {
			d.diff.Layout = editor.DiffUnified
		} else {
			d.diff.Layout = editor.DiffSplit
		}
		ui.Row(c.Key("art-diff-legend")).Height(22).Shrink(0).FillWidth().Padding(0, 9.75).Gap(8).AlignItems(ui.Center).
			Background(p.Muted.Alpha(0.35)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			oldLabel := artEditorT("artifactsUi.diffOldDisk", "旧侧：磁盘最新版本", "Old: Latest on disk")
			if d.byAI {
				oldLabel = artEditorT("artifactsUi.diffOldAI", "旧侧：AI 最新写入", "Old: Latest from AI")
			}
			ui.Text(c, oldLabel).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
			ui.Text(c, "↔").FontSize(10.5).TextColor(p.MutedForeground).Unselectable()
			ui.Text(c, artEditorT("artifactsUi.diffNewMine", "新侧：你的未保存编辑（可直接修改，⌘S 保存）", "New: Your unsaved edits (editable, ⌘S to save)")).
				FontSize(10.5).TextColor(p.Foreground).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…").Unselectable()
		})
		diffEl := editor.DiffView(c.Key("art-code-diff:"+file), &d.diff).Grow(1).FillWidth().MinHeight(0)
		st.editorBounds = diffEl.Bounds()
	} else {
		// 与 st.codeScroll.Y 双向同步，兼容切换文件恢复滚动位置和外部控制
		if !d.initedY || st.codeScroll.Y != d.lastY {
			d.ed.SetScrollY(float64(max(0, st.codeScroll.Y)))
			d.initedY = true
		}
		edEl := editor.View(c.Key("art-code-ed:"+file), &d.ed).Grow(1).FillWidth().MinHeight(0)
		if st.edFocusPath == file {
			edEl.Focus()
			st.edFocusPath = ""
		}
		st.editorBounds = edEl.Bounds()
		d.lastY = float32(d.ed.ScrollY())
		st.codeScroll.Y = d.lastY
	}

	// 底部 VS Code 风格状态栏
	a.artEditorStatusBar(c, p, s, file, d)
}

func (a *App) artEditorStatusBar(c *ui.Context, p *theme.Palette, s *artState, file string, d *artCodeDoc) {
	pos := d.ed.CursorPos()
	selLen := len([]rune(d.ed.SelectedText()))
	langName := artEditorT("artifactsUi.plainText", "纯文本", "Plain Text")
	if l := d.buf.Language(); l != nil && l.Name != "" {
		langName = l.Name
	}
	eol := "LF"
	if d.buf.LineEnding() == "\r\n" {
		eol = "CRLF"
	}
	saveKey := "⌘S"
	findKey := "⌘F"
	gotoKey := "⌃G"
	if runtime.GOOS != "darwin" {
		saveKey = "Ctrl+S"
		findKey = "Ctrl+F"
		gotoKey = "Ctrl+G"
	}
	dirty := d.dirty()
	recentlySaved := !dirty && !d.saving && !d.savedAt.IsZero() && time.Since(d.savedAt) < 2*time.Second
	if recentlySaved {
		c.After(2 * time.Second)
	}
	recentlyAI := !dirty && !d.saving && !d.aiUpdatedAt.IsZero() && time.Since(d.aiUpdatedAt) < 4*time.Second
	if recentlyAI {
		c.After(4 * time.Second)
	}

	ui.Row(c.Key("art-ed-status")).Height(22).Shrink(0).FillWidth().Padding(0, 8).Gap(8).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		// 可点击的行列号：点击直接弹出跳转到行（与 VS Code 一致）
		loc := "Ln " + strconv.Itoa(pos.Line+1) + ", Col " + strconv.Itoa(pos.Col+1)
		if selLen > 0 {
			loc += " (" + strconv.Itoa(selLen) + ")"
		}
		lb := ui.ButtonBase(c.Key("ed-st-goto")).Height(18).Padding(0, 4).Radius(radiusXs).AlignItems(ui.Center).
			Label(artEditorT("artifactsUi.gotoLine", "跳转到行", "Go to line")).
			Tooltip(artEditorT("artifactsUi.gotoLineTip", "点击跳转到指定行 ("+gotoKey+")", "Go to line ("+gotoKey+")"))
		lfg := p.MutedForeground
		if lb.Hovered() {
			lb.Background(rowHover(p))
			lfg = p.Foreground
		}
		lb.Children(func() {
			ui.Text(c, loc).Font(theme.FontMono).FontSize(10.5).TextColor(lfg).NoWrap().Unselectable()
		})
		if lb.Clicked() {
			d.showDiff = false
			d.ed.Run(editor.GoToLine)
		}

		switch {
		case d.saving:
			ui.Text(c, artEditorT("artifactsUi.saving", "保存中…", "Saving…")).FontSize(10.5).TextColor(p.Primary).NoWrap().Unselectable()
		case dirty && (d.external || d.aiWriting):
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(ui.Hex("#f59e0b"))
				ui.Text(c, artEditorT("artifactsUi.conflictShort", "存在冲突", "Conflict")).FontSize(10.5).TextColor(ui.Hex("#f59e0b")).NoWrap().Unselectable()
			})
		case dirty:
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(p.Primary)
				ui.Text(c, artEditorT("artifactsUi.unsaved", "未保存", "Modified")).FontSize(10.5).TextColor(p.Foreground).NoWrap().Unselectable()
			})
		case recentlyAI:
			ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, artFIWandSparkles).Size(10, 10).TextColor(p.Primary)
				ui.Text(c, artEditorT("artifactsUi.aiUpdated", "AI 已更新", "Updated by AI")).FontSize(10.5).TextColor(p.Primary).NoWrap().Unselectable()
			})
		case recentlySaved:
			ui.Text(c, artEditorT("artifactsUi.saved", "已保存", "Saved")).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
		}
		ui.Spacer(c)
		if folded := len(d.ed.Folded()); folded > 0 {
			fb := ui.ButtonBase(c.Key("ed-st-unfold")).Height(18).Padding(0, 4).Radius(radiusXs).AlignItems(ui.Center).
				Tooltip(artEditorT("artifactsUi.clickUnfoldAll", "点击展开全部折叠块", "Click to unfold all"))
			if fb.Hovered() {
				fb.Background(rowHover(p))
			}
			fb.Children(func() {
				ui.Text(c, artEditorT("artifactsUi.foldedCount", "已折叠 {{n}} 处", "{{n}} folded", "n", strconv.Itoa(folded))).
					FontSize(10).TextColor(p.Primary).NoWrap().Unselectable()
			})
			if fb.Clicked() {
				d.ed.Run(editor.UnfoldAll)
			}
		}
		ui.Text(c, findKey+" / "+saveKey).Font(theme.FontMono).FontSize(10).TextColor(p.MutedForeground.Alpha(0.75)).NoWrap().Unselectable()
		ui.Text(c, eol).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
		ui.Text(c, langName).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
	})
}
