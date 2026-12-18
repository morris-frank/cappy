//go:build darwin && cgo

// Package appkit draws Cappy.app's menu bar item: one NSStatusItem, through
// cgo and AppKit, under an accessory activation policy so the desk gains no
// Dock icon and no menu of its own, and on a left click an NSPopover holding
// one WKWebView, the page (page.go).
//
// # Why AppKit, and why cgo
//
// Golden rule 7 asks that a native dependency be justified rather than
// assumed. A menu bar item is NSStatusBar's and nothing else's, so the
// question is only who calls it. fyne.io/systray and getlantern/systray were
// rejected: each is third-party cgo over this same AppKit that takes the main
// thread its own way, through its own Run and callbacks, for the hundred lines
// written here. A Swift helper was rejected too: it is a second process, and
// the desk is one daemon, `cappy watch`.
//
// # Why a web view
//
// The popover's content is HTML drawn by WebKit, a system framework every
// macOS has, so linking it adds no dependency to ship and Cappy.app stays one
// binary with its page embedded (the operator's decision, 2026-12-05). Laying
// the popover out by hand in AppKit views was rejected: the NSMenu's own
// views (strip, meters, tiles, tables) were already that, and a page of cards,
// inline answers and a capture bar is what HTML does in a few hundred lines.
// The page holds no rules: it draws app.Page and posts an action id back, and
// Go runs app.Actions' press for it (popover.m's message handler).
//
// # The main thread
//
// AppKit draws from the process's main thread alone. cmd/cappy's darwin build
// locks the main goroutine to it before main runs, and Run must be called on
// that goroutine: it owns the thread in [NSApp run] until ctx ends, while the
// desk serves on other goroutines. Called anywhere else it refuses.
//
// # A press
//
// A press posts its action id and words from the page; Go runs the action on
// a goroutine of its own, so nothing a press does holds the main thread. A
// press that asks first asked inline on the page before it posted: there is
// no NSAlert. A global hotkey opens the popover on its capture mode. A file
// dropped on the icon is drop.m's, or on the popover popover.m's, either
// handed to the bar's Drop (drop.go); a drag over the icon springs the
// popover open on its drop zone.
//
// CI runs on Linux, so nothing there type-checks this file, as with the
// hotkey adapter; unsupported.go is what every other build links.
package appkit

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework WebKit
#import "views.h"

static NSStatusItem *gItem;

extern void cappyInstallDrop(NSStatusBarButton *button);
extern void cappyPopoverInstall(NSStatusBarButton *button, NSString *html);
extern void cappyPopoverEval(const char *js, int show);

static int cIsMain(void) { return [NSThread isMainThread]; }

