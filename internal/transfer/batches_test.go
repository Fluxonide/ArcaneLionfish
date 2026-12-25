package transfer

import (
	"bytes"
	"testing"
	"unicode/utf16"
)

func TestCommands(t *testing.T) {
	b := Service{}
	items, err := b.CommandItems(t.Context(), "/send https://example.org/a hi\nthere")
	if err != nil || len(items) != 1 || items[0].Caption != "hi\nthere" {
		t.Fatal(items, err)
	}
	if _, err = parseList("https://example.org\nfile:///etc/test"); err == nil {
		t.Fatal("expected rejection")
	}
	if items, err = parseList("https://one.test\nhttps://two.test"); err != nil || len(items) != 2 {
		t.Fatal(items, err)
	}
	if len(utf16.Encode([]rune(caption(string(bytes.Repeat([]byte("😀"), 700)))))) > 1024 {
		t.Error("long caption")
	}
}
