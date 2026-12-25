package storage

import (
	"os"
	"testing"
)

func TestStore(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("data", 0700); err != nil {
		t.Fatal(err)
	}
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Preferences(1, "off"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Preferences(1, "zh"); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordUpload(1); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	u, err := db.Preferences(1, "")
	if err != nil || u.Total != 1 || u.Preview || u.Language != "zh" {
		t.Fatal(u, err)
	}
}
