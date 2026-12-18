package theme

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// NewLogHandler renders boundary log records for a person reading a terminal:
// Components.LogLine in Lime's scheme, a group's members as dotted keys. Everything goes through NewWriter, so NO_COLOR and
// the fold are honoured exactly as they are for every other line.
//
// It is for a terminal and nothing else. A record bound for a pipe, a file or a
// log shipper stays structured — runtime.NewLogger decides which, and asks
// IsTerminal rather than the deployment profile, because a daemon somebody
// started in a terminal is being watched and one under a supervisor is not.
func NewLogHandler(w io.Writer, level slog.Leveler) slog.Handler {
	return &logHandler{
		out:   &lockedWriter{w: NewWriter(w)},
		level: level,
		style: logComponents(),
	}
}

// logComponents is what a log line is drawn with. Lime's seed rather than a
// binary's: the handler is installed before anybody names one, and a record
// is the estate's, not a tool's voice.
func logComponents() Components {
	return ComponentsAt(LimeSeed, Appearance{}, TerminalProfile())
}

type logHandler struct {
	out    *lockedWriter
	level  slog.Leveler
	style  Components
	attrs  []slog.Attr
	groups []string
}

// lockedWriter keeps one record on one line when two goroutines log at once;
// the handlers WithAttrs derives share it with the handler they came from.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (h *logHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level.Level()
}

func (h *logHandler) Handle(_ context.Context, r slog.Record) error {
	line := h.format(r) + "\n"
	h.out.mu.Lock()
	defer h.out.mu.Unlock()
	_, err := io.WriteString(h.out.w, line)
	return err
}

// format is one record as the handler draws it, without the newline.
func (h *logHandler) format(r slog.Record) string {
	var attrs []slog.Attr
	for _, a := range h.attrs {
		attrs = flatten(attrs, "", a)
	}
	prefix := strings.Join(h.groups, ".")
	r.Attrs(func(a slog.Attr) bool {
		attrs = flatten(attrs, prefix, a)
		return true
	})
	return h.style.LogLine(r.Time, r.Level, r.Message, attrs...)
}

// flatten appends a to attrs as string attributes keyed by their dotted path.
func flatten(attrs []slog.Attr, prefix string, a slog.Attr) []slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return attrs
	}
	key := a.Key
	if prefix != "" {
		key = prefix + "." + key
	}
	if a.Value.Kind() == slog.KindGroup {
		for _, member := range a.Value.Group() {
			attrs = flatten(attrs, key, member)
		}
		return attrs
	}
	return append(attrs, slog.String(key, a.Value.String()))
}

func (h *logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := *h
	prefix := strings.Join(h.groups, ".")
	next.attrs = slices.Clone(h.attrs)
	for _, a := range attrs {
		if prefix != "" {
			a = slog.Attr{Key: prefix, Value: slog.GroupValue(a)}
		}
		next.attrs = append(next.attrs, a)
	}
	return &next
}

func (h *logHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := *h
	next.groups = append(slices.Clone(h.groups), name)
	return &next
}

// LogRecords draws each line of a log file as NewLogHandler would have drawn
// the record live: a line slog's JSON or text handler wrote is read back into
// its clock, level, message and attributes, in the order they were written. A
// line that is neither is drawn as written, because a log is read for what it
// says and a panic's trace is no record. NewWriter strips it for NO_COLOR. The
// components are built once: they cost milliseconds, which a log's first read
// would pay per line otherwise.
func LogRecords(lines []string) []string {
	h := &logHandler{style: logComponents()}
	out := make([]string, len(lines))
	for i, line := range lines {
		r, ok := parseJSONRecord(line)
		if !ok {
			r, ok = parseTextRecord(line)
		}
		out[i] = line
		if ok {
			out[i] = h.format(r)
		}
	}
	return out
}

// parseJSONRecord reads slog.JSONHandler's line with a token stream rather
// than a map, which would lose the attributes' order.
func parseJSONRecord(line string) (slog.Record, bool) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	attrs, ok := jsonObject(dec)
	if !ok || dec.More() {
		return slog.Record{}, false
	}
	return recordOf(attrs)
}

func jsonObject(dec *json.Decoder) ([]slog.Attr, bool) {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var attrs []slog.Attr
	for dec.More() {
		tok, err := dec.Token()
		key, isKey := tok.(string)
		if err != nil || !isKey {
			return nil, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, false
		}
		value, ok := jsonValue(raw)
		if !ok {
			return nil, false
		}
		attrs = append(attrs, slog.Attr{Key: key, Value: value})
	}
	_, err := dec.Token()
	return attrs, err == nil
}

func jsonValue(raw json.RawMessage) (slog.Value, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if len(raw) > 0 && raw[0] == '{' {
		members, ok := jsonObject(dec)
		return slog.GroupValue(members...), ok
	}
	var v any
	if err := dec.Decode(&v); err != nil {
		return slog.Value{}, false
	}
	switch v := v.(type) {
	case string:
		return slog.StringValue(v), true
	case json.Number:
		return slog.StringValue(v.String()), true
	case nil:
		return slog.StringValue("<nil>"), true
	case bool:
		return slog.BoolValue(v), true
	}
	return slog.StringValue(string(raw)), true
}

// parseTextRecord reads slog.TextHandler's line: key=value pairs, a value
// quoted by strconv.Quote wherever it needed to be. A group's members were
// written as dotted keys, which is how the handler draws them anyway.
func parseTextRecord(line string) (slog.Record, bool) {
	var attrs []slog.Attr
	for rest := line; rest != ""; {
		key, after, found := strings.Cut(rest, "=")
		if !found || key == "" || strings.ContainsAny(key, " \"") {
			return slog.Record{}, false
		}
		value := after
		if strings.HasPrefix(after, `"`) {
			quoted, err := strconv.QuotedPrefix(after)
			if err != nil {
				return slog.Record{}, false
			}
			value, _ = strconv.Unquote(quoted)
			after = after[len(quoted):]
		} else if i := strings.IndexByte(after, ' '); i >= 0 {
			value, after = after[:i], after[i:]
		} else {
			after = ""
		}
		if after != "" && after[0] != ' ' {
			return slog.Record{}, false
		}
		rest = strings.TrimPrefix(after, " ")
		attrs = append(attrs, slog.String(key, value))
	}
	return recordOf(attrs)
}

// recordOf lifts the three keys slog writes itself out of attrs. A line with
// no level and no message is no record.
func recordOf(attrs []slog.Attr) (slog.Record, bool) {
	var (
		at            time.Time
		level         slog.Level
		msg           string
		leveled, said bool
		rest          []slog.Attr
	)
	for _, a := range attrs {
		switch {
		case a.Key == slog.TimeKey && a.Value.Kind() == slog.KindString:
			if t, err := time.Parse(time.RFC3339Nano, a.Value.String()); err == nil {
				at = t
				continue
			}
		case a.Key == slog.LevelKey && !leveled:
			if level.UnmarshalText([]byte(a.Value.String())) == nil {
				leveled = true
				continue
			}
		case a.Key == slog.MessageKey && !said:
			msg, said = a.Value.String(), true
			continue
		}
		rest = append(rest, a)
	}
	if !leveled || !said {
		return slog.Record{}, false
	}
	r := slog.NewRecord(at, level, msg, 0)
	r.AddAttrs(rest...)
	return r, true
}
