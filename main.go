package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/joho/godotenv"
	_ "github.com/mattn/go-sqlite3"
)

type bot struct {
	replyDelay time.Duration
	client  *telegram.Client
	api     *tg.Client
	send    *message.Sender
	channel *tg.InputPeerChannel
	admin   int64
	allowed map[int64]bool
	db      *sql.DB
	queue   jobQueue
}

func flood(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
		for {
			err := next.Invoke(ctx, in, out)
			if d, ok := tgerr.AsFloodWait(err); ok {
				select {
				case <-time.After(d + time.Second):
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return err
		}
	}
}

func number(key, s string) int64 {
	n, e := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if e != nil || n <= 0 {
		log.Fatalf("Invalid %s", key)
	}
	return n
}

func main() {
	// Go reads runtime settings before main. Apply local .env defaults here.
	_, memSet := os.LookupEnv("GOMEMLIMIT")
	_, cpuSet := os.LookupEnv("GOMAXPROCS")
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		log.Fatal("Cannot read .env. Check file permissions and syntax.")
	}
	if v := os.Getenv("GOMEMLIMIT"); !memSet && v != "" {
		mib, ok := strings.CutSuffix(v, "MiB")
		if !ok {
			log.Fatal("Use MiB for GOMEMLIMIT in .env")
		}
		n := number("GOMEMLIMIT", mib)
		if n > 1<<43-1 {
			log.Fatal("GOMEMLIMIT too large")
		}
		debug.SetMemoryLimit(n << 20)
	}
	if v := os.Getenv("GOMAXPROCS"); !cpuSet && v != "" {
		runtime.GOMAXPROCS(int(number("GOMAXPROCS", v)))
	}
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	id := number("API_ID", os.Getenv("API_ID"))
	hash, token := os.Getenv("API_HASH"), os.Getenv("BOT_TOKEN")
	if hash == "" || token == "" {
		return errors.New("API_HASH and BOT_TOKEN required")
	}
	b := &bot{replyDelay: 3 * time.Second, admin: number("ADMIN_ID", os.Getenv("ADMIN_ID")), allowed: map[int64]bool{}}
	for _, s := range strings.Split(os.Getenv("ALLOWED_USERS"), ",") {
		if strings.TrimSpace(s) != "" {
			b.allowed[number("ALLOWED_USERS", s)] = true
		}
	}
	channelID := number("LOG_CHANNEL_ID", strings.TrimPrefix(os.Getenv("LOG_CHANNEL_ID"), "-100"))
	if err := os.MkdirAll("data", 0700); err != nil {
		return err
	}
	db, err := openStore()
	if err != nil {
		return err
	}
	defer db.Close()
	b.db = db
	dispatch := tg.NewUpdateDispatcher()
	b.queue.init()
	b.client = telegram.NewClient(int(id), hash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: "data/go-session.json"},
		UpdateHandler:  dispatch, Middlewares: []telegram.Middleware{telegram.MiddlewareFunc(flood)},
	})
	b.api = b.client.API()
	b.send = message.NewSender(b.api)
	ready := make(chan struct{})
	dispatch.OnNewMessage(func(c context.Context, e tg.Entities, u *tg.UpdateNewMessage) error {
		select {
		case <-ready:
			return b.handle(c, e, u)
		default:
			return nil
		}
	})
	if port := os.Getenv("PORT"); port != "" {
		srv := &http.Server{Addr: ":" + port, ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" && r.URL.Path != "/health" {
				http.NotFound(w, r)
				return
			}
			select {
			case <-ready:
				fmt.Fprintln(w, "ok")
			default:
				http.Error(w, "starting", 503)
			}
		})}
		defer srv.Close()
		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Print(err)
				stop()
			}
		}()
	}
	return b.client.Run(ctx, func(c context.Context) error {
		status, err := b.client.Auth().Status(c)
		if err != nil {
			return err
		}
		if !status.Authorized {
			if _, err = b.client.Auth().Bot(c, token); err != nil {
				return err
			}
		} else if !status.User.Bot || !strings.HasPrefix(token, fmt.Sprint(status.User.ID)+":") {
			return errors.New("stored session belongs to another account")
		}
		result, err := b.client.API().ChannelsGetChannels(c, []tg.InputChannelClass{&tg.InputChannel{ChannelID: channelID}})
		if err != nil {
			return fmt.Errorf("resolve LOG_CHANNEL_ID: %w", err)
		}
		for _, chat := range result.GetChats() {
			if ch, ok := chat.(*tg.Channel); ok && ch.ID == channelID {
				b.channel = &tg.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}
			}
		}
		if b.channel == nil {
			return errors.New("channel unavailable")
		}
		close(ready)
		log.Print("Bot ready")
		return b.queue.work(c)
	})
}

func openStore() (*sql.DB, error) {
	db, err := sql.Open("sqlite3", "data/bot.sqlite")
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(1)

	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS users(id INTEGER PRIMARY KEY, total INTEGER DEFAULT 0, preview INTEGER DEFAULT 1, lang TEXT DEFAULT 'en')"); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
