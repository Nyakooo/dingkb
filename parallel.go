package main

import (
	"context"
	"runtime"
	"sync"
)

// maxSyncWorkers 限制同步阶段的并发数，避免同时占用过多连接与 CPU。
const maxSyncWorkers = 4

// maxCompressWorkers 限制批量压缩的并发数；单张大图编解码峰值内存较高，控制在 4 路以内避免内存飙升与系统卡顿。
const maxCompressWorkers = 4

func syncWorkers() int {
	n := runtime.GOMAXPROCS(0)
	if n > maxSyncWorkers {
		n = maxSyncWorkers
	}
	if n < 1 {
		n = 1
	}
	return n
}

// compressWorkers 返回批量压缩使用的 worker 数，按逻辑核心数并发压缩文件。
func compressWorkers() int {
	n := runtime.GOMAXPROCS(0)
	if n > maxCompressWorkers {
		n = maxCompressWorkers
	}
	if n < 1 {
		n = 1
	}
	return n
}

// forEachConcurrent 以固定数量的 worker 并发执行 fn(0..total-1)。
// fn 返回错误时会取消其余任务，并返回第一个错误；父上下文取消时返回其错误。
func forEachConcurrent(ctx context.Context, total, workers int, fn func(context.Context, int) error) error {
	if total <= 0 {
		return ctx.Err()
	}
	if workers < 1 {
		workers = 1
	}
	if workers > total {
		workers = total
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for i := 0; i < total; i++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ctx, idx); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				cancel()
			}
		}(i)
	}
	wg.Wait()
	mu.Lock()
	err := firstErr
	mu.Unlock()
	if err != nil {
		return err
	}
	return ctx.Err()
}
