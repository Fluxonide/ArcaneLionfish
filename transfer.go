package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"os"
	"path"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/disintegration/imaging"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/message/unpack"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	_ "golang.org/x/image/webp"
)

type item struct{ url, caption string }

var invalid = errors.New("invalid input")

func parseList(s string) ([]item, error) {
	fields := strings.Fields(strings.TrimPrefix(s, "\ufeff"))
	if len(fields) == 0 || len(fields) > 500 {
		return nil, invalid
	}
	out := make([]item, 0, len(fields))
	for _, raw := range fields {
		if !validURL(raw) {
			return nil, invalid
		}
		out = append(out, item{raw, raw})
	}
	return out, nil
}

type listBuffer struct{ buf bytes.Buffer }

func (l *listBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > listLimit {
		return 0, tooLarge
	}
	return l.buf.Write(p)
}

func (b *bot) items(ctx context.Context, r request) ([]item, error) {
	if r.mirror {
		return []item{{}}, nil
	}
	if d := r.list; d != nil {
		conn, err := b.client.DC(ctx, d.DCID, 1)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		var l listBuffer
		_, err = downloader.NewDownloader().Download(tg.NewClient(conn), d.AsInputDocumentFileLocation()).Stream(ctx, &l)
		if err != nil {
			return nil, err
		}
		return parseList(l.buf.String())
	}
	if strings.HasPrefix(r.text, "/") && strings.Contains(r.text, "\n/") {
		var all []item
		for i, block := range strings.Split(r.text, "\n/") {
			if i > 0 {
				block = "/" + block
			}
			part, err := b.commandItems(ctx, strings.TrimSpace(block))
			if err != nil {
				return nil, err
			}
			if len(all)+len(part) > 500 {
				return nil, tooLarge
			}
			all = append(all, part...)
		}
		return all, nil
	}
	return b.commandItems(ctx, r.text)
}

func (b *bot) commandItems(ctx context.Context, text string) ([]item, error) {
	cmd, arg := split(text)
	cmd, _, _ = strings.Cut(cmd, "@")
	switch cmd {
	case "/send":
		raw, caption := split(arg)
		if !validURL(raw) {
			return nil, invalid
		}
		return []item{{raw, caption}}, nil
	case "/dl", "/d":
		f, err := temporary()
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if _, err = fetch(ctx, arg, f, listLimit); err != nil {
			return nil, err
		}
		data, err := io.ReadAll(f)
		if err != nil {
			return nil, err
		}
		return parseList(string(data))
	default:
		return parseList(text)
	}
}

// Unlink immediately so cancellation and process exits cannot leave downloads behind.
func temporary() (*os.File, error) {
	f, err := os.CreateTemp("", "lionfish-*")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func preview(f io.ReadSeeker) []byte {
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png" && format != "webp") || cfg.Height < 1 || cfg.Width < 1 || cfg.Width > 8_000_000/cfg.Height {
		return nil
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil
	}
	small := imaging.Fit(img, 1280, 1280, imaging.Linear)
	var buf bytes.Buffer
	for _, q := range []int{83, 65, 45} {
		buf.Reset()
		if jpeg.Encode(&buf, small, &jpeg.Options{Quality: q}) == nil && buf.Len() <= 1<<20 {
			return buf.Bytes()
		}
	}
	return nil
}

func caption(s string) string {
	if len(utf16.Encode([]rune(s))) <= 1024 {
		return s
	}
	return string(utf16.Decode(utf16.Encode([]rune(s))[:1023])) + "…"
}

func (b *bot) transfer(ctx context.Context, it item, show bool, report func(string, int64)) error {
	f, err := temporary()
	if err != nil {
		return err
	}
	defer f.Close()
	name, err := fetchProgress(ctx, it.url, f, fileLimit, report)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	var thumb []byte
	if show && info.Size() <= 32<<20 {
		thumb = preview(f)
	}
	if _, err = f.Seek(0, 0); err != nil {
		return err
	}
	up := uploader.NewUploader(b.client.API()).WithThreads(2).WithProgress(&uploadProgress{report: report})
	file, err := up.Upload(ctx, uploader.NewUpload(name, f, info.Size()))
	if err != nil {
		return err
	}
	dest := b.send.To(b.channel)
	if thumb != nil {
		photo, err := up.FromBytes(ctx, "preview.jpg", thumb)
		if err == nil {
			id, err := unpack.MessageID(b.send.To(b.channel).Media(ctx, message.UploadedPhoto(photo, styling.Plain(caption(it.url)))))
			if err == nil {
				dest.Reply(id)
				if it.caption == it.url {
					it.caption = ""
				}
			}
		}
	}
	typ := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	if typ == "" {
		typ = "application/octet-stream"
	}
	_, err = dest.Media(ctx, message.File(file, styling.Plain(caption(it.caption))).Filename(name).MIME(typ))
	return err
}

type uploadProgress struct {
	mu     sync.Mutex
	report func(string, int64)
}

func (p *uploadProgress) Chunk(ctx context.Context, s uploader.ProgressState) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.report("↑", s.Uploaded)
	return ctx.Err()
}
