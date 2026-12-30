package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// 只在指定输出目录时离线渲染，使用真实源码和行号，不连接本机 Alma 服务。
func TestArtFilesBrowserShot(t *testing.T) {
	dir := os.Getenv("ALMA_FILES_SHOTS")
	if dir == "" {
		t.Skip("ALMA_FILES_SHOTS unset")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	defer i18n.SetLanguage(i18n.Tag())
	i18n.SetLanguage("zh-CN")

	const appDir = "internal/app/"
	const file = "artifacts_files.go"
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	before, _, ok := bytes.Cut(src, []byte("func (a *App) artRevealPath("))
	if !ok {
		t.Fatal("artRevealPath not found")
	}
	line := bytes.Count(before, []byte("\n"))
	files := &api.ArtFileNode{Name: "app", Path: "internal/app", Type: "directory"}
	for _, name := range []string{
		"app.go", "artifacts_dock.go", file, "artifacts_files_code.go", "artifacts_files_explorer.go",
		"artifacts_files_preview.go", "artifacts_files_types.go", "artifacts_files_watch.go", "artifacts_state.go",
	} {
		files.Children = append(files.Children, &api.ArtFileNode{Name: name, Path: appDir + name, Type: "file"})
	}
	tree := []*api.ArtFileNode{
		{Name: "cmd", Path: "cmd", Type: "directory"},
		{Name: "internal", Path: "internal", Type: "directory", Children: []*api.ArtFileNode{
			{Name: "api", Path: "internal/api", Type: "directory"}, files,
			{Name: "i18n", Path: "internal/i18n", Type: "directory"},
			{Name: "theme", Path: "internal/theme", Type: "directory"},
		}},
		{Name: "resources", Path: "resources", Type: "directory"},
		{Name: "scripts", Path: "scripts", Type: "directory"},
		{Name: "third_party", Path: "third_party", Type: "directory"},
		{Name: "go.mod", Path: "go.mod", Type: "file"},
		{Name: "go.sum", Path: "go.sum", Type: "file"},
		{Name: "main.go", Path: "main.go", Type: "file"},
		{Name: "main_js.go", Path: "main_js.go", Type: "file"},
		{Name: "mygo.json", Path: "mygo.json", Type: "file"},
	}
	for _, view := range []struct {
		name string
		w, h int
		p    *theme.Palette
	}{
		{"wide", 980, 620, theme.Light()},
		{"narrow", 420, 680, theme.Dark()},
		{"conflict_diff", 980, 620, theme.Dark()},
	} {
		t.Run(view.name, func(t *testing.T) {
			a := New()
			defer a.cancel()
			s := a.artS()
			s.wsID, s.width, s.explorerW = "desktop-native", float32(view.w), 258
			st := &s.files
			st.tree, st.loaded, st.wrapLoaded = tree, true, true
			st.tabs = []string{appDir + file, appDir + "artifacts_files_code.go"}
			a.artRevealPath(s, appDir+file)
			st.view = artFileView{path: st.selected, kind: artKindText,
				content: &api.ArtFileContent{Path: st.selected, Content: string(src), Language: "go", Size: int64(len(src))}}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Background(view.p.Background).Children(func() {
					a.artFilesTab(c, view.p, s)
				})
			}, view.w, view.h)
			tt.SetScale(2)
			tt.Frame()
			st.codeScroll.Y = float32(line-1) * artCodeRow
			switch view.name {
			case "wide":
				if d := st.doc(appDir + file); d != nil {
					d.ed.Insert("// 编辑中的示例代码\n")
					d.ed.Run(editor.FindReplace)
					d.ed.Find("artState")
				}
			case "conflict_diff":
				if d := st.doc(appDir + file); d != nil {
					d.ed.Insert("// 我的本地修改\n")
					a.artSyncDocFromDisk(s, appDir+file, "// AI 刚刚更新了头部注释\n"+string(src), true)
					d.showDiff = true
				}
			}
			for range 4 {
				tt.Advance(100 * time.Millisecond)
				tt.Frame()
			}
			if !tt.HasText("app") || !tt.HasText(appDir+file) || st.doc(appDir+file) == nil || st.editorBounds.W <= 0 {
				t.Fatalf("incomplete explorer or code editor: bounds=%+v texts=%v", st.editorBounds, tt.Texts())
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, view.name+".png"), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		})
	}
}
