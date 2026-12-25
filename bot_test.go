package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
)

func TestPublicAddress(t *testing.T) {
	for _, a := range []string{"127.0.0.1:80", "[::1]:80", "[::ffff:10.2.3.4]:80", "169.254.169.254:80", "100.100.100.200:80", "192.168.1.1:443", "[fd00::1]:443"} {
		if checkAddress(a) == nil {
			t.Error(a)
		}
	}
	if checkAddress("1.1.1.1:443") != nil {
		t.Fatal("public address rejected")
	}
}

func TestFetch(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="../../test.jpg"`)
		io.WriteString(w, "12345")
	}))
	defer s.Close()
	old := web
	defer func() { web = old }()
	web = s.Client()
	f, err := temporary()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = os.Stat(f.Name()); !os.IsNotExist(err) {
		t.Error("file still linked")
	}
	if _, err = fetch(t.Context(), s.URL, f, 4); err != tooLarge {
		t.Fatal(err)
	}
	name, err := fetch(t.Context(), s.URL, f, 5)
	if err != nil || name != "test.jpg" {
		t.Fatal(name, err)
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "12345" {
		t.Fatal(data, err)
	}
}

func TestCommands(t *testing.T) {
	b := bot{}
	items, err := b.items(t.Context(), request{text: "/send https://example.org/a hi\nthere"})
	if err != nil || len(items) != 1 || items[0].caption != "hi\nthere" {
		t.Fatal(items, err)
	}
	if _, err = parseList("https://example.org\nfile:///etc/test"); err == nil {
		t.Fatal("expected rejection")
	}
	if items, err = parseList("https://one.test\nhttps://two.test"); err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	if !slices.Equal(deleteIDs("https://t.me/c/42/8 https://t.me/c/42/10", 42), []int{8, 9, 10}) {
		t.Error("range")
	}
	for _, s := range []string{"https://t.me/c/41/8 https://t.me/c/42/10", "https://t.me/c/42/8 https://t.me/c/42/108", "https://t.me/c/42/10 https://t.me/c/42/8"} {
		if deleteIDs(s, 42) != nil {
			t.Error(s)
		}
	}
	if len(utf16.Encode([]rune(caption(string(bytes.Repeat([]byte("😀"), 700)))))) > 1024 {
		t.Error("long caption")
	}
	if err := b.handle(t.Context(), tg.Entities{}, &tg.UpdateNewMessage{Message: &tg.Message{PeerID: &tg.PeerUser{UserID: 1}}}); err != nil {
		t.Fatal(err)
	}
}

func TestPreview(t *testing.T) {
	f, err := temporary()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = jpeg.Encode(f, image.NewGray(image.Rect(0, 0, 6000, 4002)), nil); err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(33 << 20); err != nil {
		t.Fatal(err)
	}
	if !imageFile(f) {
		t.Fatal("JPEG not detected")
	}
	for _, size := range []int{1280, 1024} {
		data, err := preview(t.Context(), f, size)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != size || cfg.Height != int(float64(size)*4002/6000+0.5) || len(data) > 1_000_000 {
			t.Fatal(cfg, len(data), err)
		}
		t.Logf("6000x4002 => %dx%d, %d bytes", cfg.Width, cfg.Height, len(data))
	}
}

func TestQueue(t *testing.T) {
	var q jobQueue
	q.init()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	started := make(chan struct{})
	q.add(job{1, func(c context.Context) { close(started); <-c.Done() }})
	q.add(job{1, func(context.Context) { t.Error("canceled job ran") }})
	q.add(job{2, func(context.Context) { cancel() }})
	done := make(chan error, 1)
	go func() { done <- q.work(ctx) }()
	select {
	case <-started:
		q.stop(1)
	case <-ctx.Done():
		t.Fatal("worker stalled")
	}
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
}

func TestStore(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO users(id) VALUES(1); UPDATE users SET preview=0,total=total+1,lang='zh' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var total int
	var preview bool
	var lang string
	err = db.QueryRow("SELECT total,preview,lang FROM users WHERE id=1").Scan(&total, &preview, &lang)
	if err != nil || total != 1 || preview || lang != "zh" {
		t.Fatal(err, total, preview, lang)
	}
}

func TestMultipleCommands(t *testing.T) {
	b := bot{}
	var items []item
	for _, part := range blocks(request{text: "/send https://one.test title\nsecond line\n/send https://two.test more"}) {
		parsed, err := b.commandItems(t.Context(), part.text)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, parsed...)
	}
	if len(items) != 2 || items[0].caption != "title\nsecond line" || items[1].caption != "more" {
		t.Fatal(items)
	}
}

func BenchmarkStream(b *testing.B) {
	const size = 100 << 20
	block := make([]byte, 1<<16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < size/len(block); i++ {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	old := web
	defer func() { web = old }()
	web = server.Client()
	f, err := temporary()
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	b.SetBytes(size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err = fetch(b.Context(), server.URL, f, fileLimit); err != nil {
			b.Fatal(err)
		}
		if info, err := f.Stat(); err != nil || info.Size() != size {
			b.Fatal("incomplete transfer")
		}
	}
}

func TestPairedBatches(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 4800, 3200)), nil); err != nil {
		t.Fatal(err)
	}
	var step atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(step.Add(1)) - 1
		switch n % 3 {
		case 1:
			if r.URL.Path != fmt.Sprintf("/list/%d", n/3) {
				t.Errorf("unexpected list %s", r.URL.Path)
			}
			fmt.Fprintf(w, "List:\nhttp://%s/file/%d", r.Host, n/3)
		case 2:
			if r.URL.Path != fmt.Sprintf("/file/%d", n/3) {
				t.Errorf("unexpected file %s", r.URL.Path)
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
	old := web
	defer func() { web = old }()
	web = srv.Client()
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
	b.queue.init()
	var text strings.Builder
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&text, "/s #one #two Title %d & more\n\n<a href=\"https://example.org/%d?a=1&b=2#post\">Source</a>\n/d %s/list/%d\n", i, i, srv.URL, i)
	}
	err = b.handle(t.Context(), tg.Entities{}, &tg.UpdateNewMessage{Message: &tg.Message{PeerID: &tg.PeerUser{UserID: 42}, Message: text.String()}})
	if err != nil || len(b.queue.pending) != 1 {
		t.Fatal("message rejected", err)
	}
	b.queue.pending[0].run(t.Context())
	if privateMessages != 1 {
		t.Fatalf("expected one live message, got %d", privateMessages)
	}
	if step.Load() != 36 || !strings.Contains(summary, "All 12 batches complete") || !strings.Contains(summary, "11 successful · 1 failed") || photos != 11 || docs != 11 {
		t.Fatal(step.Load(), summary)
	}
}
