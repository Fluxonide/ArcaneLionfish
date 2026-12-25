package config

import (
	"os"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Chdir(t.TempDir())
	for k, v := range map[string]string{"API_ID": "1", "API_HASH": "example", "BOT_TOKEN": "test", "ADMIN_ID": "42", "ALLOWED_USERS": "11, 12", "LOG_CHANNEL_ID": "-10012345", "PORT": "9999"} {
		t.Setenv(k, v)
	}
	if err := os.WriteFile(".env", []byte("PORT=8888\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil || cfg.ChannelID != 12345 || cfg.Admin != 42 || !cfg.Allowed[11] || !cfg.Allowed[12] || cfg.Port != "9999" {
		t.Fatal("configuration mismatch", err)
	}
	t.Setenv("ALLOWED_USERS", "")
	cfg, err = Load()
	if err != nil || len(cfg.Allowed) != 0 {
		t.Fatal("expected admin-only access")
	}
	t.Setenv("ADMIN_ID", "invalid")
	if _, err = Load(); err == nil {
		t.Fatal("accepted invalid admin")
	}
}