// cEditMenu is a main menu nobody sees, an accessory app drawing none, whose
// Edit items carry the key equivalents: a text field finds ⌘X, ⌘C, ⌘V, ⌘A
// and ⌘Z only through the main menu, so without it the page's fields took no
// paste.
static NSMenu *cEditMenu(void) {
	NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit"];
	[edit addItemWithTitle:@"Undo" action:NSSelectorFromString(@"undo:") keyEquivalent:@"z"];
	[[edit addItemWithTitle:@"Redo" action:NSSelectorFromString(@"redo:") keyEquivalent:@"z"] setKeyEquivalentModifierMask:NSEventModifierFlagCommand | NSEventModifierFlagShift];
	[edit addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
	[edit addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
	[edit addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
	[edit addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
	NSMenu *main = [[NSMenu alloc] init];
	[[main addItemWithTitle:@"Edit" action:nil keyEquivalent:@""] setSubmenu:edit];
	return main;
}

// cRun returns once cStop's block has run on the main queue. html is the
// page, copied before the item exists.
static void cRun(uintptr_t handle, const char *html) {
	@autoreleasepool {
		NSString *page = [NSString stringWithUTF8String:html];
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		NSApp.mainMenu = cEditMenu();
		cappyHandle = handle;
		gItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
		cappyInstallDrop(gItem.button);
		cappyPopoverInstall(gItem.button, page);
		[NSApp run];
		[[NSStatusBar systemStatusBar] removeStatusItem:gItem];
		gItem = nil;
	}
}

// The mascot, drawn in colour and never as a template: gFrames are rows of
// palette letters, gLight and gDark each letter's colour on a light and on a
// dark bar, gSeq the idle loop's frames. gTimer steps the loop and redraws on
// every tick, in the common modes so it keeps time while the popover is open;
// a redraw reads the button's appearance, so the bar's switch from light to
// dark needs no notification. gMood is menubar.Mood: 0 blinking, 1 asking,
// holding frame gAsking, 2 away, frame 0 faint.
static NSArray<NSArray<NSString *> *> *gFrames;
static NSDictionary<NSString *, NSColor *> *gLight, *gDark;
static NSArray<NSNumber *> *gSeq;
static NSTimer *gTimer;
static NSUInteger gStep;
static int gMood, gAsking;

static NSColor *cHex(NSString *hex) {
	unsigned v = 0;
	[[NSScanner scannerWithString:[hex substringFromIndex:1]] scanHexInt:&v];
	return [NSColor colorWithSRGBRed:((v >> 16) & 0xFF) / 255.0 green:((v >> 8) & 0xFF) / 255.0 blue:(v & 0xFF) / 255.0 alpha:1];
}

// cPalette is "h#F0EEE1 m#E4E6E3 …" as each letter's colour.
static NSDictionary<NSString *, NSColor *> *cPalette(NSString *spec) {
	NSMutableDictionary *out = [NSMutableDictionary dictionary];
	for (NSString *pair in [spec componentsSeparatedByString:@" "]) {
		if (pair.length == 8) out[[pair substringToIndex:1]] = cHex([pair substringFromIndex:1]);
	}
	return out;
}

// cDrawMascot sets the button's image to the frame the mood and step say,
// each pixel two points: the mark's 16×8 is 32×16, inside the bar's 22.
static void cDrawMascot(void) {
	if (!gItem || gFrames.count == 0) return;
	NSUInteger f = 0;
	if (gMood == 1 && (NSUInteger)gAsking < gFrames.count) f = gAsking;
	if (gMood == 0 && gSeq.count) f = gSeq[gStep % gSeq.count].unsignedIntegerValue % gFrames.count;
	NSArray<NSString *> *rows = gFrames[f];
	NSAppearanceName bar = [gItem.button.effectiveAppearance bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]];
	NSDictionary<NSString *, NSColor *> *tones = [bar isEqualToString:NSAppearanceNameDarkAqua] ? gDark : gLight;
	CGFloat px = 2, w = rows.firstObject.length * px, h = rows.count * px, alpha = gMood == 2 ? 0.4 : 1;
	NSImage *img = [NSImage imageWithSize:NSMakeSize(w, h) flipped:YES drawingHandler:^BOOL(NSRect dst) {
		for (NSUInteger r = 0; r < rows.count; r++) {
			for (NSUInteger c = 0; c < rows[r].length; c++) {
				NSColor *ink = tones[[rows[r] substringWithRange:NSMakeRange(c, 1)]];
				if (!ink) continue;
				[[ink colorWithAlphaComponent:alpha] setFill];
				NSRectFill(NSMakeRect(c * px, r * px, px, px));
			}
		}
		return YES;
	}];
	gItem.button.image = img;
}

// cMascot copies its strings before it returns: frames are rows joined by
// "\n" and frames by "\n\n", seq the idle's frame indices joined by ",".
static void cMascot(const char *frames, const char *light, const char *dark, const char *seq, int fps, int asking, int mood) {
	NSString *fs = [NSString stringWithUTF8String:frames], *ls = [NSString stringWithUTF8String:light];
	NSString *ds = [NSString stringWithUTF8String:dark], *ss = [NSString stringWithUTF8String:seq];
	dispatch_async(dispatch_get_main_queue(), ^{
		NSMutableArray *parsed = [NSMutableArray array];
		for (NSString *frame in [fs componentsSeparatedByString:@"\n\n"]) {
			if (frame.length) [parsed addObject:[frame componentsSeparatedByString:@"\n"]];
		}
		NSMutableArray *steps = [NSMutableArray array];
		for (NSString *n in [ss componentsSeparatedByString:@","]) {
			if (n.length) [steps addObject:@(n.integerValue)];
		}
		gFrames = parsed, gLight = cPalette(ls), gDark = cPalette(ds), gSeq = steps, gAsking = asking, gMood = mood;
		if (!gTimer && fps > 0 && parsed.count) {
			gTimer = [NSTimer timerWithTimeInterval:1.0 / fps repeats:YES block:^(NSTimer *t) {
				gStep++;
				cDrawMascot();
			}];
			[NSRunLoop.mainRunLoop addTimer:gTimer forMode:NSRunLoopCommonModes];
		}
		cDrawMascot();
	});
}

// cTitle sets the button's tooltip, or its title where there is no mascot;
// it copies title before it returns.
static void cTitle(const char *title) {
	NSString *t = [NSString stringWithUTF8String:title];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!gItem) return;
		if (gFrames.count) {
			gItem.button.imagePosition = NSImageOnly;
			gItem.button.title = @"";
			gItem.button.toolTip = t;
		} else {
			gItem.button.title = t;
		}
	});
}

