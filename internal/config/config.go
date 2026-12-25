// Package config reads the bot's environment and local .env defaults.
package config

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	APIID             int
	Hash, Token, Port string
	Admin, ChannelID  int64
	Allowed           map[int64]bool
}

func number(key, s string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return n, nil
}

func Load() (Config, error) {
	var cfg Config
	// Go reads runtime settings before main. Only apply defaults from .env here.
	_, memSet := os.LookupEnv("GOMEMLIMIT")
	_, cpuSet := os.LookupEnv("GOMAXPROCS")
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return cfg, errors.New("cannot read .env, check file permissions and syntax")
	}
	if v := os.Getenv("GOMEMLIMIT"); !memSet && v != "" {
		mib, ok := strings.CutSuffix(v, "MiB")
		n, err := number("GOMEMLIMIT", mib)
		if !ok || err != nil || n > 1<<43-1 {
			return cfg, errors.New("invalid GOMEMLIMIT in .env, use a positive size in MiB")
		}
		debug.SetMemoryLimit(n << 20)
	}
	if v := os.Getenv("GOMAXPROCS"); !cpuSet && v != "" {
		n, err := number("GOMAXPROCS", v)
		if err != nil {
			return cfg, err
		}
		runtime.GOMAXPROCS(int(n))
	}
	id, err := number("API_ID", os.Getenv("API_ID"))
	if err != nil {
		return cfg, err
	}
	cfg.APIID = int(id)
	cfg.Hash, cfg.Token, cfg.Port = os.Getenv("API_HASH"), os.Getenv("BOT_TOKEN"), os.Getenv("PORT")
	if cfg.Hash == "" || cfg.Token == "" {
		return cfg, errors.New("API_HASH and BOT_TOKEN required")
	}
	cfg.Admin, err = number("ADMIN_ID", os.Getenv("ADMIN_ID"))
	if err != nil {
		return cfg, err
	}
	cfg.ChannelID, err = number("LOG_CHANNEL_ID", strings.TrimPrefix(os.Getenv("LOG_CHANNEL_ID"), "-100"))
	if err != nil {
		return cfg, err
	}
	cfg.Allowed = make(map[int64]bool)
	for _, s := range strings.Split(os.Getenv("ALLOWED_USERS"), ",") {
		if strings.TrimSpace(s) == "" {
			continue
		}
		user, err := number("ALLOWED_USERS", s)
		if err != nil {
			return cfg, err
		}
		cfg.Allowed[user] = true
	}
	return cfg, nil
}
