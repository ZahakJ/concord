//go:build !e2ehooks

package app

func e2eHoldSync() bool { return false }

func e2eMinReader() int { return 0 }
