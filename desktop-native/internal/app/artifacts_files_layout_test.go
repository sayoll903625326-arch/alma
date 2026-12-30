package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestArtFilesResponsiveLayout(t *testing.T) {
	a := New()
	defer a.cancel()
	s := a.artS()
	st := &s.files
	st.loaded, st.wrapLoaded = true, true
	st.tree = []*api.ArtFileNode{{Name: "main.go", Path: "main.go", Type: "file"}}
	s.explorerW = 360
	width := float32(420)
	var tree, code ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(width).FillHeight().Children(func() {
			a.artFilesTab(c, a.palette(c), s)
		})
		tree, code = st.scroll.Bounds(c), st.codeScroll.Bounds(c)
	}, 900, 720)
	frames := func() {
		for range 4 {
			tt.Advance(100 * time.Millisecond)
			tt.Frame()
		}
	}
	frames()
	if tree.W < 419 || tree.H < 690 {
		t.Fatalf("empty narrow dock should show the full tree, got %+v", tree)
	}

	st.view = artFileView{path: "main.go", kind: artKindText, content: &api.ArtFileContent{Content: "package main"}}
	frames()
	if tree.W < 419 || tree.H < 200 || tree.H > 225 || code.W < 419 || code.Y < tree.Y+tree.H || code.H < 400 {
		t.Fatalf("expected full-width tree above code, got tree %+v, code %+v", tree, code)
	}

	width = 580
	frames()
	if tree.W < 278 || code.X < 279 || code.W < 300 || tree.H < 690 {
		t.Fatalf("expected a capped tree beside code, got tree %+v, code %+v", tree, code)
	}
	width = 800
	frames()
	if tree.W < 358 || code.X < 359 || code.W < 440 || s.explorerW != 360 {
		t.Fatalf("resizing lost the preferred split, got tree %+v, code %+v", tree, code)
	}

	width, s.explorerCollapsed = 300, true
	frames()
	if code.W < 299 || code.H < 640 || code.Y+code.H < 719 {
		t.Fatalf("collapsed explorer should leave full space for code, got %+v", code)
	}
}
