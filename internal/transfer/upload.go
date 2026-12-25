package transfer

import (
	"context"
	stdhtml "html"
	"io"
	"log"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"arcanelionfish/internal/ratelimit"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/message/styling"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

type Service struct {
	Client     *telegram.Client
	Limits     *ratelimit.Limiter
	API        *tg.Client
	Send       *message.Sender
	Channel    *tg.InputPeerChannel
	ReplyDelay time.Duration
	HTTP       *http.Client
}

var hashtag = regexp.MustCompile(`#\w+`)

// Match the original caption format. Leave hashtags and subsequent HTML lines intact.
func Formatted(text string) styling.StyledTextOption {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.TrimSpace(hashtag.ReplaceAllString(line, "")) == "" {
			continue
		}
		var out strings.Builder
		title := func(part string) {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				part = strings.Replace(part, trimmed, "<b><u>"+trimmed+"</u></b>", 1)
			}
			out.WriteString(part)
		}
		pos := 0
		for _, m := range hashtag.FindAllStringIndex(line, -1) {
			title(line[pos:m[0]])
			out.WriteString(line[m[0]:m[1]])
			pos = m[1]
		}
		title(line[pos:])
		lines[i] = out.String()
		break
	}
	return html.String(nil, strings.Join(lines, "\n"))
}

func sourceCaption(raw string) styling.StyledTextOption {
	return html.String(nil, "Source: <code>"+stdhtml.EscapeString(strings.TrimPrefix(caption("Source: "+raw), "Source: "))+"</code>")
}

func fileCaption(it Item) styling.StyledTextOption {
	if it.Caption == it.URL {
		return sourceCaption(it.URL)
	}
	if it.Caption == "" {
		return styling.Plain(caption(it.Caption))
	}
	return Formatted(caption(it.Caption))
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func caption(s string) string {
	if len(utf16.Encode([]rune(s))) <= 1024 {
		return s
	}
	return string(utf16.Decode(utf16.Encode([]rune(s))[:1023])) + "…"
}

func (b *Service) Upload(ctx context.Context, it Item, show bool, report func(string, int64)) error {
	f, err := temporary()
	if err != nil {
		return err
	}
	defer f.Close()
	name, err := b.fetchProgress(ctx, it.URL, f, fileLimit, report)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	up := uploader.NewUploader(b.API).WithThreads(2).WithProgress(&uploadProgress{report: report})
	dest := b.Send.To(b.Channel)
	if show && imageFile(f) {
		report("preview", 0)
		id, previewErr := b.sendPreview(ctx, f, it.URL, up)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if previewErr != nil {
			log.Printf("WARN  Preview failed, sending original only: %v", previewErr)
		} else {
			dest.Reply(id)
			report("original", 0)
			if it.Caption == it.URL {
				it.Caption = ""
			}
			if err := pause(ctx, b.ReplyDelay); err != nil {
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
