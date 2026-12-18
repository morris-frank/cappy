//go:build darwin && cgo

package appkit

/*
#include <stdint.h>
*/
import "C"

import (
	"encoding/json"
	"log/slog"
	"runtime/cgo"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// goDropped hands a file dropped on the icon (drop.m) or the popover
// (popover.m) to the bar's Drop, on a goroutine of its own so the drop
// returns at once; a bar taking no drop ignores it. Each step Drop reports
// is the page's to say (cappy.dropped), wherever the file was dropped, and
// the page says nothing before Go has accepted the file.
//
//export goDropped
func goDropped(h C.uintptr_t, path *C.char) {
	b := cgo.Handle(h).Value().(*bar)
	p := C.GoString(path)
	b.mu.Lock()
	drop := b.last.Drop
	b.mu.Unlock()
	if drop != nil {
		go drop(b.ctx, p, func(d menubar.Dropped) {
			js, err := json.Marshal(d)
			if err != nil {
				slog.WarnContext(b.ctx, "menubar: a drop's step does not marshal", "err", err)
				return
			}
			eval("cappy.dropped("+string(js)+")", false)
		})
	}
}
