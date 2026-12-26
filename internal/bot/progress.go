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
	if len(chars) > 64 {
		return string(chars[:63]) + "…"
	}
	return s
}

func barParts(finished, total int) (string, string) {
	percent := 0
	if total > 0 {
		percent = 100 * min(max(finished, 0), total) / total
	}
	const width = 20
	filled := percent * width / 100
	if finished > 0 && total > 0 && filled == 0 {
		filled = 1
	}
	track := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	return track, fmt.Sprintf("%d%%", percent)
}

func bar(finished, total int) string {
	track, pct := barParts(finished, total)
	return track + "  " + pct
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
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

func (v progressView) styled(r request) (string, []styling.StyledTextOption) {
	var plain strings.Builder
	var parts []styling.StyledTextOption
	addPlain := func(s string) {
		plain.WriteString(s)
		parts = append(parts, styling.Plain(s))
	}

	heading, subheading, hasSub := strings.Cut(v.header, "\n")
	plain.WriteString(heading)
	parts = append(parts, styling.Bold(heading))
	if hasSub && subheading != "" {
		plain.WriteByte('\n')
		plain.WriteString(subheading)
		parts = append(parts, styling.Plain("\n"), styling.Italic(subheading))
	}

	if v.summary != "" {
		addPlain("\n\n")
		first, rest, hasRest := strings.Cut(v.summary, "\n")
		if track, pct, ok := strings.Cut(first, "  "); ok && (strings.Contains(track, "█") || strings.Contains(track, "░")) {
			plain.WriteString(track)
			plain.WriteString("  ")
			plain.WriteString(pct)
			parts = append(parts, styling.Code(track), styling.Plain("  "), styling.Bold(pct))
			if hasRest {
				addPlain("\n" + rest)
			}
		} else {
			addPlain(v.summary)
		}
		return plain.String(), parts
	}

	if v.total == 0 {
		addPlain("\n\n" + r.tr("Preparing…", "准备中…"))
		return plain.String(), parts
	}

	phase := r.tr("↓ Downloading", "↓ 下载中")
	switch v.phase {
	case "waiting":
		phase = r.tr("Waiting to retry", "等待重试")
	case "↑":
		phase = r.tr("↑ Uploading", "↑ 上传中")
	case "mirror":
		phase = r.tr("→ Forwarding", "→ 转发中")
	case "preview":
		phase = r.tr("Preparing preview", "生成预览")
	case "original":
		phase = r.tr("↑ Sending original", "↑ 发送原件")
	}
	if v.bytes > 0 {
		phase += " · " + formatBytes(v.bytes)
	}
	detail := fmt.Sprintf(r.tr("File %d/%d · %s", "文件 %d/%d · %s"), min(v.finished+1, v.total), v.total, phase)
	if v.retrying && v.phase != "waiting" {
		detail = r.tr("Retry · ", "重试 · ") + detail
	}

	footer := fmt.Sprintf(r.tr("%d done", "已完成 %d"), v.finished-v.failed)
	if v.failed > 0 {
		footer += fmt.Sprintf(r.tr(" · %d failed", " · 失败 %d"), v.failed)
	}
	elapsed := time.Since(v.start)
	if v.finished > 0 {
		eta := elapsed / time.Duration(v.finished) * time.Duration(v.total-v.finished)
		footer += fmt.Sprintf(r.tr(" · ~%s left", " · 剩余约 %s"), eta.Round(time.Second))
	} else {
		footer += " · " + elapsed.Round(time.Second).String()
	}

	track, pct := barParts(v.finished, v.total)
	addPlain("\n\n")
	plain.WriteString(track)
	plain.WriteString("  ")
	plain.WriteString(pct)
	parts = append(parts, styling.Code(track), styling.Plain("  "), styling.Bold(pct))
	addPlain("\n" + detail + "\n" + footer)
	return plain.String(), parts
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
	text, parts := v.styled(p.r)
	if !final && text == p.last {
		return
	}
	r := p.r
	var buttons []tg.KeyboardButtonClass
	if transfer.ValidURL(v.source) && len(v.source) < 1024 {
		buttons = append(buttons, &tg.KeyboardButtonURL{Text: "↗", URL: v.source})
	}
	if final {
		buttons = append(buttons, button(r.tr("Transfers", "我的传输"), "open_stats"))
	} else {
		buttons = append(buttons, button("↻", "refresh"), button("✕", fmt.Sprintf("live:%d", r.msg)))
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
