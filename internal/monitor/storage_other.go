//go:build !linux

package monitor

func rootStorage() (int64, int64) { return 0, 0 }
