//go:build linux || darwin

package main

import "context"

func loadedCards(ctx context.Context, items []item) map[string]cardResult {
	return map[string]cardResult{}
}
