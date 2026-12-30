package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestArtCodeEditorDirectEditAndMultiTabDrafts(t *testing.T) {
	a := New()
	defer a.cancel()
	s := a.artS()
	s.wsID = "ws-1"
	st := &s.files
	st.loaded, st.wrapLoaded = true, true
	st.tree = []*api.ArtFileNode{
		{Name: "main.go", Path: "main.go", Type: "file"},
		{Name: "empty.ts", Path: "empty.ts", Type: "file"},
	}

	// 打开代码文件直接进入编辑器，不需先点编辑按钮；即使只有 1 个标签也应展示标签栏
	st.view = artFileView{
		path:    "main.go",
		kind:    artKindText,
		content: &api.ArtFileContent{Path: "main.go", Content: "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"},
	}
	st.tabs = []string{"main.go"}
	st.selected = "main.go"

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(theme.Light().Background).Children(func() {
			a.artFilesTab(c, theme.Light(), s)
		})
	}, 960, 620)
	frames := func() {
		for range 3 {
			tt.Advance(50 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()

	dMain := st.doc("main.go")
	if dMain == nil || st.editorBounds.W < 300 {
		t.Fatalf("expected direct code editor for main.go, doc=%v bounds=%+v", dMain, st.editorBounds)
	}
	if dMain.buf.Language() == nil || dMain.buf.Language().Name != "Go" {
		t.Fatalf("expected Go language, got %v", dMain.buf.Language())
	}

	// 代码折叠：FoldAll / UnfoldAll 正常工作
	dMain.ed.Run(editor.FoldAll)
	frames()
	if len(dMain.ed.Folded()) == 0 {
		t.Fatal("expected Go function block to fold with FoldAll")
	}
	dMain.ed.Run(editor.UnfoldAll)
	frames()
	if len(dMain.ed.Folded()) != 0 {
		t.Fatalf("expected UnfoldAll to clear folds, got %v", dMain.ed.Folded())
	}

	// 文件内查找与替换浮层
	dMain.ed.Run(editor.FindReplace)
	frames()
	if !tt.HasText("Replace All") && !tt.HasText("全部替换") {
		t.Fatalf("expected find/replace bar to render, texts=%v", tt.Texts())
	}

	// 行号跳转浮层（点击底部 Ln/Col 按钮触发）
	dMain.ed.Run(editor.GoToLine)
	frames()
	dMain.ed.GoTo(editor.Pos{Line: 3, Col: 1})
	frames()
	if got := dMain.ed.CursorPos(); got.Line != 3 {
		t.Fatalf("expected cursor on line 3, got %+v", got)
	}

	// 直接修改 main.go 缓冲但不保存
	dMain.ed.Insert("// edited\n")
	frames()
	if !st.isDirty("main.go") {
		t.Fatal("main.go should be marked dirty after direct edit")
	}
	if !tt.HasText("Save") && !tt.HasText("保存") {
		t.Fatalf("expected Save button in header, texts=%v", tt.Texts())
	}

	// 切换到新建的空文件 empty.ts：空文件也应直接进入编辑器而不是空白占位
	st.tabs = append(st.tabs, "empty.ts")
	st.view = artFileView{
		path:    "empty.ts",
		kind:    artKindText,
		content: &api.ArtFileContent{Path: "empty.ts", Content: ""},
	}
	st.selected = "empty.ts"
	frames()
	dEmpty := st.doc("empty.ts")
	if dEmpty == nil {
		t.Fatal("empty workspace text file should open directly in code editor")
	}
	dEmpty.ed.Insert("export const x = 1\n")
	frames()

	// 两个标签的未保存草稿都应独立保留
	if !st.isDirty("main.go") || !st.isDirty("empty.ts") {
		t.Fatalf("expected both tabs to remain dirty: main=%v empty=%v", st.isDirty("main.go"), st.isDirty("empty.ts"))
	}
	if !strings.Contains(dMain.text(), "// edited\n") || dEmpty.text() != "export const x = 1\n" {
		t.Fatalf("draft content mismatch: main=%q empty=%q", dMain.text(), dEmpty.text())
	}

	// 切回 main.go：不应丢失草稿，且立即呈现草稿内容
	a.artSelectFile(s, "main.go")
	if st.view.path != "main.go" || st.view.content == nil || !strings.Contains(st.view.content.Content, "// edited\n") {
		t.Fatalf("switching back lost unsaved draft: path=%q content=%v", st.view.path, st.view.content)
	}
}

func TestArtCodeEditorSaveCRLFAndConcurrentEdit(t *testing.T) {
	var (
		mu       sync.Mutex
		saved    []string
		savePath string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		savePath = r.URL.Path
		saved = append(saved, body.Content)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	a, _ := liveApp()
	defer a.cancel()
	a.client = api.NewClient(srv.URL)
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }

	s := &artState{wsID: "ws1"}
	st := &s.files
	st.view = artFileView{
		path:    "src/app.lua",
		kind:    artKindText,
		content: &api.ArtFileContent{Path: "src/app.lua", Content: "local a = 1\r\nlocal b = 2\r\n"},
	}
	d := a.artEnsureDoc(s, "src/app.lua", st.view.content.Content)
	if d.buf.Language() == nil || d.buf.Language().Name != "Lua" {
		t.Fatalf("expected Lua language, got %v", d.buf.Language())
	}

	// 第一次编辑并在保存完成前继续输入：保存成功后应仍保持 dirty
	d.ed.Insert("-- v1\n")
	a.artSaveDoc(s, "src/app.lua", false)
	d.ed.Insert("-- v2\n")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("save 1 timed out")
	}
	if d.saving || !d.dirty() {
		t.Fatalf("expected doc to stay dirty after edit during save: saving=%v dirty=%v", d.saving, d.dirty())
	}
	mu.Lock()
	got1 := saved[0]
	gotPath := savePath
	mu.Unlock()
	if !strings.Contains(gotPath, "/files/src/app.lua") || !strings.Contains(got1, "\r\n") || !strings.HasPrefix(got1, "-- v1\r\n") {
		t.Fatalf("expected CRLF preserved in saved payload, path=%q payload=%q", gotPath, got1)
	}

	// 再次保存且期间无新编辑：应清除 dirty
	a.artSaveDoc(s, "src/app.lua", false)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("save 2 timed out")
	}
	if d.dirty() || d.saveErr != "" || !strings.HasPrefix(st.view.content.Content, "-- v1\r\n-- v2\r\n") {
		t.Fatalf("expected clean state after save 2: dirty=%v err=%q content=%q", d.dirty(), d.saveErr, st.view.content.Content)
	}
}

