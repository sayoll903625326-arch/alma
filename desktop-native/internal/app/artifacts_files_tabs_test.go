package app

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestArtFileTabs(t *testing.T) {
	a, _ := liveApp()
	s := &artState{tab: artTabFiles, open: true, explorerCollapsed: true}
	st := &s.files
	a.artSelectFile(s, "one/main.go")
	st.codeScroll.Y = 240
	a.artSelectFile(s, "two/main.go")
	a.artSelectFile(s, "two/main.go")
	if !slices.Equal(st.tabs, []string{"one/main.go", "two/main.go"}) {
		t.Fatalf("tabs %v", st.tabs)
	}
	a.artUserCloseFile(s)
	if !s.open || !s.explorerCollapsed || st.view.path != "one/main.go" || st.codeScroll.Y != 240 {
		t.Fatalf("unexpected next file %q at %v", st.view.path, st.codeScroll.Y)
	}
	a.artSelectFile(s, "src/util.go")
	a.artSelectFile(s, "other.txt")
	a.artCloseTab(s, "src/util.go")
	if st.view.path != "other.txt" || !slices.Equal(st.tabs, []string{"one/main.go", "other.txt"}) {
		t.Fatal(st.tabs)
	}
	a.artSelectFile(s, "/outside/file.go")
	if len(st.tabs) != 2 {
		t.Fatalf("external file pinned %v", st.tabs)
	}
	a.artCloseFile(s)
	if st.view.path != "other.txt" {
		t.Fatal(st.view.path)
	}
	seq := st.view.seq
	st.leave(a, s)
	st.bind(a, s)
	if len(st.tabs) != 0 || st.view.seq <= seq {
		t.Fatal("workspace reset reused file state")
	}
}

func TestArtFileTabPaths(t *testing.T) {
	a, _ := liveApp()
	s := &artState{}
	st := &s.files
	for _, p := range []string{"src/a.go", "src/n/b.go", "src2/c.go"} {
		a.artSelectFile(s, p)
	}
	a.artMoveTabs(s, "src", "pkg")
	if !slices.Equal(st.tabs, []string{"pkg/a.go", "pkg/n/b.go", "src2/c.go"}) {
		t.Fatal(st.tabs)
	}
	a.artSelectFile(s, "pkg/a.go")
	st.view.content = &api.ArtFileContent{Content: "old"}
	st.codeScroll.Y = 90
	st.tabs = append(st.tabs, "pkg/new.go")
	a.artMoveTabs(s, "pkg/a.go", "pkg/new.go")
	if st.selected != "pkg/new.go" || st.view.path != st.selected || st.view.content != nil || len(st.tabs) != 3 || st.codeScroll.Y != 90 {
		t.Fatal(st.selected, st.view.path)
	}
	a.artDeleteTabs(s, "pkg")
	if st.view.path != "src2/c.go" || !slices.Equal(st.tabs, []string{"src2/c.go"}) {
		t.Fatal(st.tabs)
	}
	st.editing, st.draft = true, "unsaved"
	a.artSelectFile(s, "doc.md")
	if !st.editing || st.draft != "unsaved" || st.view.path != "src2/c.go" {
		t.Fatal("draft lost")
	}
	st.pending, st.gotoPath, st.gotoLine = "doc.md", "doc.md", 15
	st.leave(a, s)
	st.bind(a, s)
	if st.pending != "" || st.gotoLine != 0 || st.gotoPath != "" {
		t.Fatal("blocked request carried over to another workspace")
	}
}

func TestArtFileTabLimitAndStreaming(t *testing.T) {
	a, _ := liveApp()
	defer a.cancel()
	s := &artState{}
	st := &s.files
	for i := range artMaxFileTabs + 5 {
		a.artSelectFile(s, itoa(i)+"/file.go")
	}
	a.c1ArtStreamSelect(s, "auto.go")
	if len(st.tabs) != artMaxFileTabs || st.tabs[0] != "5/file.go" || st.view.path != "auto.go" || slices.Contains(st.tabs, "auto.go") {
		t.Fatal(st.tabs, st.view.path)
	}
	a.artSelectFile(s, "auto.go")
	if !slices.Contains(st.tabs, "auto.go") {
		t.Fatal("explicit selection should pin a streamed file")
	}
	st.editing, st.draft = true, "unsaved"
	a.c1ArtStreamSelect(s, "next.go")
	if !st.editing || st.view.path != "auto.go" {
		t.Fatal("stream interrupted editing")
	}
}

func TestArtFileTabSaveDuringRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	a, _ := liveApp()
	defer a.cancel()
	a.client = api.NewClient(srv.URL)
	posted := make(chan func(), 1)
	a.post = func(f func()) { posted <- f }
	s := &artState{wsID: "ws"}
	st := &s.files
	st.view = artFileView{path: "notes.md", content: &api.ArtFileContent{}}
	st.editing, st.draft = true, "version 1"
	a.artSaveDraft(s)
	st.view.seq++
	st.draft = "version 2"
	select {
	case done := <-posted:
		done()
	case <-time.After(5 * time.Second):
		t.Fatal("save timed out")
	}
	if st.saving || !st.editing || st.view.content.Content != "version 1" || st.draft != "version 2" {
		t.Fatalf("save left inconsistent state: saving %v, editing %v, error %q", st.saving, st.editing, st.saveErr)
	}
}

func TestArtFileTabClicks(t *testing.T) {
	a, _ := liveApp()
	s := &artState{tab: artTabFiles, open: true}
	st := &s.files
	st.loaded, st.wrapLoaded = true, true
	st.tree = []*api.ArtFileNode{{Name: "src", Path: "src", Type: "directory", Children: []*api.ArtFileNode{
		{Name: "main.go", Path: "src/main.go", Type: "file"},
		{Name: "util.go", Path: "src/util.go", Type: "file"},
	}}}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { a.artFilesTab(c, a.palette(c), s) })
	}, 900, 600)
	frames := func() {
		for range 4 {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	for _, label := range []string{"src", "main.go", "util.go", "src/main.go"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
		frames()
	}
	if st.selected != "src/main.go" || len(st.tabs) != 2 {
		t.Fatal(st.selected, st.tabs)
	}
}
