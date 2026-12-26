package bot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"arcanelionfish/internal/config"
	"arcanelionfish/internal/queue"
	"arcanelionfish/internal/ratelimit"
	"arcanelionfish/internal/storage"
	"arcanelionfish/internal/transfer"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tg"
)

type bot struct {
	limits  ratelimit.Limiter
	current atomic.Pointer[progress]
	files   transfer.Service
	client  *telegram.Client
	api     *tg.Client
	send    *message.Sender
	channel *tg.InputPeerChannel
	admin   int64
	allowed map[int64]bool
	db      *storage.Store
	queue   *queue.Queue
}

// Run starts the Telegram bot and its transfer worker.
func Run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	b := &bot{admin: cfg.Admin, allowed: cfg.Allowed, queue: queue.New()}
	token, channelID := cfg.Token, cfg.ChannelID
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := os.MkdirAll("data", 0700); err != nil {
		return err
	}
	db, err := storage.Open()
	if err != nil {
		return err
	}
	defer db.Close()
	b.db = db
	dispatch := tg.NewUpdateDispatcher()

	b.client = telegram.NewClient(cfg.APIID, cfg.Hash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: "data/go-session.json"},
		UpdateHandler:  dispatch, Middlewares: []telegram.Middleware{telegram.MiddlewareFunc(b.limits.Wrap)},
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
	dispatch.OnBotCallbackQuery(func(c context.Context, e tg.Entities, q *tg.UpdateBotCallbackQuery) error {
		select {
		case <-ready:
			return b.callback(c, e, q)
		default:
			return nil
		}
	})
	if port := cfg.Port; port != "" {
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
				log.Printf("ERROR Health server · %v", err)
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
		b.files = transfer.Service{Client: b.client, Limits: &b.limits, API: b.api, Send: b.send, Channel: b.channel, ReplyDelay: 3 * time.Second}
		b.registerCommands(c)
		close(ready)
		log.Print("INFO  Bot ready · Telegram connected")
		if cfg.Port != "" {
			log.Printf("INFO  Health check · /health · port %s", cfg.Port)
		}
		return b.queue.Run(c)
	})
}
