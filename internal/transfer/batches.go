package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

var listURLs = regexp.MustCompile(`https?://[^\s]+`)

func Split(s string) (string, string) {
	i := strings.IndexAny(s, " \t\r\n")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimSpace(s[i:])
}

type Item struct{ URL, Caption string }

var invalid = errors.New("invalid input")

func parseList(s string) ([]Item, error) {
	fields := strings.Fields(strings.TrimPrefix(s, "\ufeff"))
	if len(fields) == 0 || len(fields) > 500 {
		return nil, invalid
	}
	out := make([]Item, 0, len(fields))
	for _, raw := range fields {
		if !ValidURL(raw) {
			return nil, invalid
		}
		out = append(out, Item{raw, raw})
	}
	return out, nil
}

type listBuffer struct{ buf bytes.Buffer }

func (l *listBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > ListLimit {
		return 0, tooLarge
	}
	return l.buf.Write(p)
}

func (b *Service) Items(ctx context.Context, text string, list *tg.Document, mirror bool) ([]Item, error) {
	if mirror {
		return []Item{{}}, nil
	}
	if d := list; d != nil {
		conn, err := b.Client.DC(ctx, d.DCID, 1)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		var l listBuffer
		_, err = downloader.NewDownloader().Download(tg.NewClient(b.Limits.Wrap(conn)), d.AsInputDocumentFileLocation()).Stream(ctx, &l)
		if err != nil {
			return nil, err
		}
		return parseList(l.buf.String())
	}
	return b.CommandItems(ctx, text)
}

func (b *Service) CommandItems(ctx context.Context, text string) ([]Item, error) {
	cmd, arg := Split(text)
	cmd, _, _ = strings.Cut(cmd, "@")
	switch cmd {
	case "/send", "/s":
		raw, caption := Split(arg)
		if !ValidURL(raw) {
			return nil, invalid
		}
		return []Item{{raw, caption}}, nil
	case "/dl", "/d":
		f, err := temporary()
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if _, err = b.fetch(ctx, arg, f, ListLimit); err != nil {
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
