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
	var master func(string)
	if total > 1 {
		master = b.status(ctx, r, fmt.Sprintf("📥 Starting %d batch downloads…", total))
	}
	notify := func(s string) { _, _ = b.send.To(r.peer).Text(ctx, s) }
	var title string
	var index, success, failed int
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
				if master == nil {
					notify("Message sent to log channel.")
				}
				continue
			}
		}
		header := r.tr("Processing…", "处理中…")
		if part.cmd == "/dl" {
			index++
			header = fmt.Sprintf("📥 Batch %d/%d\n%s\n%s", index, total, title, part.arg)
			title = ""
		}
		ok, bad := b.batch(ctx, r, header)
		if ctx.Err() != nil {
			return
		}
		if master != nil && part.cmd == "/dl" {
			success += ok
			failed += bad
			label := fmt.Sprintf("%d/%d batches complete", index, total)
			if index == total {
				label = fmt.Sprintf("All %d batches complete", total)
			}
			master(fmt.Sprintf("%s\n%d successful · %d failed · %s", label, success, failed, time.Since(start).Round(time.Second)))
		}
	}
}
