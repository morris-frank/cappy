package main

import (
	"strings"
	"testing"
)

// watch says once, as it starts, that the loop's wave notices go nowhere when
// the channel or the bot token posting to it does not resolve: chainNotifier
// then writes only to the loop's log, which the operator does not read.
func TestWatchSaysWhereWaveNoticesGo(t *testing.T) {
	for _, tc := range []struct {
		name, bot, channel string
		// want is the keys the line names; none is no line at all.
		want []string
	}{
		{"channel and token", "xoxb-1", "C0123", nil},
		{"no channel", "xoxb-1", "", []string{envSlackWaveChannel}},
		{"no token", "", "C0123", []string{envSlackBotToken}},
		{"neither", "", "", []string{envSlackBotToken, envSlackWaveChannel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataRoot(t, "")
			t.Setenv(envSlackBotToken, tc.bot)
			t.Setenv(envSlackWaveChannel, tc.channel)
			lines := logLines(t)

			noteWaveNotices(t.Context())

			got := lines()
			if tc.want == nil {
				if len(got) != 1 || got[0] != "" {
					t.Errorf("logged %q, want nothing with both resolved", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], "wave notices") {
				t.Fatalf("logged %q, want one line about wave notices", got)
			}
			for _, key := range tc.want {
				if !strings.Contains(got[0], key) {
					t.Errorf("logged %q, want it to name %s", got[0], key)
				}
			}
			if tc.channel != "" && strings.Contains(got[0], envSlackWaveChannel) {
				t.Errorf("logged %q, naming a channel that resolved", got[0])
			}
		})
	}
}
