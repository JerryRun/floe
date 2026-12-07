package main

import (
	"context"
	"net/url"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (w *desktopWorkspace) reloadHTMLPreview(item *desktopPreview) {
	if item.html != nil && item.err == "" {
		page := item.html.Page()
		go func() {
			ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
			defer cancel()
			if _, err := page.EvalContext(ctx, "void reloadPreview()"); err != nil && w.ctx.Err() == nil {
				w.window.Update(func() {
					if slices.Contains(w.previews, item) {
						w.notify("无法重新载入 HTML 文件 · "+err.Error(), true)
					}
				})
			}
		}()
		return
	}
	item.busy, item.err = true, ""
	w.window.Update(func() {
		if w.ctx.Err() != nil || !slices.Contains(w.previews, item) {
			return
		}
		if item.html != nil {
			item.html.Destroy()
			item.html = nil
		}
		if !mygo.WebViewAvailable() {
			item.kind = "text"
			w.notify("HTML 网页预览需要 Microsoft Edge WebView2 Runtime。", true)
			w.loadPreview(item)
			return
		}
		owner := w.window
		if item.window != nil {
			owner = item.window
		}
		query := url.Values{"provider": {item.provider}, "path": {item.path}}.Encode()
		view, err := owner.NewWebView(mygo.WebViewOptions{
			URL:  w.client.origin + "/desktop/html-preview?" + query,
			Page: mygo.PageOptions{Untrusted: true},
		})
		if err != nil {
			item.kind = "text"
			w.notify("无法打开 HTML 网页预览 · "+err.Error(), true)
			w.loadPreview(item)
			return
		}
		item.html = view
		page := view.Page()
		page.OnWillNavigate(func(event *mygo.NavigateEvent) { event.PreventDefault() })
		page.OnDOMReady(func() {
			item.busy = false
			owner.Invalidate()
		})
		page.OnDidFailLoad(func(err *mygo.LoadError) {
			item.busy, item.err = false, "无法加载 HTML 编辑器 · "+err.Description
			owner.Invalidate()
		})
		page.OnRenderProcessGone(func(reason string) {
			item.busy, item.err = false, "HTML 预览进程已停止 · "+reason
			owner.Invalidate()
		})
	})
}

func (w *desktopWorkspace) htmlPreviewSurface(c *ui.Context, item *desktopPreview) {
	if item.html != nil && item.err == "" {
		ui.WebView(c, item.html).Grow(1).FillWidth().MinHeight(0)
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).Center().Children(func() {
		if item.err != "" {
			ui.Text(c, item.err).TextColor(c.Theme().Danger)
			if ui.Button(c, "重新载入").Clicked() {
				w.reloadHTMLPreview(item)
			}
		} else {
			ui.Text(c, "正在打开 HTML 编辑器…").TextColor(c.Theme().TextMuted)
		}
	})
}

func previewNeedsCloseCheck(item *desktopPreview) bool {
	return item.html != nil && !item.busy || item.code != nil && item.code.Buffer.Modified()
}

func (w *desktopWorkspace) confirmClosePreviews(previews []*desktopPreview, options mygo.MessageOptions, finish func(bool)) {
	var pages []*mygo.Page
	dirty := false
	for _, item := range previews {
		if item.html != nil && !item.busy {
			pages = append(pages, item.html.Page())
		}
		dirty = dirty || item.code != nil && item.code.Buffer.Modified()
	}
	if len(pages) == 0 && !dirty {
		finish(true)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(w.ctx, 4*time.Second)
		defer cancel()
		for _, page := range pages {
			status, err := page.EvalContext(ctx, `state.editor?.saving ? "saving" : state.editor?.dirty ? "dirty" : "clean"`)
			if status == "saving" {
				w.window.Update(func() {
					w.notify("HTML 文件正在保存，请稍候。", false)
					finish(false)
				})
				return
			}
			dirty = dirty || err != nil || status != "clean"
		}
		confirmed := true
		if dirty {
			choice, err := w.ask(options)
			confirmed = err == nil && choice == 1
		}
		if confirmed {
			ctx, cancel := context.WithTimeout(w.ctx, 2*time.Second)
			defer cancel()
			for _, page := range pages {
				_, _ = page.EvalContext(ctx, `setDocumentPreview(false)`)
			}
		}
		w.window.Update(func() { finish(confirmed) })
	}()
}
