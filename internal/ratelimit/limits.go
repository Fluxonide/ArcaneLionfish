package ratelimit

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type rpcGroup int

const (
	otherRPC rpcGroup = iota
	channelPosts
	privateMessages
	callbacks
	fileParts
	groupCount
)

// Local pacing targets. Server-provided waits always take precedence.
var spacing = [groupCount]time.Duration{
	channelPosts:    3 * time.Second,
	privateMessages: 1100 * time.Millisecond,
	callbacks:       150 * time.Millisecond,
	fileParts:       50 * time.Millisecond,
}

func groupFor(in bin.Encoder) rpcGroup {
	var peer tg.InputPeerClass
	switch v := in.(type) {
	case *tg.MessagesSendMediaRequest:
		peer = v.Peer
	case *tg.MessagesSendMessageRequest:
		peer = v.Peer
	case *tg.MessagesForwardMessagesRequest:
		peer = v.ToPeer
	case *tg.MessagesEditMessageRequest:
		peer = v.Peer
	case *tg.ChannelsDeleteMessagesRequest:
		return channelPosts
	case *tg.MessagesSetBotCallbackAnswerRequest:
		return callbacks
	case *tg.UploadGetFileRequest, *tg.UploadSaveFilePartRequest, *tg.UploadSaveBigFilePartRequest:
		return fileParts
	default:
		return otherRPC
	}
	if _, ok := peer.(*tg.InputPeerChannel); ok {
		return channelPosts
	}
	return privateMessages
}

// The primary client and download DC connections share one cooldown.
type Limiter struct {
	mu    sync.Mutex
	until time.Time
	next  [groupCount]time.Time
}

func (l *Limiter) acquire(ctx context.Context, g rpcGroup) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		ready := l.next[g]
		if l.until.After(ready) {
			ready = l.until
		}
		if !ready.After(now) {
			l.next[g] = now.Add(spacing[g])
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
		// Recheck on wake: another in-flight RPC may extend the cooldown.
		if err := pause(ctx, ready.Sub(now)); err != nil {
			return err
		}
	}
}

func (l *Limiter) backoff(g rpcGroup, err error) bool {
	wait, global := tgerr.AsFloodWait(err)
	if !global {
		slow, ok := tgerr.AsType(err, "SLOWMODE_WAIT")
		if !ok {
			return false
		}
		wait = time.Duration(slow.Argument) * time.Second
	}
	wait += time.Second
	deadline := time.Now().Add(wait)
	l.mu.Lock()
	target := &l.next[g]
	if global {
		target = &l.until
	}
	if deadline.After(*target) {
		*target = deadline
	}
	l.mu.Unlock()
	scope := "all requests"
	if !global {
		scope = [groupCount]string{"other requests", "channel posts", "private messages", "callbacks", "file transfers"}[g]
	}
	log.Printf("WARN  Telegram rate limit · pausing %s for %s", scope, wait)
	return true
}

func (l *Limiter) Wrap(next tg.Invoker) telegram.InvokeFunc {
	return func(ctx context.Context, in bin.Encoder, out bin.Decoder) error {
		g := groupFor(in)
		for {
			if err := l.acquire(ctx, g); err != nil {
				return err
			}
			err := next.Invoke(ctx, in, out)
			if err == nil || !l.backoff(g, err) {
				return err
			}
			// Reuse the original RPC and random ID on an explicit wait response.
		}
	}
}
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
