package bot

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"arcanelionfish/internal/queue"
	"arcanelionfish/internal/storage"
	"arcanelionfish/internal/transfer"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
)

func TestCommands(t *testing.T) {
	b := bot{}
	if !slices.Equal(deleteIDs("https://t.me/c/42/8 https://t.me/c/42/10", 42), []int{8, 9, 10}) {
		t.Error("range")
	}
	for _, s := range []string{"https://t.me/c/41/8 https://t.me/c/42/10", "https://t.me/c/42/8 https://t.me/c/42/108", "https://t.me/c/42/10 https://t.me/c/42/8"} {
		if deleteIDs(s, 42) != nil {
			t.Error(s)
		}
	}
	if err := b.handle(t.Context(), tg.Entities{}, &tg.UpdateNewMessage{Message: &tg.Message{PeerID: &tg.PeerUser{UserID: 1}}}); err != nil {
		t.Fatal(err)
	}
}

func TestMultipleCommands(t *testing.T) {
	b := bot{}
	var items []transfer.Item
	for _, part := range blocks(request{text: "/send https://one.test title\nsecond line\n/send https://two.test more"}) {
		parsed, err := b.files.CommandItems(t.Context(), part.text)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, parsed...)
	}
	if len(items) != 2 || items[0].Caption != "title\nsecond line" || items[1].Caption != "more" {
		t.Fatal(items)
	}
}

func TestPairedBatches(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 4800, 3200)), nil); err != nil {
		t.Fatal(err)
	}
	var step atomic.Int32
	var timedOut atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/after-retry" {
			if step.Load() != 15 {
				t.Error("next file requested before retry completed")
			}
			_, _ = w.Write(original.Bytes())
			return
		}
		n := int(step.Add(1)) - 1
		switch n % 3 {
		case 1:
			if r.URL.Path != fmt.Sprintf("/list/%d", n/3) {
				t.Errorf("unexpected list %s", r.URL.Path)
			}
			fmt.Fprintf(w, "List:\nhttp://%s/file/%d", r.Host, n/3)
			if n/3 == 4 {
				fmt.Fprintf(w, "\nhttp://%s/after-retry", r.Host)
			}
		case 2:
			if r.URL.Path != fmt.Sprintf("/file/%d", n/3) {
				t.Errorf("unexpected file %s", r.URL.Path)
			}
			if n/3 == 4 && !timedOut.Swap(true) {
				step.Add(-1)
				w.WriteHeader(http.StatusRequestTimeout)
				return
			}
			if n/3 == 3 {
				http.NotFound(w, r)
				return
			}
			if _, err := w.Write(original.Bytes()); err != nil {
				t.Error(err)
			}
		default:
			t.Error("list before heading")
		}
	}))
	defer srv.Close()

	var summary string
	var photos, docs, privateMessages int
	var mu sync.Mutex
	uploads := map[int64]map[int][]byte{}
	assembled := func(file tg.InputFileClass) []byte {
		f := file.(*tg.InputFile)
		var data []byte
		for i := 0; i < f.Parts; i++ {
			data = append(data, uploads[f.ID][i]...)
		}
		delete(uploads, f.ID)
		return data
	}
	rpc := telegram.InvokeFunc(func(_ context.Context, in bin.Encoder, out bin.Decoder) error {
		mu.Lock()
		defer mu.Unlock()
		switch v := in.(type) {
		case *tg.MessagesSendMessageRequest:
			if _, ok := v.Peer.(*tg.InputPeerUser); ok {
				privateMessages++
			}
			if _, ok := v.Peer.(*tg.InputPeerChannel); ok {
				n := int(step.Add(1)) - 1
				if n%3 != 0 || !v.NoWebpage || v.Message != fmt.Sprintf("#one #two Title %d & more\n\nSource", n/3) {
					t.Errorf("heading %d: %q", n, v.Message)
				}
				var bold, underline, link bool
				for _, entity := range v.Entities {
					switch e := entity.(type) {
					case *tg.MessageEntityBold:
						bold = e.Offset == 10
					case *tg.MessageEntityUnderline:
						underline = e.Offset == 10
					case *tg.MessageEntityTextURL:
						link = e.URL == fmt.Sprintf("https://example.org/%d?a=1&b=2#post", n/3)
					}
				}
				if !bold || !underline || !link {
					t.Errorf("bad formatting: %+v", v.Entities)
				}
			}
		case *tg.UploadSaveFilePartRequest:
			if uploads[v.FileID] == nil {
				uploads[v.FileID] = map[int][]byte{}
			}
			uploads[v.FileID][v.FilePart] = bytes.Clone(v.Bytes)
			out.(*tg.BoolBox).Bool = &tg.BoolTrue{}
			return nil
		case *tg.MessagesSendMediaRequest:
			switch media := v.Media.(type) {
			case *tg.InputMediaUploadedPhoto:
				photos++
				data := assembled(media.File)
				cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
				if err != nil || cfg.Width != 1280 || cfg.Height != 853 || len(data) >= original.Len() {
					t.Errorf("expected compressed photo first: %v %v", cfg, err)
				}
				if !strings.HasPrefix(v.Message, "Source: "+srv.URL) {
					t.Error(v.Message)
				}
			case *tg.InputMediaUploadedDocument:
				docs++
				if !bytes.Equal(assembled(media.File), original.Bytes()) {
					t.Error("document differs from original")
				}
				if reply, ok := v.ReplyTo.(*tg.InputReplyToMessage); !ok || reply.ReplyToMsgID != 1 || !media.ForceFile || docs != photos {
					t.Error("missing preview reply")
				}
			default:
				t.Errorf("unexpected media %T", v.Media)
			}
		case *tg.MessagesEditMessageRequest:
			summary = v.Message
		default:
			t.Fatalf("unexpected RPC %T", in)
		}
		out.(*tg.UpdatesBox).Updates = &tg.UpdateShortSentMessage{ID: 1}
		return nil
	})
	b := bot{api: tg.NewClient(rpc), admin: 42, db: db, channel: &tg.InputPeerChannel{ChannelID: 123}, send: message.NewSender(tg.NewClient(rpc))}
	b.queue = queue.New()
	b.files = transfer.Service{HTTP: srv.Client(), Send: b.send, API: b.api, Channel: b.channel}
	var text strings.Builder
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&text, "/s #one #two Title %d & more\n\n<a href=\"https://example.org/%d?a=1&b=2#post\">Source</a>\n/d %s/list/%d\n", i, i, srv.URL, i)
	}
	err = b.handle(t.Context(), tg.Entities{}, &tg.UpdateNewMessage{Message: &tg.Message{PeerID: &tg.PeerUser{UserID: 42}, Message: text.String()}})
	if _, n := b.queue.Snapshot(42); err != nil || n != 1 {
		t.Fatal("message rejected", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.queue.Add(42, func(context.Context) { cancel() })
	if err := b.queue.Run(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	if privateMessages != 1 {
		t.Fatalf("expected one live message, got %d", privateMessages)
	}
	for _, detail := range []string{"Recovered 1 via auto-retry", "Batch 4/12 · file 1/1", "HTTP 404", srv.URL + "/file/3"} {
		if !strings.Contains(summary, detail) {
			t.Fatalf("missing %q in %s", detail, summary)
		}
	}
	if step.Load() != 36 || !strings.Contains(summary, "All 12 batches complete") || !strings.Contains(summary, "12 successful · 1 failed") || photos != 12 || docs != 12 {
		t.Fatal(step.Load(), summary)
	}
}
