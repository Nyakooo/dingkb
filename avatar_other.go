//go:build !linux && !darwin

package main

func platformAvatarURLs(dataDir string) map[string]string { return nil }
func platformAvatarURLAllowed(raw string) bool            { return false }
