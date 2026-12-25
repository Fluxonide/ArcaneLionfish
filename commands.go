package main

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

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
			if cmd != "/s" && cmd != "/send" && cmd != "/dl" && cmd != "/d" && !validURL(cmd) {
				return b.menu(ctx, r, "help", 0)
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

func (b *bot) batch(ctx context.Context, r request, header, source string, p *progress) (int, int) {
	v := progressView{header: header, source: source, start: time.Now()}
	p.set(v)
	p.render(false, 0)
	items, err := b.items(ctx, r)
	if err != nil {
		v.summary = r.tr("Invalid or unavailable list or URL.", "列表或链接无效。")
		p.set(v)
		return 0, 1
	}
	v.total = len(items)
	for i, item := range items {
		if ctx.Err() != nil {
			break
		}
		report := func(phase string, n int64) {
			v.phase, v.bytes = phase, n
			p.set(v)
		}
		if r.mirror {
			report("mirror", 0)
		} else {
			report("↓", 0)
		}
		if i == 0 {
			p.render(false, 0)
		}
		if r.mirror {
			_, err = b.send.To(b.channel).ForwardIDs(r.peer, r.msg).Send(ctx)
		} else {
			err = b.transfer(ctx, item, r.preview, report)
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			log.Printf("item %d failed (%T)", i+1, err)
			v.failed++
		} else if _, err = b.db.Exec("UPDATE users SET total=total+1 WHERE id=?", r.peer.UserID); err != nil {
			log.Print(err)
		}
		v.finished++
		p.set(v)
	}
	return v.finished - v.failed, v.failed
}
