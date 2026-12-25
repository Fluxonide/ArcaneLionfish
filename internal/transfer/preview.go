package transfer

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/unpack"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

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

func (b *Service) sendPreview(ctx context.Context, f *os.File, raw string, up *uploader.Uploader) (int, error) {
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
				sent, err = b.Send.To(b.Channel).Media(ctx, message.UploadedPhoto(photo, sourceCaption(raw)))
				if err == nil {
					return unpack.MessageID(sent, nil)
				}
			}
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			last = err
			log.Printf("WARN  Photo %dpx attempt %d: %v", size, attempt+1, err)
		}
	}
	return 0, last
}
