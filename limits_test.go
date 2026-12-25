package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestSharedFloodWait(t *testing.T) {
	var l telegramLimits
	if !l.backoff(channelPosts, tgerr.New(420, "FLOOD_WAIT_3")) {
		t.Fatal("missed flood")
	}
	deadline := l.until
	if time.Until(deadline) < 3*time.Second {
		t.Fatal("short wait")
	}
	l.backoff(fileParts, tgerr.New(420, "FLOOD_PREMIUM_WAIT_1"))
	if l.until != deadline {
		t.Fatal("shortened cooldown")
	}
	for _, rpc := range []bin.Encoder{&tg.UploadGetFileRequest{}, &tg.MessagesEditMessageRequest{}, &tg.MessagesSetBotCallbackAnswerRequest{}, &tg.UploadSaveBigFilePartRequest{}} {
		dc := l.wrap(telegram.InvokeFunc(func(context.Context, bin.Encoder, bin.Decoder) error { t.Fatal("called during flood wait"); return nil }))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		err := dc.Invoke(ctx, rpc, nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
}

func TestSlowModeAndPacing(t *testing.T) {
	var l telegramLimits
	peer := &tg.InputPeerChannel{ChannelID: 1}
	if !l.backoff(channelPosts, tgerr.New(420, "SLOWMODE_WAIT_5")) {
		t.Fatal("missed slow mode")
	}
	if time.Until(l.next[channelPosts]) < 5*time.Second || !l.until.IsZero() {
		t.Fatal("wrong cooldown scope")
	}
	if groupFor(&tg.MessagesSendMediaRequest{Peer: peer}) != channelPosts || groupFor(&tg.MessagesForwardMessagesRequest{ToPeer: peer}) != channelPosts {
		t.Fatal("channel pacing missing")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := l.acquire(ctx, privateMessages); err != nil {
		t.Fatal(err)
	}
	if err := l.acquire(ctx, privateMessages); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unpaced messages")
	}
}

func TestRetrySameRPC(t *testing.T) {
	var l telegramLimits
	req := &tg.UploadSaveFilePartRequest{FileID: 42}
	tries := 0
	rpc := l.wrap(telegram.InvokeFunc(func(_ context.Context, in bin.Encoder, _ bin.Decoder) error {
		tries++
		if in != req {
			t.Fatal("changed request")
		}
		if tries == 1 {
			return tgerr.New(420, "FLOOD_WAIT_1")
		}
		return tgerr.New(400, "FILE_PART_INVALID")
	}))
	start := time.Now()
	err := rpc.Invoke(t.Context(), req, nil)
	if tries != 2 || time.Since(start) < 2*time.Second || !tgerr.Is(err, "FILE_PART_INVALID") {
		t.Fatal(tries, err)
	}
}
