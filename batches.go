package main

import (
	"context"
	"fmt"
	stdhtml "html"
	"regexp"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/message/styling"
)

var listURLs = regexp.MustCompile(`https?://[^\s]+`)
var hashtag = regexp.MustCompile(`#\w+`)

// Match the original caption format. Leave hashtags and subsequent HTML lines intact.
func formatted(text string) styling.StyledTextOption {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(hashtag.ReplaceAllString(line, "")) == "" {
			continue
		}
		var out strings.Builder
		title := func(part string) {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				part = strings.Replace(part, trimmed, "<b><u>"+trimmed+"</u></b>", 1)
			}
			out.WriteString(part)
		}
		pos := 0
		for _, m := range hashtag.FindAllStringIndex(line, -1) {
			title(line[pos:m[0]])
			out.WriteString(line[m[0]:m[1]])
			pos = m[1]
		}
		title(line[pos:])
		lines[i] = out.String()
		break
	}
	return html.String(nil, strings.Join(lines, "\n"))
}

func sourceCaption(raw string) styling.StyledTextOption {
	return html.String(nil, "Source: <code>"+stdhtml.EscapeString(strings.TrimPrefix(caption("Source: "+raw), "Source: "))+"</code>")
}

func fileCaption(it item) styling.StyledTextOption {
	if it.caption == it.url {
		return sourceCaption(it.url)
	}
	if it.caption == "" {
		return styling.Plain(caption(it.caption))
	}
	return formatted(caption(it.caption))
}

type block struct{ text, cmd, arg string }

func blocks(r request) []block {
	if r.mirror || r.list != nil || !strings.HasPrefix(r.text, "/") {
		return []block{{text: r.text}}
	}
	parts := strings.Split(r.text, "\n/")
	result := make([]block, 0, len(parts))
	for i, text := range parts {
		if i > 0 {
			text = "/" + text
		}
		text = strings.TrimSpace(text)
		cmd, arg := split(text)
		cmd, _, _ = strings.Cut(cmd, "@")
		switch cmd {
		case "/s":
			cmd = "/send"
		case "/d":
			cmd = "/dl"
		}
		result = append(result, block{text, cmd, arg})
	}
	return result
}

func (b *bot) process(ctx context.Context, r request) {

	plan := blocks(r)
	total := 0
	for _, part := range plan {
		if part.cmd == "/dl" {
			total++
		}
	}
	start := time.Now()
	var live *progress
	var index, success, failed int
	var finalHeader string
	defer func() {
		if live == nil {
			return
		}
		label := finalHeader
		if total > 1 {
			label = fmt.Sprintf(r.tr("All %d batches complete", "全部 %d 批已完成"), total)
		}
		summary := fmt.Sprintf("%s\n%s · %s", bar(success+failed, success+failed), counts(r, success, failed), time.Since(start).Round(time.Second))
		live.mu.Lock()
		if total <= 1 && live.view.summary != "" {
			summary = live.view.summary
		}
		if total > 1 {
			live.view.source = ""
		}
		live.mu.Unlock()
		live.finish(label, summary)
	}()
	notify := func(s string) { _, _ = b.send.To(r.peer).Text(ctx, s) }
	var title string
	for _, part := range plan {
		if ctx.Err() != nil {
			return
		}
		r.text = part.text
		if part.cmd == "/send" {
			if r.peer.UserID != b.admin {
				notify("Admin only")
				continue
			}
			raw, _ := split(part.arg)
			if !validURL(raw) {
				if part.arg == "" {
					notify("Usage: /s TEXT or /s URL [caption]")
					continue
				}
				_, err := b.send.To(b.channel).NoWebpage().StyledText(ctx, formatted(part.arg))
				if err != nil {
					notify("Failed to send heading.")
					continue
				}
				title, _, _ = strings.Cut(part.arg, "\n")
				if strings.HasPrefix(title, "#") {
					_, title = split(title)
				}
				if total == 0 {
					notify("Message sent to log channel.")
				}
				continue
			}
		}
		header := r.tr("Transfer", "传输")
		source := ""
		if part.cmd == "/dl" {
			index++
			header = fmt.Sprintf(r.tr("Batch %d/%d", "批次 %d/%d"), index, total)
			if title != "" {
				header += "\n" + shortTitle(title)
			}
			source = part.arg
			title = ""
		}
		if live == nil {
			live = b.newProgress(ctx, r)
		}
		finalHeader = header
		ok, bad := b.batch(ctx, r, header, source, live)
		success += ok
		failed += bad
	}
}
