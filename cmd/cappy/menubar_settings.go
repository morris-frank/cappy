package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// deskSettings is what the menu bar's tiles read:
// [fetch] through accountScope, as `cappy capture render` reads it, and
// each of setup's components through componentPresent, with
// claude-code's version as claudeVersion finds it. Its tiles' presses open
// config.toml and the vault directory through opens' opener, and this cappy's
// `setup` or claude in a pane, as the Open entries do; a failure is
// a log line.
type deskSettings struct {
	opens   deskOpens
	fetch   func() (config.Fetch, error)
	present func(component string) string
	config  string
	// vault is $CAPPY_VAULT_DIR, which a present team-vault opens.
	vault string
}

func (s deskSettings) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		d.Settings = menubar.Settings{EditConfig: s.editConfig}
		if s.opens.pane != nil {
			d.Settings.RunSetup = s.runSetup
		}
		if stated, err := s.fetch(); err != nil {
			d.Settings.SourcesUnread = "config.toml unreadable"
		} else if scope, err := accountScope(stated); err != nil {
			d.Settings.SourcesUnread = "[fetch] invalid"
		} else {
			for _, kind := range intakedomain.SourceKinds() {
				d.Settings.Sources = append(d.Settings.Sources, menubar.Setting{Name: string(kind), On: slices.Contains(scope.sources, string(kind))})
			}
		}
		for _, c := range setupComponents {
			path := s.present(c)
			setting := menubar.Setting{Name: c, On: path != "", Open: s.open(c, path)}
			if c == "claude-code" && path != "" {
				setting.Version = claudeVersion(path)
			}
			d.Settings.Components = append(d.Settings.Components, setting)
		}
		return d
	}
}

// claudeVersion is the release the claude launcher at path links to: the
// native installer keeps each under a versions/ directory named for it. A
// launcher found anywhere else answers "", unread: asking `claude --version`
// would start a process on every draw.
func claudeVersion(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Base(filepath.Dir(real)) != "versions" {
		return ""
	}
	return filepath.Base(real)
}

func (s deskSettings) editConfig(ctx context.Context) {
	if err := s.opens.browse(ctx, s.config); err != nil {
		slog.WarnContext(ctx, "desk: open config.toml", "err", err)
	}
}

// open is a present component's press: claude-code runs in a pane, team-vault opens the vault directory; an absent one opens nothing.
func (s deskSettings) open(component, path string) func(context.Context) {
	switch {
	case path == "":
		return nil
	case component == "team-vault":
		return func(ctx context.Context) {
			if err := s.opens.browse(ctx, s.vault); err != nil {
				slog.WarnContext(ctx, "desk: open the vault", "err", err)
			}
		}
	case s.opens.pane == nil:
		return nil
	}
	return func(ctx context.Context) {
		if err := s.opens.pane.OpenLine(ctx, quote(path)); err != nil {
			slog.WarnContext(ctx, "desk: open "+component, "err", err)
		}
	}
}

func (s deskSettings) runSetup(ctx context.Context) {
	if err := s.opens.pane.OpenLine(ctx, quote(s.opens.binary)+" setup"); err != nil {
		slog.WarnContext(ctx, "desk: run setup", "err", err)
	}
}

// newDeskSettings reads this machine's config.toml and components each time
// the menu is drawn.
func newDeskSettings(opens deskOpens) (deskSettings, error) {
	path, err := datadir.Path(config.FileName)
	if err != nil {
		return deskSettings{}, fmt.Errorf("desk: config.toml: %w", err)
	}
	vault := strings.TrimSpace(os.Getenv(envVaultDir))
	return deskSettings{
		opens: opens,
		fetch: func() (config.Fetch, error) {
			cfg, err := config.LoadFromDataDir()
			return cfg.Fetch, err
		},
		present: func(c string) string { return componentPresent(c, vault) },
		config:  path,
		vault:   vault,
	}, nil
}
