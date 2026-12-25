package bot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/tgerr"
)

func failureReason(err error) string {
	if rpc, ok := tgerr.As(err); ok {
		return "Telegram " + rpc.Type
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "Timeout"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "DNS lookup failed"
	}
	var request *url.Error
	if errors.As(err, &request) {
		return "Connection failed"
	}
	switch reason := err.Error(); reason {
	case "invalid input", "invalid URL", "empty download", "file exceeds limit", "non-public destination":
		return reason
	}
	var status int
	if _, e := fmt.Sscanf(err.Error(), "HTTP %d", &status); e == nil {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("Transfer error (%T)", err)
}

func (p *progress) recordFailure(location, raw string, err error) {
	reason := failureReason(err)
	// Keep signed URLs in the requesting user's private chat.
	log.Printf("WARN  %s failed · %s", location, reason)
	fmt.Fprintf(&p.failures, "\n\n%s · %s", location, reason)
	if raw != "" {
		p.failures.WriteString("\n" + raw)
	}
}

func (p *progress) sendFailureReport(details string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(p.ctx), time.Minute)
	defer cancel()
	file := message.FromBytes("failed-items.txt", []byte(strings.TrimSpace(details)))
	if _, err := p.b.send.To(p.r.peer).Upload(file).File(ctx); err != nil {
		log.Printf("WARN  Failure report upload failed · %s", failureReason(err))
		_, _ = p.b.send.To(p.r.peer).Text(ctx, p.r.tr("Failure report upload failed.", "失败报告上传失败。"))
	}
}
