package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

const ListLimit = 256 << 10
const fileLimit = 2000 << 20

type transientDownload struct{ error }

func (e transientDownload) Unwrap() error { return e.error }

// Retryable reports failures that occurred before any Telegram publication.
func Retryable(err error) bool {
	var transient transientDownload
	return errors.As(err, &transient)
}

var tooLarge = errors.New("file exceeds limit")

// Check the actual dial destination, including redirects and DNS changes.
func checkAddress(address string) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := ap.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		netip.MustParsePrefix("100.64.0.0/10").Contains(ip) ||
		netip.MustParsePrefix("64:ff9b::/96").Contains(ip) ||
		ip.String() == "168.63.129.16" {
		return errors.New("non-public destination")
	}
	return nil
}

var web = &http.Client{Timeout: 45 * time.Minute, Transport: &http.Transport{
	DialContext:         (&net.Dialer{Timeout: 15 * time.Second, ControlContext: publicOnly}).DialContext,
	TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 30 * time.Second,
}}

func publicOnly(_ context.Context, _, addr string, _ syscall.RawConn) error {
	return checkAddress(addr)
}

func ValidURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func (b *Service) fetch(ctx context.Context, raw string, f *os.File, limit int64) (string, error) {
	return b.fetchProgress(ctx, raw, f, limit, nil)
}

type progressWriter struct {
	file    *os.File
	written int64
	report  func(string, int64)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	w.written += int64(n)
	if w.report != nil {
		w.report("↓", w.written)
	}
	return n, err
}

func (b *Service) fetchProgress(ctx context.Context, raw string, f *os.File, limit int64, report func(string, int64)) (string, error) {
	if !ValidURL(raw) {
		return "", errors.New("invalid URL")
	}
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Second * time.Duration(attempt)):
			}
		}
		if err := f.Truncate(0); err != nil {
			return "", err
		}
		if _, err := f.Seek(0, 0); err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
		if err != nil {
			return "", err
		}
		origin := req.URL.Scheme + "://" + req.URL.Host
		req.Header.Set("Referer", origin+"/")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("Cache-Control", "no-cache")
		if limit == ListLimit {
			req.Header.Set("Accept", "text/plain,text/html,*/*")
		} else {
			req.Header.Set("Accept", "image/*,video/*,*/*")
			req.Header.Set("Origin", origin)
		}
		client := b.HTTP
		if client == nil {
			client = web
		}
		res, err := client.Do(req)
		if err != nil {
			last = err
			continue
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			last = fmt.Errorf("HTTP %d", res.StatusCode)
			if res.StatusCode == 408 || res.StatusCode == 429 || res.StatusCode >= 500 {
				last = transientDownload{last}
			}
			if res.StatusCode < 500 && res.StatusCode != 429 {
				break
			}
			continue
		}
		if res.ContentLength > limit {
			res.Body.Close()
			return "", tooLarge
		}
		n, err := io.Copy(&progressWriter{file: f, report: report}, io.LimitReader(res.Body, limit+1))
		res.Body.Close()
		if n > limit {
			return "", tooLarge
		}
		if err != nil {
			last = err
			continue
		}
		if n == 0 {
			return "", errors.New("empty download")
		}
		name := path.Base(res.Request.URL.Path)
		if _, p, e := mime.ParseMediaType(res.Header.Get("Content-Disposition")); e == nil && p["filename"] != "" {
			name = path.Base(strings.ReplaceAll(p["filename"], "\\", "/"))
		}
		if name == "/" || name == "." || name == ".." || len(name) > 240 {
			name = "download"
		}
		_, err = f.Seek(0, 0)
		return name, err
	}
	var network net.Error
	if errors.As(last, &network) || errors.Is(last, io.ErrUnexpectedEOF) || errors.Is(last, syscall.ECONNRESET) {
		return "", transientDownload{last}
	}
	return "", last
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
