package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestForEachConcurrentBounded(t *testing.T) {
	var active, peak, calls atomic.Int64
	err := forEachConcurrent(context.Background(), 50, 3, func(ctx context.Context, i int) error {
		now := active.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(2 * time.Millisecond)
		active.Add(-1)
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 50 {
		t.Fatalf("执行次数 %d", calls.Load())
	}
	if peak.Load() > 3 {
		t.Fatalf("并发超过上限: %d", peak.Load())
	}
}

func TestForEachConcurrentCancelsOnError(t *testing.T) {
	want := errors.New("失败")
	var calls atomic.Int64
	err := forEachConcurrent(context.Background(), 100, 2, func(ctx context.Context, i int) error {
		calls.Add(1)
		if i == 0 {
			return want
		}
		time.Sleep(5 * time.Millisecond)
		return nil
	})
	if !errors.Is(err, want) {
		t.Fatalf("错误未返回: %v", err)
	}
	if calls.Load() > 5 {
		t.Fatalf("取消过慢，仍执行了 %d 次", calls.Load())
	}
}

func TestForEachConcurrentParentCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := forEachConcurrent(ctx, 10, 2, func(context.Context, int) error {
		t.Fatal("取消后不应执行")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("未返回取消错误: %v", err)
	}
}
