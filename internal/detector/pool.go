package detector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yemrealtanay/llm-hasher/internal/requestid"
)

// Pool assigns a whole detection request to the next available model.
// Only endpoint indices live on the channel. Waiting callers own their
// request bodies and can leave immediately when their context is canceled.
type Pool struct {
	urls []string
	free chan int
	wait time.Duration
}

// NewPool constructs a shared pool for both /detect and /detect/batch.
func NewPool(urls []string, wait time.Duration) (*Pool, error) {
	if len(urls) == 0 || wait < 0 {
		return nil, errors.New("invalid detector pool configuration")
	}
	slots := len(urls)
	if slots == 1 {
		// Keep the original single-service concurrency during rollout.
		slots = 4
	}
	p := &Pool{wait: wait, free: make(chan int, slots)}
	seen := map[string]bool{}
	for i, raw := range urls {
		base := strings.TrimRight(strings.TrimSpace(raw), "/")
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(base, "#{}") {
			return nil, fmt.Errorf("invalid detector URL at position %d", i+1)
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return nil, fmt.Errorf("invalid detector port at position %d", i+1)
			}
		}
		u.Host = strings.ToLower(u.Host)
		if seen[u.String()] {
			return nil, fmt.Errorf("duplicate detector URL at position %d", i+1)
		}
		seen[u.String()] = true
		p.urls = append(p.urls, base)
	}
	for i := 0; i < slots; i++ {
		p.free <- i % len(urls)
	}
	return p, nil
}

func (p *Pool) acquire(ctx context.Context, wait time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	select {
	case index := <-p.free:
		return index, nil
	default:
	}
	if wait <= 0 {
		return 0, ErrQueueFull
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-timer.C:
		return 0, ErrQueueFull
	case index := <-p.free:
		return index, nil
	}
}

// Retry only refusals that happened before inference. In particular a
// timeout, invalid output, or lost response must not start a second job.
func refused(err error) bool {
	var op *net.OpError
	return errors.Is(err, ErrBusy) || (errors.As(err, &op) && op.Op == "dial" && !op.Timeout())
}

// An invalid document says nothing about the health of the endpoint.
func shouldPause(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, errGLiNERBatchUnsupported) {
		return false
	}
	var status responseError
	if errors.As(err, &status) {
		switch int(status) {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			return false
		}
	}
	return true
}

// Release even on panic. Give unhealthy endpoints a brief cooldown without
// retaining the request or its context in the timer.
func (p *Pool) run(ctx context.Context, index int, send func(int, string) error) (err error) {
	if err := ctx.Err(); err != nil {
		p.free <- index
		return err
	}
	defer func() {
		if len(p.urls) > 1 && shouldPause(err) {
			delay := max(5*time.Second, p.wait+time.Second)
			slog.WarnContext(ctx, "detector_cooldown", "request_id", requestid.FromContext(ctx),
				"detector", index+1, "duration_ms", delay.Milliseconds())
			time.AfterFunc(delay, func() { p.free <- index })
			return
		}
		p.free <- index
	}()
	return send(index, p.urls[index])
}

func (p *Pool) detect(ctx context.Context, send func(int, string) error) error {
	wait := p.wait
	for attempt := 1; ; attempt++ {
		start := time.Now()
		index, err := p.acquire(ctx, wait)
		elapsed := time.Since(start)
		wait -= elapsed
		if err != nil {
			if errors.Is(err, ErrQueueFull) {
				slog.WarnContext(ctx, "tokenize_rejected", "code", "service_busy", "reason", "queue_timeout", "request_id", requestid.FromContext(ctx),
					"queue_wait_ms", (p.wait - wait).Milliseconds())
			}
			return err
		}
		slog.InfoContext(ctx, "detector_dispatch", "request_id", requestid.FromContext(ctx),
			"detector", index+1, "attempt", attempt, "queue_wait_ms", elapsed.Milliseconds())
		err = p.run(ctx, index, send)
		if attempt >= 2 || len(p.urls) == 1 || ctx.Err() != nil || !refused(err) {
			return err
		}
	}
}

// A partial outage should leave the hasher ready. Probe all targets
// concurrently, independently of the inference queue.
func (p *Pool) ping(ctx context.Context, client *http.Client) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan bool, len(p.urls))
	for _, base := range p.urls {
		go func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/readyz", nil)
			if err != nil {
				results <- false
				return
			}
			c := *client
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			resp, err := c.Do(req)
			if err != nil {
				results <- false
				return
			}
			resp.Body.Close()
			results <- resp.StatusCode == http.StatusOK
		}()
	}
	for range p.urls {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ok := <-results:
			if ok {
				return nil
			}
		}
	}
	return errors.New("no ready detector")
}
