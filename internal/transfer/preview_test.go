package transfer

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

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
