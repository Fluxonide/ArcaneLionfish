package bot

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"arcanelionfish/internal/transfer"

	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/message/unpack"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func shortTitle(s string) string {
	chars := []rune(s)
	if len(chars) > 72 {
		return string(chars[:71]) + "…"
	}
	return s
}

func bar(finished, total int) string {
	percent := 0
	if total > 0 {
		percent = 100 * min(max(finished, 0), total) / total
	}
	filled := percent * 12 / 100
	if finished > 0 && total > 0 && filled == 0 {
		filled = 1
	}
	return fmt.Sprintf("%s%s  %d%%", strings.Repeat("▰", filled), strings.Repeat("▱", 12-filled), percent)
}

func counts(r request, done, failed int) string {
	return fmt.Sprintf(r.tr("%d successful · %d failed", "成功 %d · 失败 %d"), done, failed)
}

// A single worker owns one live message. Timer ticks and button presses
// read a snapshot without blocking the transfer on a Telegram edit.
type progress struct {
	recovered   int
	failures    strings.Builder // Written only by the transfer worker.
	b           *bot
	r           request
	ctx         context.Context
	mu          sync.Mutex
	view        progressView
	edits       sync.Mutex
	lastRefresh time.Time
	id          int
	last        string
	closed      bool
	stop        chan struct{}
}

type progressView struct {
	header, source, phase, summary string
	start                          time.Time
	retrying                       bool
	total, finished, failed        int
	bytes                          int64
}

func (v progressView) text(r request) string {
	if v.summary != "" {
		return v.header + "\n\n" + v.summary
	}
	if v.total == 0 {
		return v.header + "\n\n" + r.tr("Preparing…", "准备中…")
	}
	phase := r.tr("Downloading", "下载中")
	switch v.phase {
	case "waiting":
		phase = r.tr("Waiting to retry", "等待重试")
	case "↑":
		phase = r.tr("Uploading", "上传中")
	case "mirror":
		phase = r.tr("Forwarding", "转发中")
	case "preview":
		phase = r.tr("Preparing preview", "生成预览")
	case "original":
		phase = r.tr("Sending original", "发送原件")
	}
	if v.bytes > 0 {
		phase += fmt.Sprintf(" · %.1f MiB", float64(v.bytes)/(1<<20))
	}
	elapsed := time.Since(v.start)
	detail := fmt.Sprintf(r.tr("File %d of %d  ·  %s", "文件 %d / %d  ·  %s"), min(v.finished+1, v.total), v.total, phase)
	footer := counts(r, v.finished-v.failed, v.failed)
	if v.retrying && v.phase != "waiting" {
		detail = r.tr("Retry · ", "重试 · ") + detail
	}
	if v.finished > 0 {
		eta := elapsed / time.Duration(v.finished) * time.Duration(v.total-v.finished)
		footer += fmt.Sprintf(r.tr(" · ~%s left", " · 剩余约 %s"), eta.Round(time.Second))
	} else {
		footer += " · " + elapsed.Round(time.Second).String()
	}
	return v.header + "\n\n" + bar(v.finished, v.total) + "\n" + detail + "\n" + footer
}

func (b *bot) newProgress(ctx context.Context, r request) *progress {
	p := &progress{b: b, r: r, ctx: ctx, stop: make(chan struct{})}
	b.current.Store(p)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				p.render(false, 0)
			case <-ctx.Done():
				return
			case <-p.stop:
				return
			}
		}
	}()
	return p
}

func (p *progress) set(v progressView) {
	p.mu.Lock()
	p.view = v
	p.mu.Unlock()
}

func (p *progress) finish(header, summary string) {
	close(p.stop)
	p.b.current.CompareAndSwap(p, nil)
	p.mu.Lock()
	source := p.view.source
	if p.ctx.Err() != nil {
		header = p.r.tr("Cancelled", "已取消")
		summary = counts(p.r, p.view.finished-p.view.failed, p.view.failed)
	}
	if p.recovered > 0 {
		summary += fmt.Sprintf(p.r.tr("\nRecovered %d via auto-retry", "自动重试成功 %d 个"), p.recovered)
	}
	details := p.failures.String()
	overflow := len(details) > 0 && len(header)+len(summary)+len(details) > 3900
	if overflow {
		summary += "\n\n" + p.r.tr("Full failure report attached separately.", "完整失败报告见附件。")
	} else if details != "" {
		summary += "\n\n" + p.r.tr("Failed items", "失败项目") + details
	}
	p.view = progressView{header: header, summary: summary, source: source}
	p.mu.Unlock()
	p.render(true, 0)
	if overflow {
		p.sendFailureReport(details)
	}
}

func (p *progress) render(final bool, requestedID int) {
	if requestedID != 0 {
		if !p.edits.TryLock() {
			return
		}
	} else {
		p.edits.Lock()
	}
	defer p.edits.Unlock()
	if p.closed || requestedID != 0 && requestedID != p.id {
		return
	}
	if requestedID != 0 {
		if time.Since(p.lastRefresh) < 2*time.Second {
			return
		}
		p.lastRefresh = time.Now()
	}
	p.closed = final
	p.mu.Lock()
	v := p.view
	p.mu.Unlock()
	if v.header == "" {
		return
	}
	text := v.text(p.r)
	if !final && text == p.last {
		return
	}
	r := p.r
	var buttons []tg.KeyboardButtonClass
	if transfer.ValidURL(v.source) && len(v.source) < 1024 {
		buttons = append(buttons, &tg.KeyboardButtonURL{Text: r.tr("Source ↗", "来源 ↗"), URL: v.source})
	}
	if final {
		buttons = append(buttons, button(r.tr("Transfers", "我的传输"), "open_stats"))
	} else {
		buttons = append(buttons, button(r.tr("Refresh", "刷新"), "refresh"), button(r.tr("Cancel…", "取消…"), fmt.Sprintf("live:%d", r.msg)))
	}
	dst := p.b.send.To(r.peer).NoWebpage().Markup(keyboard(row(buttons...)))
	ctx := p.ctx
	if ctx.Err() != nil {
		if p.id == 0 || !final {
			return
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
	}
	heading, body, _ := strings.Cut(text, "\n")
	parts := []styling.StyledTextOption{styling.Bold(heading), styling.Plain("\n" + body)}
	var err error
	if p.id == 0 {
		p.id, err = unpack.MessageID(dst.StyledText(ctx, parts...))
	} else {
		_, err = dst.Edit(p.id).StyledText(ctx, parts...)
	}
	if err != nil && !tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
		log.Printf("WARN  Progress update failed: %T", err)
		return
	}
	p.last = text
}