func TestArtCodeEditorAIConflictDiffAndTabBatchClose(t *testing.T) {
	a, _ := liveApp()
	defer a.cancel()
	s := a.artS()
	s.open, s.tab, s.wsID = true, artTabFiles, "ws1"
	st := &s.files
	st.loaded, st.wrapLoaded = true, true
	st.tabs = []string{"a.go", "b.go", "c.go"}
	st.view = artFileView{path: "a.go", kind: artKindText, content: &api.ArtFileContent{Path: "a.go", Content: "package a\n\nvar x = 1\n"}}
	d := a.artEnsureDoc(s, "a.go", "package a\n\nvar x = 1\n")
	d.ed.Insert("// user edit\n")

	// 模拟 AI 修改同一文件：不应覆盖用户草稿，且标记 byAI + external
	a.artSyncDocFromDisk(s, "a.go", "package a\n\nvar x = 42 // ai\n", true)
	if !d.external || !d.byAI || !d.dirty() || !strings.HasPrefix(d.text(), "// user edit\n") || !strings.Contains(d.disk, "42") {
		t.Fatalf("AI conflict state invalid: ext=%v byAI=%v dirty=%v text=%q disk=%q", d.external, d.byAI, d.dirty(), d.text(), d.disk)
	}

	// 渲染冲突条并切换到原生 Diff 对比视图
	d.showDiff = true
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Background(theme.Light().Background).Children(func() {
			a.artFilesTab(c, theme.Light(), s)
		})
	}, 960, 620)
	for range 3 {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if d.diff.Old == nil || d.diff.New != d.buf || !d.diff.Editable {
		t.Fatalf("conflict diff viewer not bound to live buffer: old=%v new=%v editable=%v", d.diff.Old, d.diff.New, d.diff.Editable)
	}

	// 批量关闭右侧标签（b.go 和 c.go 都是干净的）
	a.artCloseRightTabs(s, "a.go")
	if !slices.Equal(st.tabs, []string{"a.go"}) {
		t.Fatalf("expected right clean tabs closed, got %v", st.tabs)
	}

	// 全部关闭遇到脏标签 a.go 时应触发确认弹窗，不丢失草稿
	a.artCloseAllTabs(s)
	if !st.closeConfirmOpen || st.closeConfirmPath != "a.go" || len(st.tabs) != 1 {
		t.Fatalf("expected close confirm for dirty tab, open=%v path=%q tabs=%v", st.closeConfirmOpen, st.closeConfirmPath, st.tabs)
	}

	// 还原为 AI 新版后，脏标记、冲突和 Diff 状态全部清除
	a.artRevertDoc(s, "a.go")
	if d.dirty() || d.external || d.byAI || d.showDiff || !strings.Contains(d.text(), "42") {
		t.Fatalf("revert to AI version failed: dirty=%v ext=%v byAI=%v diff=%v text=%q", d.dirty(), d.external, d.byAI, d.showDiff, d.text())
	}

	// 干净标签可以直接关闭
	a.artCloseTab(s, "a.go")
	if st.closeConfirmOpen || len(st.tabs) != 0 || st.doc("a.go") != nil {
		t.Fatalf("clean close failed: confirm=%v tabs=%v doc=%v", st.closeConfirmOpen, st.tabs, st.doc("a.go"))
	}
}

