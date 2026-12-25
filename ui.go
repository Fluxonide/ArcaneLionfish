package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func button(label, action string) tg.KeyboardButtonClass {
	return &tg.KeyboardButtonCallback{Text: label, Data: []byte(action)}
}
func row(buttons ...tg.KeyboardButtonClass) tg.KeyboardButtonRow {
	return tg.KeyboardButtonRow{Buttons: buttons}
}
func keyboard(rows ...tg.KeyboardButtonRow) *tg.ReplyInlineMarkup {
	return &tg.ReplyInlineMarkup{Rows: rows}
}

func (b *bot) preferences(r *request, action string) (int, error) {
	id := r.peer.UserID
	if _, err := b.db.Exec("INSERT OR IGNORE INTO users(id) VALUES(?)", id); err != nil {
		return 0, err
	}
	switch action {
	case "en", "zh":
		if _, err := b.db.Exec("UPDATE users SET lang=? WHERE id=?", action, id); err != nil {
			return 0, err
		}
	case "on", "off":
		if _, err := b.db.Exec("UPDATE users SET preview=? WHERE id=?", action == "on", id); err != nil {
			return 0, err
		}
	}
	var total int
	var lang string
	err := b.db.QueryRow("SELECT total,preview,lang FROM users WHERE id=?", id).Scan(&total, &r.preview, &lang)
	r.zh = lang == "zh"
	return total, err
}

func (b *bot) menu(ctx context.Context, r request, action string, edit int) error {
	total, err := b.preferences(&r, action)
	if err != nil {
		return err
	}
	tr := r.tr
	id := r.peer.UserID
	active, waiting := b.queue.snapshot(id)
	state := tr("Ready", "就绪")
	if active {
		state = tr("Transferring", "传输中")
	} else if waiting > 0 {
		state = tr("Queued", "排队中")
	}
	setting := tr("Off", "关")
	toggle := "on"
	if r.preview {
		setting = tr("On", "开")
		toggle = "off"
	}
	back := row(button(tr("‹ Home", "‹ 主页"), "home"))
	var text string
	var keys *tg.ReplyInlineMarkup
	switch action {
	case "help":
		text = tr("<b>How to send</b>\n\nPaste links, attach a .txt list or forward media.\n\n<code>/d URL</code>   Download a hosted list\n/cancel   Stop your transfers\n/stats   View your queue\n/settings   Previews and language", "<b>发送方法</b>\n\n发送链接、.txt 文件或媒体。\n\n<code>/d 链接</code>   下载列表\n/cancel   取消传输\n/stats   查看队列\n/settings   预览和语言")
		if id == b.admin {
			text += tr("\n\n<b>Admin</b>\n<code>/s Title</code>   Post a heading\n<code>/s URL caption</code>   Send a file\n<code>/del FIRST LAST</code>   Delete a range\n\nRepeat /s and /d on separate lines for multiple batches. /send and /dl also work.", "\n\n<b>管理员</b>\n<code>/s 标题</code>   发送标题\n<code>/s 链接 说明</code>   发送文件\n<code>/del 开始链接 结束链接</code>   批量删除\n\n多批次请分行发送 /s 和 /d。也支持 /send 和 /dl。")
		}
		keys = keyboard(back)
	case "settings", "on", "off", "en", "zh":
		text = tr("<b>Settings</b>\n\nPreviews send a compressed photo first, then the full-quality original as a file. Changes apply to new requests.", "<b>设置</b>\n\n开启预览后先发送压缩图片，再回复原始文件。更改适用于新任务。")
		keys = keyboard(row(button(tr("Image previews · ", "图片预览 · ")+setting, toggle)), row(button(tr("✓ English", "English"), "en"), button(tr("中文", "✓ 中文"), "zh")), back)
	case "stats":
		text = fmt.Sprintf(tr("<b>Your transfers</b>\n\n%s  ·  %d queued\n%d files published", "<b>我的传输</b>\n\n%s  ·  %d 个等待中\n已发布 %d 个文件"), state, waiting, total)
		keys = keyboard(row(button(tr("Refresh", "刷新"), "stats")))
		if active || waiting > 0 {
			keys.Rows = append(keys.Rows, row(button(tr("Cancel all…", "取消全部…"), "confirm")))
		}
		keys.Rows = append(keys.Rows, back)
	case "confirm":
		text = tr("<b>Cancel all transfers?</b>\n\nThis stops your current transfer and clears your queue. Published files stay in the channel.", "<b>取消全部传输？</b>\n\n停止当前任务并清空你的队列。已发布的文件不受影响。")
		keys = keyboard(row(button(tr("Keep going", "继续"), "stats"), button(tr("Cancel all", "取消全部"), "stop")))
	case "stop":
		b.queue.stop(id)
		text = tr("<b>Cancelled</b>\nYour queue is clear.", "<b>已取消</b>\n队列已清空。")
		keys = keyboard(back)
	default:
		text = fmt.Sprintf(tr("<b>ArcaneLionfish</b>  ·  %s\n\nSend a link, a .txt list or Telegram media.\n\n%d published  ·  %d queued", "<b>ArcaneLionfish</b>  ·  %s\n\n发送链接、.txt 列表或 Telegram 媒体。\n\n已发布 %d 个  ·  等待中 %d 个"), state, total, waiting)
		keys = keyboard(row(button(tr("Transfers", "我的传输"), "stats"), button(tr("Settings", "设置"), "settings")), row(button(tr("How to send", "发送方法"), "help")))
	}
	dst := b.send.To(r.peer).NoWebpage().Markup(keys)
	if edit == 0 {
		_, err = dst.StyledText(ctx, html.String(nil, text))
	} else {
		_, err = dst.Edit(edit).StyledText(ctx, html.String(nil, text))
	}
	if tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
		return nil
	}
	return err
}

func (b *bot) callback(ctx context.Context, e tg.Entities, q *tg.UpdateBotCallbackQuery) error {
	p, ok := q.Peer.(*tg.PeerUser)
	if !ok || p.UserID != q.UserID || (q.UserID != b.admin && !b.allowed[q.UserID]) {
		return nil
	}
	peer := &tg.InputPeerUser{UserID: q.UserID}
	if user := e.Users[q.UserID]; user != nil {
		peer.AccessHash = user.AccessHash
	}
	ack, cancel := context.WithTimeout(ctx, time.Second)
	_, _ = b.api.MessagesSetBotCallbackAnswer(ack, &tg.MessagesSetBotCallbackAnswerRequest{QueryID: q.QueryID})
	cancel()
	action := string(q.Data)
	if action == "open_stats" {
		return b.menu(ctx, request{peer: peer}, "stats", 0)
	}
	if action == "refresh" || strings.HasPrefix(action, "live:") {
		progress := b.current.Load()
		if progress == nil || progress.r.peer.UserID != q.UserID {
			return nil
		}
		if action == "refresh" {
			progress.render(false, q.MsgID)
			return nil
		}
		if action != fmt.Sprintf("live:%d", progress.r.msg) {
			return nil
		}
		active, _ := b.queue.snapshot(q.UserID)
		if !active {
			return nil
		}
		return b.menu(ctx, request{peer: peer}, "confirm", 0)
	}
	return b.menu(ctx, request{peer: peer}, action, q.MsgID)
}
