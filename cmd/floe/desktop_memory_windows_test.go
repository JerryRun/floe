package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDesktopMemoryCopiesSelectionAcrossRows(t *testing.T) {
	w := &desktopWorkspace{}
	w.memory.stream.Blocks = []desktopMemoryBlock{
		{ID: "a:0", Text: "第一行 alpha", DocumentStart: true},
		{ID: "a:1", Text: ""},
		{ID: "b:0", Text: "    第二行 beta", DocumentStart: true},
	}
	view := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(desktopTheme)
		ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() { w.memoryStreamView(c) })
	}, 640, 350)
	first, okFirst := view.Find("第一行 alpha")
	last, okLast := view.Find("    第二行 beta")
	if !okFirst || !okLast {
		t.Fatal("memory rows are missing")
	}
	view.Press(first.X+1, first.Y+first.H/2)
	view.Move(last.X+last.W-3, last.Y+last.H/2)
	view.Release(last.X+last.W-3, last.Y+last.H/2)

	const want = "第一行 alpha\n\n    第二行 beta"
	view.Key(ui.Ctrl, ui.KeyC)
	if got := view.Clipboard(); got != want {
		t.Fatalf("Ctrl+C copied %q, want %q", got, want)
	}
	view.SetClipboard("")
	if err := view.Click("复制"); err != nil {
		t.Fatal(err)
	}
	if got := view.Clipboard(); got != want {
		t.Fatalf("Copy button copied %q, want %q", got, want)
	}
}

func TestDesktopMemoryCopyIncludesRowsOutsideViewport(t *testing.T) {
	blocks := []desktopMemoryBlock{
		{Text: "prefix 开始"},
		{Text: "    password: example"},
		{Text: ""},
		{Text: "结束 suffix"},
	}
	parts := []ui.SelectedText{
		{ID: 1, Text: blocks[0].Text, Start: 7, End: 9},
		{ID: 4, Text: blocks[3].Text, Start: 0, End: 2},
	}
	const want = "开始\n    password: ••••••••\n\n结束"
	if got := memorySelectionText(parts, blocks, map[uint64]int{1: 0, 4: 3}, false); got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}