// cStop posts an event behind the stop, because [NSApp stop:] takes effect
// only once the event being handled returns.
static void cStop(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp stop:nil];
		[NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined location:NSZeroPoint
			modifierFlags:0 timestamp:0 windowNumber:0 context:nil subtype:0 data1:0 data2:0] atStart:YES];
	});
}
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"runtime/cgo"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// ErrNotMainThread refuses a Run AppKit would not draw for.
var ErrNotMainThread = errors.New("menubar: the menu bar item needs the process's main thread")

// Run shows the item, redraws its icon and its popover's page from each bar,
// opens the popover on the capture mode each key that arrives names, and
// removes the item when ctx ends. It must be called on the main goroutine,
// locked to the main thread.
func Run(ctx context.Context, bars <-chan menubar.Bar, keys <-chan menubar.Key) error {
	if C.cIsMain() == 0 {
		return ErrNotMainThread
	}
	b := &bar{ctx: ctx}
	h := cgo.NewHandle(b)
	defer h.Delete()
	go func() {
		for {
			select {
			case <-ctx.Done():
				C.cStop()
				return
			case m := <-bars:
				b.draw(m)
			case k := <-keys:
				b.pressKey(k)
			}
		}
	}()
	html := C.CString(page())
	defer C.free(unsafe.Pointer(html))
	C.cRun(C.uintptr_t(h), html)
	return nil
}

// bar is the bar as last drawn, for a press to find its action by id and
// a drop its Drop. A press racing a redraw finds the new page's action, or
// none where the control is gone.
type bar struct {
	ctx context.Context

	mu   sync.Mutex
	last menubar.Bar
	page string
}

// message is what the page posts: an action id and its words, or a UI
// event, "ready" once its script has loaded.
type message struct {
	Action string `json:"action"`
	Words  string `json:"words"`
	UI     string `json:"ui"`
}

//export goPageMessage
func goPageMessage(h C.uintptr_t, raw *C.char) {
	b := cgo.Handle(h).Value().(*bar)
	var m message
	if err := json.Unmarshal([]byte(C.GoString(raw)), &m); err != nil {
		slog.WarnContext(b.ctx, "menubar: the page posted no message", "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case m.UI == "ready":
		eval("cappy.render("+b.page+")", false)
	case m.Action != "":
		actions := b.last.Actions
		go func() {
			if !actions.Run(b.ctx, m.Action, m.Words) {
				slog.InfoContext(b.ctx, "menubar: a press from a page since redrawn", "action", m.Action)
			}
		}()
	}
}

// pressKey opens the popover on the capture mode k opens; a key no mode
// names opens nothing.
func (b *bar) pressKey(k menubar.Key) {
	b.mu.Lock()
	mode, ok := b.last.Hotkeys[k]
	b.mu.Unlock()
	if ok {
		eval("cappy.capture("+strconv.Quote(mode)+")", true)
	}
}

func (b *bar) draw(m menubar.Bar) {
	js, err := json.Marshal(m.Page)
	if err != nil {
		slog.WarnContext(b.ctx, "menubar: the page does not marshal", "err", err)
		return
	}
	b.mu.Lock()
	b.last, b.page = m, string(js)
	b.mu.Unlock()
	var held []*C.char
	defer func() {
		for _, p := range held {
			C.free(unsafe.Pointer(p))
		}
	}()
	cstr := func(s string) *C.char {
		p := C.CString(s)
		held = append(held, p)
		return p
	}
	setMascot(m, cstr)
	C.cTitle(cstr(m.Title))
	eval("cappy.render("+string(js)+")", false)
}

// eval runs js in the page, opening the popover first where show; it copies
// js before it returns. JSON is JavaScript, so a page crosses as itself.
func eval(js string, show bool) {
	s := C.CString(js)
	defer C.free(unsafe.Pointer(s))
	open := C.int(0)
	if show {
		open = 1
	}
	C.cappyPopoverEval(s, open)
}

// setMascot hands cMascot m's drawing and mood, the strings cstr's to free.
func setMascot(m menubar.Bar, cstr func(string) *C.char) {
	frames := make([]string, len(m.Mascot.Frames))
	for i, f := range m.Mascot.Frames {
		frames[i] = strings.Join(f, "\n")
	}
	palette := func(tones map[byte]string) string {
		var pairs []string
		for b, hex := range tones {
			pairs = append(pairs, string(b)+hex)
		}
		return strings.Join(pairs, " ")
	}
	seq := make([]string, len(m.Mascot.Sequence))
	for i, n := range m.Mascot.Sequence {
		seq[i] = strconv.Itoa(n)
	}
	C.cMascot(cstr(strings.Join(frames, "\n\n")), cstr(palette(m.Mascot.Light)), cstr(palette(m.Mascot.Dark)), cstr(strings.Join(seq, ",")),
		C.int(m.Mascot.FPS), C.int(m.Mascot.Asking), C.int(m.Mood))
}
