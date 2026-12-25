package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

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
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1500, 300)), nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(preview(bytes.NewReader(buf.Bytes()))))
	if err != nil || cfg.Width != 1280 || cfg.Height != 256 {
		t.Fatal(cfg, err)
	}
	if preview(bytes.NewReader([]byte("bad"))) != nil {
		t.Error("invalid image")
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
	items, err := b.items(t.Context(), request{text: "/send https://one.test title\nsecond line\n/send https://two.test more"})
	if err != nil || len(items) != 2 || items[0].caption != "title\nsecond line" || items[1].caption != "more" {
		t.Fatal(items, err)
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
