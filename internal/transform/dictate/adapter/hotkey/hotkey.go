//go:build darwin && cgo

// Package hotkey is the desk's global key combinations, each registered with
// Carbon through cgo, and nothing else.
//
// # Why Carbon, and why cgo
//
// Golden rule 7 asks that a native dependency be justified rather than
// assumed. A key press that reaches cappy while another application has the
// keyboard is not something a process can observe from inside Go: macOS hands
// it out through exactly two facilities, RegisterEventHotKey and a CGEvent
// tap. The tap sees every keystroke on the machine and needs Input Monitoring
// to do it; RegisterEventHotKey sees one combination, needs no permission
// prompt for a background process, and is what a hotkey is. So the narrower
// one is the one bound here — a desk key is not a reason to be able to
// read a password somebody types into another window.
//
// # What this package deliberately is not
//
// It offers no operation. It carries no catalogue row, spends no credential,
// and decides nothing about what a press means: it reports that the key went
// down, and the composition root is what turns that into the menu entry it
// is bound to. A listener that knew what its entry did would be a
// second place the operation lives.
//
// # What that costs everywhere else
//
// This file is darwin-only and cgo-only, so `GOOS=linux go build ./...` never
// compiles it — see unsupported.go, which is what the rest of the world links
// and which fails with a sentence rather than a link error. CI runs on Linux,
// which means **nothing in CI ever type-checks this file**. The release workflow's darwin leg asks
// the built asset for the framework instead, because a cross-compiled build
// links the stub and reports "no hotkey on this desk" rather than failing.
//
// It is denied to cappy-corpus for free by the existing internal/transform/dictate
// deny: no rule had to be written for it.
package hotkey

/*
#cgo LDFLAGS: -framework Carbon -framework CoreFoundation
#include <Carbon/Carbon.h>

extern void goHotkeyPressed(UInt32 id);

static EventHandlerRef gHandler;

// Carbon owns and schedules this callback. It does one thing -- tell Go which
// key went down -- because everything else it could do is time the event
// thread is not dispatching events.
static OSStatus cPressed(EventHandlerCallRef ref, EventRef ev, void *ud) {
	EventHotKeyID id;
	if (GetEventParameter(ev, kEventParamDirectObject, typeEventHotKeyID, NULL, sizeof(id), NULL, &id) == noErr) goHotkeyPressed(id.id);
	return noErr;
}

static OSStatus cInstall(void) {
	if (gHandler) return noErr;
	EventTypeSpec spec;
	spec.eventClass = kEventClassKeyboard;
	spec.eventKind = kEventHotKeyPressed;
	return InstallEventHandler(GetEventDispatcherTarget(), NewEventHandlerUPP(cPressed), 1, &spec, NULL, &gHandler);
}

// The key and modifiers are the chord Open was handed; which chord that is
// is the composition root's, read from the one stored binding.
static OSStatus cRegister(UInt32 key, UInt32 mods, UInt32 n, EventHotKeyRef *ref) {
	EventHotKeyID id;
	id.signature = 'mrio';
	id.id = n;
	return RegisterEventHotKey(key, mods, id, GetEventDispatcherTarget(), 0, ref);
}

static void cUnregister(EventHotKeyRef ref) { if (ref) UnregisterEventHotKey(ref); }

static void cRemoveHandler(void) { if (gHandler) { RemoveEventHandler(gHandler); gHandler = NULL; } }

static void cStopRunLoop(CFRunLoopRef rl) { if (rl) CFRunLoopStop(rl); }
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// ErrNoHotkey is returned by Open when macOS refused the registration, which
// in practice means another application already holds the combination. It is
// not a failure of this package and callers should say so: the daemon serves
// on without it.
var ErrNoHotkey = errors.New("hotkey: macOS refused the hotkey; something else holds the chord")

// ErrAlreadyOpen refuses a second listener for one chord. Carbon registers a
// combination against the process, so two would be one registration with two
// owners and whichever closed first would take the other's key away.
var ErrAlreadyOpen = errors.New("hotkey: that chord is already registered in this process")

// The listeners are package-level because the C callback is: Carbon takes a
// plain function pointer, and cgo will not export a method. One handler and
// one run loop serve every listener; the last Close takes both down.
var (
	mu        sync.Mutex
	listeners = map[C.UInt32]*Listener{}
	nextID    C.UInt32
	runLoop   C.CFRunLoopRef
	running   bool
)

//export goHotkeyPressed
func goHotkeyPressed(id C.UInt32) {
	mu.Lock()
	defer mu.Unlock()
	l := listeners[id]
	if l == nil {
		return
	}
	// Non-blocking: a press that arrives while the previous one is still
	// being answered is dropped rather than queued. A queued one would press
	// its entry again after the operator has stopped asking for it.
	select {
	case l.presses <- struct{}{}:
	default:
	}
}

// Listener holds one chord's registration.
type Listener struct {
	chord   domain.Chord
	id      C.UInt32
	ref     C.EventHotKeyRef
	presses chan struct{}
	closed  sync.Once
}

// Open registers chord. It returns ErrNoHotkey when macOS refused it.
func Open(chord domain.Chord) (*Listener, error) {
	code, ok := keyCode(chord)
	if !ok {
		return nil, fmt.Errorf("hotkey: %s names a key with no key code", chord)
	}
	var mods C.UInt32
	for _, m := range []struct {
		mod  domain.Modifiers
		mask C.UInt32
	}{{domain.Control, C.controlKey}, {domain.Option, C.optionKey}, {domain.Shift, C.shiftKey}, {domain.Command, C.cmdKey}} {
		if chord.Mods&m.mod != 0 {
			mods |= m.mask
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range listeners {
		if l.chord == chord {
			return nil, ErrAlreadyOpen
		}
	}
	if status := C.cInstall(); status != 0 {
		return nil, fmt.Errorf("%w (OSStatus %d)", ErrNoHotkey, int(status))
	}
	nextID++
	l := &Listener{chord: chord, id: nextID, presses: make(chan struct{}, 1)}
	if status := C.cRegister(C.UInt32(code), mods, l.id, &l.ref); status != 0 {
		if len(listeners) == 0 {
			C.cRemoveHandler()
		}
		return nil, fmt.Errorf("%w (OSStatus %d)", ErrNoHotkey, int(status))
	}
	listeners[l.id] = l
	return l, nil
}

// Presses reports each time the chord went down.
func (l *Listener) Presses() <-chan struct{} { return l.presses }

// Run dispatches Carbon events until the last Close; a listener opened while
// another runs the loop returns at once. It locks the OS thread because a
// CFRunLoop belongs to the thread that started it, and Close stops that one.
func (l *Listener) Run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	mu.Lock()
	if running || listeners[l.id] == nil {
		mu.Unlock()
		return
	}
	running, runLoop = true, C.CFRunLoopGetCurrent()
	mu.Unlock()
	C.CFRunLoopRun()
}

// Close unregisters the chord, and with the last one the handler and the run
// loop.
func (l *Listener) Close() error {
	l.closed.Do(func() {
		mu.Lock()
		defer mu.Unlock()
		C.cUnregister(l.ref)
		delete(listeners, l.id)
		if len(listeners) == 0 {
			C.cRemoveHandler()
			if running {
				C.cStopRunLoop(runLoop)
				running, runLoop = false, 0
			}
		}
	})
	return nil
}
