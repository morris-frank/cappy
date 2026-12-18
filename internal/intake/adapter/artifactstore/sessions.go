package artifactstore

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// contentSuffix is what contentKey appends to a locator's name.
var contentSuffix = regexp.MustCompile(`\.[0-9a-f]{64}$`)

// SupersededSessions is every capture of the agent session at keep but keep:
// the other keys its locator's name holds, read off one listing and no
// sidecar. RemoveSupersededSession checks each before it goes.
func (s Store) SupersededSessions(ctx context.Context, keep string) ([]string, error) {
	if !strings.HasPrefix(keep, sessionsDir()) {
		return nil, fmt.Errorf("artifactstore: %s is not an agent session", keep)
	}
	return s.versions(ctx, keep)
}

// versions is every capture held under keep's locator's name but keep: the
// keys its name holds, read off one listing and no sidecar.
func (s Store) versions(ctx context.Context, keep string) ([]string, error) {
	base := SessionName(keep)
	keys, err := s.objects.List(ctx, base)
	if err != nil {
		return nil, fmt.Errorf("artifactstore: list %s: %w", base, err)
	}
	var others []string
	for _, key := range keys {
		capture, ok := strings.CutSuffix(key, sidecarSuffix)
		if ok && capture != keep && SessionName(capture) == base {
			others = append(others, capture)
		}
	}
	return others, nil
}

// HeldLatest is Held for a locator whose latest capture may be under a
// content-derived name once its first is superseded (an agent session's, a
// refetched Jamie meeting's): the one held, or the latest by capturedAt.
func (s Store) HeldLatest(ctx context.Context, req Request) (Result, bool, error) {
	held, ok, err := s.Held(ctx, req)
	if err != nil || ok {
		return held, ok, err
	}
	base := path.Join(intakeDir, string(req.Source.Kind), s.name(req))
	others, err := s.versions(ctx, base)
	if err != nil {
		return Result{}, false, err
	}
	for _, key := range others {
		sidecar, err := s.readSidecar(ctx, key)
		if err != nil {
			return Result{}, false, err
		}
		result, err := s.result(*sidecar, key, OutcomeUnchanged)
		if err != nil {
			return Result{}, false, err
		}
		if !ok || result.Intake.CapturedAt.After(held.Intake.CapturedAt) {
			held, ok = result, true
		}
	}
	return held, ok, nil
}

// RemoveSupersededSession removes the agent-session capture at key, sidecar,
// bytes and session sidecar, once keep holds a later capture of the same
// session: the package doc's fifth exception. An agent session keeps its
// latest capture alone (the operator's answer of 2026-12-09): each one is the
// whole session as it then stood, redacted afresh, so an earlier one holds
// nothing a later one does not. This is the line that refuses, whatever a
// caller decided, a key that is not an agent session, keep itself, or a
// capture of another session than keep's.
func (s Store) RemoveSupersededSession(ctx context.Context, key, keep string) error {
	if !strings.HasPrefix(key, sessionsDir()) || !strings.HasPrefix(keep, sessionsDir()) || key == keep {
		return fmt.Errorf("artifactstore: %s is not an agent session %s supersedes", key, keep)
	}
	removed, err := s.readSidecar(ctx, key)
	if err != nil {
		return err
	}
	kept, err := s.readSidecar(ctx, keep)
	if err != nil {
		return err
	}
	if removed == nil || kept == nil || removed.Source.Locator != kept.Source.Locator {
		return fmt.Errorf("artifactstore: %s and %s are not captures of one session, and only a superseded one is ever removed", key, keep)
	}
	if err := s.removePair(ctx, key); err != nil {
		return err
	}
	remover := s.objects.(objectstore.Remover) // removePair has asserted it
	if err := remover.Remove(ctx, AgentSessionKey(key)); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
		return fmt.Errorf("artifactstore: remove %s: %w", s.objects.Location(AgentSessionKey(key)), err)
	}
	return nil
}

// SessionName is the name every capture of one locator's session is kept
// under: key without the content-derived tail a changed capture's carries.
func SessionName(key string) string { return contentSuffix.ReplaceAllString(key, "") }

func sessionsDir() string { return path.Join(intakeDir, string(domain.SourceKindSessions)) + "/" }
