package main

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message/unpack"
	"github.com/gotd/td/tg"
)

const help = "Send URLs, a .txt list, or Telegram media.\n/s or /send TEXT or URL [caption]\n/d or /dl LIST_URL\n/cancel · /stats · /settings\n/del FIRST_LINK LAST_LINK (admin)"
const helpZH = "发送链接、.txt 文件或媒体。\n/s 或 /send 文本或链接 [说明]\n/d 或 /dl 列表链接\n/cancel 取消 · /stats 统计 · /settings 设置\n/del 起始链接 结束链接（管理员）"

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
	if _, err := b.db.Exec("INSERT OR IGNORE INTO users(id) VALUES(?)", id); err != nil {
		return err
	}
	var total int
	var lang string
	if err := b.db.QueryRow("SELECT total,preview,lang FROM users WHERE id=?", id).Scan(&total, &r.preview, &lang); err != nil {
		return err
	}
	r.zh = lang == "zh"
	switch v := m.Media.(type) {
	case *tg.MessageMediaPhoto:
		r.mirror = true
	case *tg.MessageMediaDocument:
		r.mirror = true
		if doc, ok := v.Document.(*tg.Document); ok {
			for _, a := range doc.Attributes {
				if n, ok := a.(*tg.DocumentAttributeFilename); ok && strings.HasSuffix(strings.ToLower(n.FileName), ".txt") {
					if doc.Size > listLimit {
						return reply(r.tr("List exceeds 256 KiB", "列表超过 256 KiB"))
					}
					r.list = doc
					r.mirror = false
				}
			}
		}
	}
	if !r.mirror && r.list == nil {
		cmd, args := split(r.text)
		cmd, _, _ = strings.Cut(cmd, "@")
		switch cmd {
		case "/start", "/help":
			return reply(r.tr(help, helpZH))
		case "/stats":
			return reply(fmt.Sprintf(r.tr("Published: %d", "已发布：%d"), total))
		case "/settings":
			switch args {
			case "en", "zh":
				if _, err := b.db.Exec("UPDATE users SET lang=? WHERE id=?", args, id); err != nil {
					return err
				}
				r.zh = args == "zh"
			case "on", "off":
				r.preview = args == "on"
				if _, err := b.db.Exec("UPDATE users SET preview=? WHERE id=?", r.preview, id); err != nil {
					return err
				}
			}
			return reply(fmt.Sprintf(r.tr("Image previews: %t", "图片预览：%t"), r.preview) + "\n/settings on | off\n/settings en | zh")
		case "/cancel":
			b.queue.stop(id)
			return reply(r.tr("Your queue was cleared.", "已取消队列。"))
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
			if cmd != "/s" && cmd != "/send" && cmd != "/dl" && cmd != "/d" && !validURL(cmd) {
				return reply(r.tr(help, helpZH))
			}
		}
	}
	if !b.queue.add(job{id, func(c context.Context) { b.process(c, r) }}) {
		return reply(r.tr("Queue full", "队列已满"))
	}
	return nil
}

func split(s string) (string, string) {
	i := strings.IndexAny(s, " \t\r\n")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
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

func (b *bot) status(ctx context.Context, r request, header string) func(string) {
	status, _ := unpack.MessageID(b.send.To(r.peer).NoWebpage().Text(ctx, header))
	return func(s string) {
		if ctx.Err() != nil {
			return
		}
		if status > 0 {
			if _, err := b.send.To(r.peer).NoWebpage().Edit(status).Text(ctx, s); err == nil {
				return
			}
		}
		_, _ = b.send.To(r.peer).NoWebpage().Text(ctx, s)
	}
}

func (b *bot) batch(ctx context.Context, r request, header string) (int, int) {
	start := time.Now()
	edit := b.status(ctx, r, header)
	update := func(s string) { edit(header + "\n" + s) }
	items, err := b.items(ctx, r)
	if err != nil {
		update(r.tr("Invalid or unavailable list or URL.", "列表或链接无效。"))
		return 0, 1
	}
	done := 0
	last := time.Now()
	for i, item := range items {
		if ctx.Err() != nil {
			return done, i - done
		}
		if time.Since(last) > 10*time.Second {
			update(fmt.Sprintf(r.tr("Processing %d/%d", "处理中 %d/%d"), i+1, len(items)))
			last = time.Now()
		}
		if r.mirror {
			_, err = b.send.To(b.channel).ForwardIDs(r.peer, r.msg).Send(ctx)
		} else {
			report := func(phase string, n int64) {
				if time.Since(last) < 10*time.Second {
					return
				}
				update(fmt.Sprintf("%d/%d · %s %.1f MiB", i+1, len(items), phase, float64(n)/(1<<20)))
				last = time.Now()
			}
			err = b.transfer(ctx, item, r.preview, report)
		}
		if err != nil {
			log.Printf("item %d failed (%T)", i+1, err)
			continue
		}
		done++
		if _, err = b.db.Exec("UPDATE users SET total=total+1 WHERE id=?", r.peer.UserID); err != nil {
			log.Print(err)
		}
	}
	if ctx.Err() == nil {
		update(fmt.Sprintf(r.tr("Published %d/%d · Failed %d", "已发布 %d/%d · 失败 %d"), done, len(items), len(items)-done) + " · " + time.Since(start).Round(time.Second).String())
	}
	return done, len(items) - done
}
