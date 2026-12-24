package core

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestWatchLongGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var old RoleLimits
		if err := json.Unmarshal([]byte(`{"contextSize":131072}`), &old); err != nil || old.FirstTokenSec != 300 || old.IdleSec != 180 || old.Retries != 3 || old.MaxRunSec != 0 {
			t.Fatal(old, err)
		}
		parent, cancel := old.AttemptContext(t.Context())
		defer cancel()
		ctx, stop := WatchStream(parent, &old, nil)
		defer stop()
		time.Sleep(299 * time.Second)
		StreamActivity(ctx, "thinking", 1)
		for i := 0; i < 42; i++ {
			time.Sleep(100 * time.Second)
			StreamFragment(ctx, StreamEvent{Kind: EventText, Text: "x"})
		}
		if ctx.Err() != nil {
			t.Fatal("healthy stream interrupted", context.Cause(ctx))
		}
		time.Sleep(179 * time.Second)
		StreamFragment(ctx, StreamEvent{Kind: EventToolCall, Arguments: "{}"})
		time.Sleep(179 * time.Second)
		if ctx.Err() != nil {
			t.Fatal("tool fragment ignored")
		}
		time.Sleep(2 * time.Second)
		if context.Cause(ctx) != ErrStreamIdle {
			t.Fatal(context.Cause(ctx))
		}
	})
}
func TestWatchSilentAndBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := WatchStream(t.Context(), nil, nil)
		defer stop()
		time.Sleep(290 * time.Second)
		StreamFragment(ctx, StreamEvent{Kind: EventText})
		time.Sleep(11 * time.Second)
		if context.Cause(ctx) != ErrFirstToken {
			t.Fatal(context.Cause(ctx))
		}
		short, done := WatchStream(t.Context(), nil, nil)
		defer done()
		StreamFragment(short, StreamEvent{Kind: EventText, Text: "x"})
		time.Sleep(181 * time.Second)
		if context.Cause(short) != ErrStreamIdle {
			t.Fatal(context.Cause(short))
		}
		limit := DefaultRoleLimits()
		limit.MaxRunSec = 10
		bounded, cancel := limit.AttemptContext(t.Context())
		defer cancel()
		time.Sleep(11 * time.Second)
		if context.Cause(bounded) != ErrRunTimeout {
			t.Fatal(context.Cause(bounded))
		}
	})
}
