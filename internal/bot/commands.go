package bot

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"arcanelionfish/internal/transfer"

	"github.com/gotd/td/tg"
)

type request struct {
	peer                *tg.InputPeerUser
	msg                 int
	text                string
	list                *tg.Document
	mirror, preview, zh bool
}

func (r request) tr(en, zh string) string {
	if r.zh {
		return zh
	}
	return en
}

func (b *bot) handle(ctx context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
	m, ok := u.Message.(*tg.Message)
	if !ok || m.Out {
		return nil
	}
	p, ok := m.PeerID.(*tg.PeerUser)
	if !ok || (p.UserID != b.admin && !b.allowed[p.UserID]) {
		return nil
	}
	id := p.UserID
	peer := &tg.InputPeerUser{UserID: id}
	if user := e.Users[id]; user != nil {
		peer.AccessHash = user.AccessHash
	}
	reply := func(s string) error { _, err := b.send.To(peer).Text(ctx, s); return err }
	r := request{peer: peer, msg: m.ID, text: strings.TrimSpace(m.Message)}
	if _, err := b.preferences(&r, ""); err != nil {
		return err
	}
	switch v := m.Media.(type) {
	case *tg.MessageMediaPhoto:
		r.mirror = true
	case *tg.MessageMediaDocument:
		r.mirror = true
		if doc, ok := v.Document.(*tg.Document); ok {
			for _, a := range doc.Attributes {
				if n, ok := a.(*tg.DocumentAttributeFilename); ok && strings.HasSuffix(strings.ToLower(n.FileName), ".txt") {
					if doc.Size > transfer.ListLimit {
						return reply(r.tr("List exceeds 256 KiB", "列表超过 256 KiB"))
					}
					r.list = doc
					r.mirror = false
				}
			}
		}
	}
	if !r.mirror && r.list == nil {
		cmd, args := transfer.Split(r.text)
		cmd, _, _ = strings.Cut(cmd, "@")
		switch cmd {
		case "/start", "/help", "/stats":
			return b.menu(ctx, r, strings.TrimPrefix(cmd, "/"), 0)
		case "/settings":
			switch args {
			case "on", "off", "en", "zh":
			default:
				args = "settings"
			}
			return b.menu(ctx, r, args, 0)
		case "/cancel":
			return b.menu(ctx, r, "stop", 0)
		case "/del":
			if id != b.admin {
				return reply("Admin only")
			}
			ids := deleteIDs(args, b.channel.ChannelID)
			if len(ids) == 0 {
				return reply("Use two ordered t.me/c links from the log channel (max 100 messages).")
			}
			_, err := b.api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{Channel: &tg.InputChannel{ChannelID: b.channel.ChannelID, AccessHash: b.channel.AccessHash}, ID: ids})
			if err != nil {
				return reply("Delete failed. Check channel permissions.")
			}
			return reply(fmt.Sprintf("Delete request accepted for %d messages.", len(ids)))
		default:
			if cmd != "/s" && cmd != "/send" && cmd != "/dl" && cmd != "/d" && !transfer.ValidURL(cmd) {
				return b.menu(ctx, r, "help", 0)
			}
		}
	}
	if !b.queue.Add(id, func(c context.Context) { b.process(c, r) }) {
		return reply(r.tr("Queue full", "队列已满"))
	}
	return nil
}

var link = regexp.MustCompile(`^https://t\.me/c/([0-9]+)/([0-9]+)$`)

func deleteIDs(s string, channel int64) []int {
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return nil
	}
	var ends [2]int
	for i, f := range fields {
		m := link.FindStringSubmatch(f)
		if m == nil || m[1] != strconv.FormatInt(channel, 10) {
			return nil
		}
		n, err := strconv.ParseInt(m[2], 10, 32)
		if err != nil || n < 1 {
			return nil
		}
		ends[i] = int(n)
	}
	n := ends[1] - ends[0] + 1
	if n < 1 || n > 100 {
		return nil
	}
	ids := make([]int, n)
	for i := range ids {
		ids[i] = ends[0] + i
	}
	return ids
}

func (b *bot) batch(ctx context.Context, r request, header, source string, p *progress) (int, int) {
	label, _, _ := strings.Cut(header, "\n")
	v := progressView{header: header, source: source, start: time.Now()}
	p.set(v)
	p.render(false, 0)
	items, err := b.files.Items(ctx, r.text, r.list, r.mirror)
	if err != nil {
		if ctx.Err() != nil {
			log.Printf("INFO  %s cancelled", label)
		} else {
			p.recordFailure(label+" · "+r.tr("input", "输入"), source, err)
		}
		v.summary = r.tr("Invalid or unavailable list or URL.", "列表或链接无效。")
		p.set(v)
		return 0, 1
	}
	v.total = len(items)
	log.Printf("INFO  %s started · %d files", label, v.total)
	lastLog := time.Now()
	send := func(i int) error {
		report := func(phase string, n int64) {
			v.phase, v.bytes = phase, n
			p.set(v)
		}
		if r.mirror {
			report("mirror", 0)
		} else {
			report("↓", 0)
		}
		if i == 0 && !v.retrying {
			p.render(false, 0)
		}
		if r.mirror {
			_, err := b.send.To(b.channel).ForwardIDs(r.peer, r.msg).Send(ctx)
			return err
		}
		return b.files.Upload(ctx, items[i], r.preview, report)
	}
	for i, item := range items {
		if ctx.Err() != nil {
			break
		}
		err := send(i)
		if transfer.Retryable(err) && ctx.Err() == nil {
			log.Printf("WARN  %s · retrying file %d/%d · %s", label, i+1, v.total, failureReason(err))
			v.retrying = true
			v.phase, v.bytes = "waiting", 0
			p.set(v)
			p.render(false, 0)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			if ctx.Err() != nil {
				break
			}
			err = send(i)
			v.retrying = false
			if err == nil {
				p.recovered++
				log.Printf("INFO  %s · file %d/%d recovered", label, i+1, v.total)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			location := fmt.Sprintf(r.tr("%s · file %d/%d", "%s · 文件 %d/%d"), label, i+1, v.total)
			p.recordFailure(location, item.URL, err)
			v.failed++
		} else if err := b.db.RecordUpload(r.peer.UserID); err != nil {
			log.Printf("ERROR Could not save upload count · %v", err)
		}
		v.finished++
		if v.finished < v.total && time.Since(lastLog) >= 30*time.Second {
			log.Printf("INFO  %s · %d/%d processed · %d failed", label, v.finished, v.total, v.failed)
			lastLog = time.Now()
		}
		p.set(v)
	}
	state := "complete"
	if ctx.Err() != nil {
		state = "cancelled"
	}
	log.Printf("INFO  %s %s · %d sent · %d failed · %s", label, state, v.finished-v.failed, v.failed, time.Since(v.start).Round(time.Second))
	return v.finished - v.failed, v.failed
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
		cmd, arg := transfer.Split(text)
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
			raw, _ := transfer.Split(part.arg)
			if !transfer.ValidURL(raw) {
				if part.arg == "" {
					notify("Usage: /s TEXT or /s URL [caption]")
					continue
				}
				_, err := b.send.To(b.channel).NoWebpage().StyledText(ctx, transfer.Formatted(part.arg))
				if err != nil {
					notify("Failed to send heading.")
					continue
				}
				title, _, _ = strings.Cut(part.arg, "\n")
				if strings.HasPrefix(title, "#") {
					_, title = transfer.Split(title)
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
