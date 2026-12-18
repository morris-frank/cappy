package main

import "runtime"

// AppKit draws Cappy.app's menu bar item from the main thread alone, and the
// main goroutine stays on it only if locked before main runs: cappy's one init
// side effect, and `watch` hands the thread to [NSApp run] (menubar.go).
func init() { runtime.LockOSThread() }
