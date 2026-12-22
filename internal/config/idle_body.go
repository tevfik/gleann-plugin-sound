package config

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// downloadIdleTimeout ends a download whose server sends nothing for this
// long: no connection, no answer, or a transfer that stopped. A download has no
// overall limit, since a large model on a slow line may take hours.
var downloadIdleTimeout = 60 * time.Second

// idleBody reads a response and gives up when no data arrives for
// downloadIdleTimeout or its context ends.
type idleBody struct {
	resp   *http.Response
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
}

// getIdle is a GET whose connection, headers and body are all watched by
// downloadIdleTimeout. The caller closes the result.
func getIdle(ctx context.Context, url string) (*idleBody, error) {
	idle := downloadIdleTimeout
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(idle, func() {
		cancel(fmt.Errorf("the server sent nothing for %s", idle))
	})
	b := &idleBody{ctx: ctx, cancel: cancel, timer: timer}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err == nil {
		b.resp, err = http.DefaultClient.Do(req)
	}
	if err != nil {
		err = b.cause(err)
		timer.Stop()
		cancel(nil)
		return nil, err
	}
	timer.Reset(idle)
	return b, nil
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.resp.Body.Read(p)
	if n > 0 {
		b.timer.Reset(downloadIdleTimeout)
	}
	return n, b.cause(err)
}

// cause replaces the "context canceled" of a stopped transfer by its reason.
func (b *idleBody) cause(err error) error {
	if err != nil && b.ctx.Err() != nil {
		return context.Cause(b.ctx)
	}
	return err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.resp.Body.Close()
	b.cancel(nil)
	return err
}
