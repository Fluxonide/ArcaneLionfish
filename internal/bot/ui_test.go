package bot

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"goferry/internal/queue"
	"goferry/internal/storage"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
)

func TestMenuAndProgress(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mu sync.Mutex
	var body string
	var markup tg.ReplyMarkupClass
	snapshot := func() (string, tg.ReplyMarkupClass) {
		mu.Lock()
		defer mu.Unlock()
		return body, markup
	}
	var answered int
	timerEdit := make(chan string, 1)
	api := tg.NewClient(telegram.InvokeFunc(func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
		switch v := in.(type) {
		case *tg.UploadSaveFilePartRequest:
			out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
			return nil
		case *tg.MessagesSendMessageRequest:
			mu.Lock()
			body, markup = v.Message, v.ReplyMarkup
			mu.Unlock()
		case *tg.MessagesSendMediaRequest:
			if _, ok := v.Media.(*tg.InputMediaUploadedPhoto); !ok {
				t.Fatalf("unexpected media %T", v.Media)
			}
			mu.Lock()
			body, markup = v.Message, v.ReplyMarkup
			mu.Unlock()
		case *tg.MessagesEditMessageRequest:
			if v.ID != 81 {
				t.Fatalf("edited %d", v.ID)
			}
			mu.Lock()
			body, markup = v.Message, v.ReplyMarkup
			mu.Unlock()
			if strings.Contains(v.Message, "11%") {
				select {
				case timerEdit <- v.Message:
				default:
				}
			}
		case *tg.MessagesSetBotCallbackAnswerRequest:
			answered++
			out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
			return nil
		default:
			t.Fatalf("unknown request %T", in)
		}
		out.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 81}
		return nil
	}))
	b := bot{admin: 42, db: db, api: api, send: message.NewSender(api)}
	b.queue = queue.New()
	ctx := t.Context()
	peer := &tg.PeerUser{UserID: 42}
	prevVersion := Version
	Version = "v1.0.0-rc.1"
	defer func() { Version = prevVersion }()
	if err := b.handle(ctx, tg.Entities{}, &tg.UpdateNewMessage{Message: &tg.Message{PeerID: peer, Message: "/start"}}); err != nil {
		t.Fatal(err)
	}
	if curBody, _ := snapshot(); !strings.Contains(curBody, "v1.0.0-rc.1") || strings.Contains(curBody, "Ready") {
		t.Fatalf("unexpected start message: %s", curBody)
	}
	click := func(action string) {
		t.Helper()
		curBody, curMarkup := snapshot()
		for _, row := range curMarkup.(*tg.ReplyInlineMarkup).Rows {
			for _, key := range row.Buttons {
				if cb, ok := key.(*tg.KeyboardButtonCallback); ok && string(cb.Data) == action {
					if err := b.callback(ctx, tg.Entities{}, &tg.UpdateBotCallbackQuery{Peer: peer, UserID: 42, MsgID: 81, Data: cb.Data}); err != nil {
						t.Fatal(err)
					}
					return
				}
			}
		}
		t.Fatalf("button %q missing from %s", action, curBody)
	}
	click("help")
	if curBody, _ := snapshot(); !strings.Contains(curBody, "/s Title") {
		t.Fatal(curBody)
	}
	click("home")
	click("settings")
	click("off")
	click("zh")
	if curBody, _ := snapshot(); !strings.Contains(curBody, "设置") {
		t.Fatal(curBody)
	}
	click("en")
	click("home")
	r := request{peer: &tg.InputPeerUser{UserID: 42}, msg: 55}
	if _, err := b.preferences(&r, ""); err != nil || r.preview || r.zh {
		t.Fatal(err, r)
	}
	b.queue.Add(42, func(context.Context) {})
	b.queue.Add(43, func(context.Context) {})
	click("stats")
	click("confirm")
	if _, n := b.queue.Snapshot(42); n != 1 {
		t.Fatal("cancelled before confirmation")
	}
	click("stop")
	_, a := b.queue.Snapshot(42)
	_, z := b.queue.Snapshot(43)
	if a != 0 || z != 1 || answered != 10 {
		t.Fatal("cancellation or acknowledgment failed", answered)
	}
	url := "https://example.org/list"
	p := b.newProgress(ctx, r)
	v := progressView{header: "Batch 1/12\nTitle", source: url, start: time.Now(), total: 42, finished: 3}
	p.set(v)
	p.render(false, 0)
	curBody, curMarkup := snapshot()
	keys := curMarkup.(*tg.ReplyInlineMarkup).Rows[0].Buttons
	if keys[0].(*tg.KeyboardButtonURL).URL != url || strings.Contains(curBody, url) || !strings.Contains(curBody, "7%") || string(keys[2].(*tg.KeyboardButtonCallback).Data) != "live:55" {
		t.Fatal(curBody, keys)
	}
	v.finished = 4
	v.phase = "↑"
	p.set(v)
	click("refresh")
	if curBody, _ := snapshot(); !strings.Contains(curBody, "9%") || !strings.Contains(curBody, "Uploading") {
		t.Fatal(curBody)
	}
	v.finished = 5
	p.set(v)
	click("refresh")
	if curBody, _ := snapshot(); strings.Contains(curBody, "11%") {
		t.Fatal("repeated refresh bypassed cooldown")
	}
	select {
	case text := <-timerEdit:
		if !strings.Contains(text, "File 6/42") {
			t.Fatal(text)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("timer did not refresh progress")
	}
	p.finish("Batch 1/12", bar(42, 42))
	if curBody, _ := snapshot(); !strings.Contains(curBody, "100%") {
		t.Fatal(curBody)
	}
	click("open_stats")
}

func TestRegisterCommands(t *testing.T) {
	var sets []*tg.BotsSetBotCommandsRequest
	api := tg.NewClient(telegram.InvokeFunc(func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
		switch v := in.(type) {
		case *tg.BotsSetBotCommandsRequest:
			sets = append(sets, v)
			out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
			return nil
		case *tg.UsersGetUsersRequest:
			out.(*tg.UserClassVector).Elems = []tg.UserClass{&tg.User{ID: 42, AccessHash: 99}}
			return nil
		default:
			t.Fatalf("unexpected request %T", in)
		}
		return nil
	}))
	b := bot{admin: 42, api: api}
	b.registerCommands(t.Context())
	if len(sets) != 4 {
		t.Fatalf("expected 4 command registrations, got %d", len(sets))
	}
	if _, ok := sets[0].Scope.(*tg.BotCommandScopeDefault); !ok || len(sets[0].Commands) != 6 {
		t.Fatalf("unexpected default commands: %+v", sets[0])
	}
	if peer, ok := sets[2].Scope.(*tg.BotCommandScopePeer); !ok || len(sets[2].Commands) != 8 {
		t.Fatalf("unexpected admin commands: %+v", sets[2])
	} else if u, ok := peer.Peer.(*tg.InputPeerUser); !ok || u.UserID != 42 || u.AccessHash != 99 {
		t.Fatalf("unexpected admin peer: %+v", peer.Peer)
	}
}
