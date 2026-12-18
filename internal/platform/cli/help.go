package cli

import (
	"context"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// One help screen and one usage block, for every Cobra tree this package runs.
//
// Cobra's own templates are replaced rather than edited. Three things they
// cannot do are the whole reason: they emit a flat alphabetical list, so
// `speak` sits between `serve` and `status` and a reader looking for the
// speech verbs finds them in three places; they style nothing, so a heading, a
// verb and a one-line summary all arrive as the same undifferentiated text;
// and they lay out at whatever width the longest summary happens to be, which
// the theme writer already folds but cannot give a column to hang under.
//
// Rendering here rather than through a text/template is what makes the styles
// the theme's. A template that carried escape sequences would be a second
// place colours are chosen, which is exactly what internal/platform/theme
// exists to prevent.
//
// The grouping itself is per-binary and stays there: a `main` package knows
// what its commands are, declares its groups with cobra.Group, and this
// package renders whatever it declared. A tree that declares none — the nested
// `cappy-corpus tenant`, whose five verbs are one topic already — gets one
// "Commands" heading rather than an invented taxonomy.

// helpIndent is the left margin every listed line sits at, and helpGutter the
// gap between a verb and its summary. The gutter is two columns rather than
// one because theme.Fold hangs a folded line under the second field only when
// something aligned it: one space is a sentence, two is a column.
const (
	helpIndent = "  "
	helpGutter = 2
)

// installHelp replaces Cobra's help and usage renderers on root, which every
// command in the tree inherits — Cobra walks up to a parent for a function a
// command has not set for itself.
//
// Both write through theme.NewWriter, which strips the styling for a
// destination that is not a terminal and folds every line to the columns the
// destination has. That is why nothing below measures a width: the one place
// that knows it is the writer.
func installHelp(root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		// A mark is for a person's terminal: a help screen piped into grep is
		// read for the words, whatever the font — theme.CLI's rule.
		c := theme.CLI(commandContext(cmd), cmd.Root().Name(), cmd.OutOrStdout())
		Writef(theme.NewWriter(cmd.OutOrStdout()), "%s", Help(cmd, c))
	})
	root.SetUsageFunc(func(cmd *cobra.Command) error {
		// Not wrapped in a theme writer: usage reaches an operator through
		// printUsage, which already writes through one, and wrapping twice
		// would fold a line that has already been folded.
		Writef(cmd.OutOrStderr(), "%s", usageText(cmd, theme.CLI(commandContext(cmd), cmd.Root().Name(), cmd.OutOrStderr())))
		return nil
	})
}

// commandContext is cmd's context, or the background for a command Cobra has
// not executed yet.
func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// Help is what `--help` prints: the command's own description, what it reads
// if it is a capture, and the usage block below it, drawn by c — the binary's
// seeded scheme and the vocabulary its destination gets. It is exported so a
// binary's tests can render its own commands under either vocabulary.
func Help(cmd *cobra.Command, c theme.Components) string {
	description := strings.TrimSpace(cmd.Long)
	if description == "" {
		description = strings.TrimSpace(cmd.Short)
	}
	if reads := readsText(cmd, c); reads != "" {
		if description != "" {
			description += "\n\n"
		}
		description += reads
	}
	if description == "" {
		return usageText(cmd, c)
	}
	return description + "\n\n" + usageText(cmd, c)
}

// AnnotationReads is where Reads keeps what a capture verb reads: one line per
// source, the source and then every kind it produces, space-separated. Kinds
// and sources are store vocabulary and hold no space.
const AnnotationReads = "mario.reads"

// Reads declares that cmd captures from source and produces kinds from it, so
// its help can say so in the same marks the browsers draw. The caller passes
// the capture path's own constants: a list typed into help text would be a
// second vocabulary, and the one nobody edits when a kind is added.
func Reads(cmd *cobra.Command, source string, kinds ...string) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[AnnotationReads] += strings.Join(append([]string{source}, kinds...), " ") + "\n"
}

