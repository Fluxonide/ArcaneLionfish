package transfer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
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
	service := Service{HTTP: s.Client()}
	f, err := temporary()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = os.Stat(f.Name()); !os.IsNotExist(err) {
		t.Error("file still linked")
	}
	if _, err = service.fetch(t.Context(), s.URL, f, 4); err != tooLarge {
		t.Fatal(err)
	}
	name, err := service.fetch(t.Context(), s.URL, f, 5)
	if err != nil || name != "test.jpg" {
		t.Fatal(name, err)
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "12345" {
		t.Fatal(data, err)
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
	service := Service{HTTP: server.Client()}
	f, err := temporary()
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	b.SetBytes(size)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err = service.fetch(b.Context(), server.URL, f, fileLimit); err != nil {
			b.Fatal(err)
		}
		if info, err := f.Stat(); err != nil || info.Size() != size {
			b.Fatal("incomplete transfer")
		}
	}
}
