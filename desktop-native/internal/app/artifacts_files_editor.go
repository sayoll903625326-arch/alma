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

// artEditorT 优先使用已有 i18n 词条，缺失时按界面语言回退到中英文，避免改动上游庞大的 locale JSON 文件。
func artEditorT(key, zh, en string, args ...any) string {
	fallback := en
	if strings.HasPrefix(i18n.Language(), "zh") {
		fallback = zh
	}
	return i18n.T(key, fallback, args...)
}

// artCodeDoc 保存单个工作区文本文件的编辑器会话，切标签时保留未保存草稿、光标、撤销历史和滚动位置。
type artCodeDoc struct {
	ed       editor.State
	buf      *editor.Buffer
	disk     string
	saving   bool
	saveSeq  int
	saveErr  string
	external bool
	savedAt  time.Time
	lastY    float32
	initedY  bool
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

// artEditorLang 返回文件对应的代码高亮与编辑语言，涵盖主流编程语言与配置文件。
func artEditorLang(file string) *editor.Language {
	if l := editor.LanguageFor(file); l != nil {
		return l
	}
	return fa3FileLang(file)
}

// artUseCodeEditor 判断当前文件是否应直接使用可编辑代码编辑器。
func (a *App) artUseCodeEditor(s *artState, v *artFileView) bool {
	return v.kind == artKindText && v.content != nil && !v.missing && !v.loading && !v.tooLarge() && !v.content.Truncated &&
		s.wsID != "" && a.c1ArtEditable(v) && !a.c1ArtViewStreaming(v)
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

// artSyncDocFromDisk 将磁盘最新内容同步到编辑器缓冲；有未保存修改时不覆盖草稿，仅提示外部变更。
func (a *App) artSyncDocFromDisk(s *artState, file, content string) {
	st := &s.files
	if file == "" || s.wsID == "" || c1ArtIsAbs(file) {
		return
	}
	d := st.doc(file)
	if d == nil {
		a.artEnsureDoc(s, file, content)
		return
	}
	if d.dirty() {
		if content != d.disk {
			d.disk = content
			d.external = true
		}
		return
	}
	d.external = false
	if content != d.disk || d.text() != content {
		d.disk = content
		d.buf.Reset(content)
		d.buf.SetLanguage(artEditorLang(file))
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
			d.external = false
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

// artRevertDoc 放弃未保存修改，恢复到磁盘最新内容。
func (a *App) artRevertDoc(s *artState, file string) {
	st := &s.files
	d := st.doc(file)
	if d == nil || d.saving {
		return
	}
	d.saveErr = ""
	d.external = false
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
	} else {
		ct.ActiveLine = p.Muted.Alpha(0.42)
		ct.Selection = p.Primary.Alpha(0.2)
		ct.InactiveSelection = p.Muted.Alpha(0.5)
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

// artCodeEditor 渲染 VS Code 风格的直接可编辑代码编辑器及底部状态栏。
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

	// 外部修改冲突提示条（仅在当前有未保存修改且磁盘变化时出现）
	if d.external && d.dirty() {
		fg := ui.Hex("#b08b70")
		if p.Dark {
			fg = ui.Hex("#d3bf95")
		}
		ui.Row(c.Key("art-ed-ext")).Shrink(0).FillWidth().Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center).
			Background(ui.Hex("#c8a986").Alpha(0.12)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
			ui.Text(c, artEditorT("artifactsUi.fileChangedOnDisk", "文件已在磁盘上被修改，当前保留你的未保存编辑。", "File changed on disk while you have unsaved edits.")).
				FontSize(11).LineHeight(1.35).TextColor(fg).Grow(1).MinWidth(0)
			rb := ui.ButtonBase(c.Key("ext-reload")).Radius(radiusSm).Padding(1.5, 6).Border(1, p.Border).Shrink(0)
			if rb.Hovered() {
				rb.Background(rowHover(p))
			}
			rb.Children(func() {
				ui.Text(c, artEditorT("common.reload", "重新加载", "Reload")).FontSize(11).TextColor(p.Foreground).NoWrap()
			})
			if rb.Clicked() {
				a.artRevertDoc(s, file)
			}
			kb := ui.ButtonBase(c.Key("ext-keep")).Radius(radiusSm).Padding(1.5, 6).Shrink(0)
			if kb.Hovered() {
				kb.Background(rowHover(p))
			}
			kb.Children(func() {
				ui.Text(c, artEditorT("common.dismiss", "保留当前", "Keep mine")).FontSize(11).TextColor(p.MutedForeground).NoWrap()
			})
			if kb.Clicked() {
				d.external = false
			}
		})
	}

	d.ed.Font = ui.Font{Family: a.uiCodeFont(), Size: artCodeEditorFontSize}
	d.ed.LineHeight = 1.5
	d.ed.SoftWrap = st.wrap
	d.ed.ReadOnly = d.saving
	d.ed.Label = path.Base(file)
	d.ed.Theme = a.artEditorTheme(p, st)
	d.ed.OnInput = func(ev ui.InputEvent) bool {
		if artSaveShortcut(ev) {
			a.artSaveDoc(s, file, false)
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
		if selText == "" {
			return
		}
		hd := a.hdQuoteDraft()
		if s.threadID == "" && hd == nil {
			return
		}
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

	// 处理全局搜索跳转行与闪动高亮
	if st.gotoLine > 0 && st.gotoPath == file {
		line := max(1, min(st.gotoLine, d.buf.LineCount()))
		st.flashLine, st.flashAt = line, c.Now()
		st.gotoPath, st.gotoLine = "", 0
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

	// 底部极简 VS Code 风格状态栏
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
	if runtime.GOOS != "darwin" {
		saveKey = "Ctrl+S"
		findKey = "Ctrl+F"
	}
	dirty := d.dirty()
	recentlySaved := !dirty && !d.saving && !d.savedAt.IsZero() && time.Since(d.savedAt) < 2*time.Second
	if recentlySaved {
		c.After(2 * time.Second)
	}

	ui.Row(c.Key("art-ed-status")).Height(22).Shrink(0).FillWidth().Padding(0, 9.75).Gap(10).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		loc := "Ln " + strconv.Itoa(pos.Line+1) + ", Col " + strconv.Itoa(pos.Col+1)
		if selLen > 0 {
			loc += " (" + strconv.Itoa(selLen) + ")"
		}
		ui.Text(c, loc).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
		switch {
		case d.saving:
			ui.Text(c, artEditorT("artifactsUi.saving", "保存中…", "Saving…")).FontSize(10.5).TextColor(p.Primary).NoWrap().Unselectable()
		case dirty:
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(p.Primary)
				ui.Text(c, artEditorT("artifactsUi.unsaved", "未保存", "Modified")).FontSize(10.5).TextColor(p.Foreground).NoWrap().Unselectable()
			})
		case recentlySaved:
			ui.Text(c, artEditorT("artifactsUi.saved", "已保存", "Saved")).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
		}
		ui.Spacer(c)
		ui.Text(c, findKey+" / "+saveKey).Font(theme.FontMono).FontSize(10).TextColor(p.MutedForeground.Alpha(0.75)).NoWrap().Unselectable()
		ui.Text(c, eol).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
		ui.Text(c, langName).FontSize(10.5).TextColor(p.MutedForeground).NoWrap().Unselectable()
	})
}
