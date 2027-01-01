package httpx

import (
	"context"
	"net/url"
	"time"
)

func contextWithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

func urlEscape(s string) string { return url.PathEscape(s) }