func TestArtCodeEditorGlobalShortcutIsolationAndRename(t *testing.T) {
	a, _ := liveApp()
	defer a.cancel()
	s := a.artS()
	s.open, s.tab, s.wsID = true, artTabFiles, "ws1"
	st := &s.files
	st.view = artFileView{path: "main.go", kind: artKindText, content: &api.ArtFileContent{Path: "main.go", Content: "package main\n"}}
	st.inEditor = true
	if !a.artCodeEditorFocused() {
		t.Fatal("expected artCodeEditorFocused=true when code editor panel holds focus")
	}
	// 切到 Markdown 预览态（非代码侧）时不拦截全局快捷键
	st.view = artFileView{path: "README.md", kind: artKindText, content: &api.ArtFileContent{Path: "README.md", Content: "# Hi\n"}}
	st.mdCode = false
	if a.artCodeEditorFocused() {
		t.Fatal("markdown preview mode should not claim code editor shortcuts")
	}
	st.mdCode = true
	if !a.artCodeEditorFocused() {
		t.Fatal("markdown code mode should claim code editor shortcuts")
	}

	// 截断大文件和工作区外文件不能直接进入可写编辑器
	trunc := &artFileView{path: "big.log", kind: artKindText, content: &api.ArtFileContent{Content: "abc", Truncated: true}}
	if a.artUseCodeEditor(s, trunc) {
		t.Fatal("truncated file must not open in writable editor")
	}
	ext := &artFileView{path: "/tmp/outside.go", kind: artKindText, content: &api.ArtFileContent{Content: "package x"}}
	if a.artUseCodeEditor(s, ext) {
		t.Fatal("external absolute file must not open in writable editor")
	}

	// 移动目录时未保存草稿随之迁移
	st.tabs = []string{"old/a.txt"}
	st.view = artFileView{path: "old/a.txt", kind: artKindText, content: &api.ArtFileContent{Path: "old/a.txt", Content: "hi"}}
	d := a.artEnsureDoc(s, "old/a.txt", "hi")
	d.ed.Insert("edit ")
	a.artMoveTabs(s, "old", "new")
	if st.doc("old/a.txt") != nil || st.doc("new/a.txt") != d || !st.isDirty("new/a.txt") {
		t.Fatalf("rename did not move dirty doc: old=%v new=%v", st.doc("old/a.txt"), st.doc("new/a.txt"))
	}

	// 验证平台快捷键判断
	mods := ui.Ctrl
	if runtime.GOOS == "darwin" {
		mods = ui.Super
	}
	if !artSaveShortcut(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyS, Mods: mods}) {
		t.Fatal("expected platform save shortcut to match")
	}
	if !artCloseTabShortcut(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyW, Mods: mods}) {
		t.Fatal("expected platform close-tab shortcut to match")
	}
}