// readsText is the Reads section: a heading, then one row per source — the
// source in its brand's ink, then what it produces.
func readsText(cmd *cobra.Command, c theme.Components) string {
	glyphs := c.Glyphs()
	var rows [][]string
	for _, declared := range strings.Split(cmd.Annotations[AnnotationReads], "\n") {
		if row := strings.Fields(declared); len(row) > 0 {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return ""
	}

	width := 0
	for _, row := range rows {
		width = max(width, ansi.StringWidth(glyphs.SourceLabel(row[0])))
	}

	var b strings.Builder
	section(&b, c, "Reads")
	for _, row := range rows {
		source := glyphs.SourceLabel(row[0])
		kinds := make([]string, 0, len(row)-1)
		for _, kind := range row[1:] {
			kinds = append(kinds, glyphs.FileKindLabel(kind))
		}
		text := theme.Brand(row[0]).Render(source)
		// A source declared with no kinds is one whose kinds are whatever its
		// bytes turn out to be, and a list here would be a guess.
		if len(kinds) > 0 {
			text += strings.Repeat(" ", width-ansi.StringWidth(source)+helpGutter) +
				c.Muted("produces ") + strings.Join(kinds, ", ")
		}
		line(&b, text)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// usageText is the structured half: how the command is invoked, what sits
// under it by topic, and which flags it takes.
func usageText(cmd *cobra.Command, c theme.Components) string {
	// Cobra adds --help lazily during a successful Execute, so a command whose
	// parse failed would otherwise render a flag list missing the one flag
	// every command has. The same call in printUsage is for the use line.
	cmd.InitDefaultHelpFlag()

	// The root's name is the binary's, so every verb in the tree is listed in
	// that binary's ink — see theme.Components.Verb.
	binary := cmd.Root().Name()
	var b strings.Builder

	section(&b, c, "Usage")
	line(&b, cmd.UseLine())
	if cmd.HasAvailableSubCommands() {
		line(&b, cmd.CommandPath()+" [command]")
	}

	if len(cmd.Aliases) > 0 {
		section(&b, c, "Aliases")
		line(&b, strings.Join(append([]string{cmd.Name()}, cmd.Aliases...), ", "))
	}

	width := verbColumn(cmd)
	for _, group := range commandGroups(cmd) {
		section(&b, c, group.title)
		for _, sub := range group.commands {
			line(&b, c.Verb(binary, sub.Name())+
				strings.Repeat(" ", width-len(sub.Name())+helpGutter)+
				c.Muted(sub.Short))
		}
	}

	if flags := strings.TrimRight(cmd.LocalFlags().FlagUsages(), "\n"); flags != "" {
		section(&b, c, "Flags")
		b.WriteString(flags + "\n")
	}
	if flags := strings.TrimRight(cmd.InheritedFlags().FlagUsages(), "\n"); flags != "" {
		section(&b, c, "Global flags")
		b.WriteString(flags + "\n")
	}

	if cmd.HasAvailableSubCommands() {
		b.WriteString("\n" + c.Muted(
			`Use "`+cmd.CommandPath()+` [command] --help" for more about a command.`) + "\n")
	}
	return b.String()
}

// section writes a blank line and a heading, unless it is the first thing on
// the screen. The colon stays: it is what a heading has looked like in every
// CLI an operator has read this year, and dropping it would be a change of
// vocabulary rather than of structure.
func section(b *strings.Builder, c theme.Components, title string) {
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString(c.Heading(title+":") + "\n")
}

func line(b *strings.Builder, text string) { b.WriteString(helpIndent + text + "\n") }

// helpGroup is one heading and the commands under it.
type helpGroup struct {
	title    string
	commands []*cobra.Command
}

// commandGroups is cmd's listable subcommands, in the groups the binary
// declared, empty groups dropped.
//
// A command carrying no group is not hidden — Cobra's own `help` and
// `completion` acquire none, and neither does a verb somebody added without
// reading this. They are listed last, under a heading that says so when there
// are groups above them and says nothing at all when there are not.
func commandGroups(cmd *cobra.Command) []helpGroup {
	if !cmd.HasAvailableSubCommands() {
		return nil
	}

	index := map[string]int{}
	groups := make([]helpGroup, 0, len(cmd.Groups()))
	for _, group := range cmd.Groups() {
		index[group.ID] = len(groups)
		groups = append(groups, helpGroup{title: strings.TrimSuffix(group.Title, ":")})
	}

	var ungrouped []*cobra.Command
	for _, sub := range cmd.Commands() {
		if !sub.IsAvailableCommand() && !sub.IsAdditionalHelpTopicCommand() {
			continue
		}
		if at, ok := index[sub.GroupID]; ok {
			groups[at].commands = append(groups[at].commands, sub)
			continue
		}
		ungrouped = append(ungrouped, sub)
	}

	listed := make([]helpGroup, 0, len(groups)+1)
	for _, group := range groups {
		if len(group.commands) > 0 {
			listed = append(listed, group)
		}
	}
	if len(ungrouped) > 0 {
		title := "Commands"
		if len(listed) > 0 {
			title = "Other commands"
		}
		listed = append(listed, helpGroup{title: title, commands: ungrouped})
	}
	return listed
}

// verbColumn is how wide the verb column is: the longest name that will be
// listed. Bytes are the honest measure here and cells would not be — a Cobra
// command name is what a shell types, so it is ASCII by construction.
func verbColumn(cmd *cobra.Command) int {
	width := 0
	for _, group := range commandGroups(cmd) {
		for _, sub := range group.commands {
			width = max(width, len(sub.Name()))
		}
	}
	return width
}
