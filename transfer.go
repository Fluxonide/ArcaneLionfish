package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/unpack"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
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
		_, err = downloader.NewDownloader().Download(tg.NewClient(b.limits.wrap(conn)), d.AsInputDocumentFileLocation()).Stream(ctx, &l)
		if err != nil {
			return nil, err
		}
		return parseList(l.buf.String())
	}
	return b.commandItems(ctx, r.text)
}

func (b *bot) commandItems(ctx context.Context, text string) ([]item, error) {
	cmd, arg := split(text)
	cmd, _, _ = strings.Cut(cmd, "@")
	switch cmd {
	case "/send", "/s":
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
		return parseList(strings.Join(listURLs.FindAllString(string(data), -1), " "))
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

func imageFile(f *os.File) bool {
	var header [512]byte
	n, _ := f.ReadAt(header[:], 0)
	switch http.DetectContentType(header[:n]) {
	case "image/jpeg", "image/png", "image/webp":
		return true
	}
	return false
}

// libvips shrinks during decoding, avoiding a full-resolution Go pixel buffer.
// Pass the open, unlinked original as fd 3. The JPEG is written to stdout.
func preview(ctx context.Context, f *os.File, size int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for quality := 65; quality >= 20; quality -= 15 {
		output := fmt.Sprintf(".jpg[Q=%d,strip,optimize_coding]", quality)
		cmd := exec.CommandContext(ctx, "vips", "thumbnail", "/proc/self/fd/3", output, fmt.Sprint(size), "--size", "down", "--vips-concurrency=1", "--vips-cache-max=0")
		cmd.ExtraFiles = []*os.File{f}
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir()}
		data, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("libvips thumbnail: %w", err)
		}
		if _, err = jpeg.DecodeConfig(bytes.NewReader(data)); err != nil {
			return nil, err
		}
		if len(data) <= 1_000_000 {
			return data, nil
		}
		size = size * 4 / 5
	}
	return nil, tooLarge
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (b *bot) sendPreview(ctx context.Context, f *os.File, raw string, up *uploader.Uploader) (int, error) {
	var last error
	for _, size := range []int{1280, 1024} {
		data, err := preview(ctx, f, size)
		if err != nil {
			return 0, err
		}
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				if err := pause(ctx, time.Duration(attempt)*2*time.Second); err != nil {
					return 0, err
				}
			}
			photo, err := up.FromBytes(ctx, "preview.jpg", data)
			if err == nil {
				var sent tg.UpdatesClass
				sent, err = b.send.To(b.channel).Media(ctx, message.UploadedPhoto(photo, sourceCaption(raw)))
				if err == nil {
					return unpack.MessageID(sent, nil)
				}
			}
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			last = err
			log.Printf("photo %dpx attempt %d: %v", size, attempt+1, err)
		}
	}
	return 0, last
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
	up := uploader.NewUploader(b.api).WithThreads(2).WithProgress(&uploadProgress{report: report})
	dest := b.send.To(b.channel)
	if show && imageFile(f) {
		report("preview", 0)
		id, previewErr := b.sendPreview(ctx, f, it.url, up)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if previewErr != nil {
			log.Printf("preview failed, sending original only: %v", previewErr)
		} else {
			dest.Reply(id)
			report("original", 0)
			if it.caption == it.url {
				it.caption = ""
			}
			if err := pause(ctx, b.replyDelay); err != nil {
				return err
			}
		}
	}
	// Retry the original upload independently, without reposting the preview.
	var file tg.InputFileClass
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := pause(ctx, time.Duration(attempt)*2*time.Second); err != nil {
				return err
			}
		}
		if _, err = f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		file, err = up.Upload(ctx, uploader.NewUpload(name, f, info.Size()))
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if err != nil {
		return err
	}
	typ := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	if typ == "" {
		typ = "application/octet-stream"
	}
	_, err = dest.Media(ctx, message.File(file, fileCaption(it)).Filename(name).MIME(typ))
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
