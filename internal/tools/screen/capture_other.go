//go:build !darwin && !windows && !linux

package screen

// This file covers the platforms the pack does not automate: every capture
// answers with a clear tool error instead of running anything.

import (
	"context"
	"errors"
	"time"
)

func platformCapture(context.Context, time.Duration) ([]byte, error) {
	return nil, errors.New("снимки экрана недоступны на этой платформе")
}
