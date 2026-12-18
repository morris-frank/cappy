package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// A chat surface's credential lock. Slack's Socket Mode spreads events across
// every open connection of one app, so two workers connected — the
// operator's laptop and the hosted VM — would each answer half the mentions
// (serve_slack.go). They take turns through an object in shared custody
// instead: the holder listens and renews, and a worker that cannot take it
// runs without chat, says so once in the log and badges it on the board, and
// takes over when the holder's lock expires. The flock that keeps one watch
// per data root cannot do this: it sees one machine.
//
// The file keeps its name from the Telegram bot whose getUpdates the lock was
// first written for; the bot left, the lock stayed.

// chatLockTTL is how long a lock outlives its last renewal; it is renewed at
// a third of that, so a holder misses two renewals before it can be taken.
const chatLockTTL = 90 * time.Second

// chatLockRecord is the lock object's bytes. Expires is the holder's word,
// read against the reader's clock, which is why the TTL dwarfs any skew.
type chatLockRecord struct {
	Holder  string    `json:"holder"`
	Expires time.Time `json:"expires"`
}

var errChatLockLost = errors.New("the lock was taken by another worker")

// chatLock is one worker's hold on one credential's lock.
type chatLock struct {
	store objectstore.Store
	key   string
	// surface is whose lock it is, the log's prefix and the key's.
	surface string
	holder  string
	now     func() time.Time
	// gen is the generation this worker last wrote, which a renewal and a
	// release must still find.
	gen objectstore.Generation
}

// newSurfaceLock is surface's lock on the credential token, under
// locks/<surface>-<digest>.json.
func newSurfaceLock(store objectstore.Store, surface, token, holder string) *chatLock {
	return &chatLock{store: store, key: surfaceLockKey(surface, token), surface: surface, holder: holder, now: time.Now}
}

// surfaceLockKey names the credential by a digest of it, so the key says
// which app without saying its secret.
func surfaceLockKey(surface, token string) string {
	sum := sha256.Sum256([]byte(token))
	return "locks/" + surface + "-" + hex.EncodeToString(sum[:8]) + ".json"
}

// chatLockHolder is this process: the host, the pid and a nonce, so a
// restart on the same host is a new holder rather than the old one's heir.
func chatLockHolder() string {
	host, _ := os.Hostname()
	nonce := make([]byte, 4)
	_, _ = rand.Read(nonce)
	return fmt.Sprintf("%s pid %d (%s)", host, os.Getpid(), hex.EncodeToString(nonce))
}

func (l *chatLock) record(expires time.Time) []byte {
	raw, _ := json.Marshal(chatLockRecord{Holder: l.holder, Expires: expires})
	return raw
}

// take holds the lock if nobody does, it is this worker's, or its holder let
// it expire, and answers who holds it otherwise. A lost race is not an
// error: the winner holds it.
func (l *chatLock) take(ctx context.Context) (bool, chatLockRecord, error) {
	obj, err := l.store.Get(ctx, l.key)
	if errors.Is(err, objectstore.ErrNotFound) {
		err = l.store.Create(ctx, l.key, bytes.NewReader(l.record(l.now().Add(chatLockTTL))))
		if err != nil && !errors.Is(err, objectstore.ErrExists) {
			return false, chatLockRecord{}, err
		}
		return l.confirm(ctx)
	}
	if err != nil {
		return false, chatLockRecord{}, err
	}
	// A record that will not read names no live holder, so it is expired.
	var held chatLockRecord
	_ = json.Unmarshal(obj.Data, &held)
	if held.Holder != l.holder && l.now().Before(held.Expires) {
		return false, held, nil
	}
	err = l.store.Replace(ctx, l.key, l.record(l.now().Add(chatLockTTL)), obj.Generation)
	if errors.Is(err, objectstore.ErrStale) || errors.Is(err, objectstore.ErrNotFound) {
		return l.confirm(ctx)
	}
	if err != nil {
		return false, held, err
	}
	return l.confirm(ctx)
}

// confirm reads the lock back, since neither write answers the generation
// it made, and holds it only if the record is this worker's.
func (l *chatLock) confirm(ctx context.Context) (bool, chatLockRecord, error) {
	obj, err := l.store.Get(ctx, l.key)
	if err != nil {
		return false, chatLockRecord{}, err
	}
	var held chatLockRecord
	_ = json.Unmarshal(obj.Data, &held)
	if held.Holder != l.holder {
		return false, held, nil
	}
	l.gen = obj.Generation
	return true, held, nil
}

// renew pushes the expiry on, only over the generation this worker wrote.
func (l *chatLock) renew(ctx context.Context) error {
	err := l.store.Replace(ctx, l.key, l.record(l.now().Add(chatLockTTL)), l.gen)
	if errors.Is(err, objectstore.ErrStale) || errors.Is(err, objectstore.ErrNotFound) {
		return errChatLockLost
	}
	if err != nil {
		return err
	}
	if held, _, err := l.confirm(ctx); err != nil || !held {
		return errors.Join(errChatLockLost, err)
	}
	return nil
}

// release expires the lock now, so the next worker need not wait out the
// TTL. Nothing deletes: a Store cannot.
func (l *chatLock) release(ctx context.Context) {
	_ = l.store.Replace(ctx, l.key, l.record(l.now()), l.gen)
}

// chatState is whether this worker answers chat — Slack — for the board's
// badge.
type chatState struct {
	mu sync.Mutex
	r  tui.ChatReading
}

func (s *chatState) reading() tui.ChatReading {
	if s == nil {
		return tui.ChatReading{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.r
}

func (s *chatState) set(polling bool, why string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.r = tui.ChatReading{Known: true, Polling: polling, Why: why}
}

// holdChat polls while this worker holds the lock and stands by while
// another does, until ctx ends: retry is how often a standing-by worker
// looks again. Standing by is one log line per holder, not one per look.
func holdChat(ctx context.Context, lock *chatLock, state *chatState, retry time.Duration, poll func(context.Context)) {
	said := ""
	for ctx.Err() == nil {
		held, holder, err := lock.take(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			why := "the lock could not be read: " + err.Error()
			state.set(false, why)
			if said != why {
				slog.WarnContext(ctx, lock.surface+": running without it; "+why, "lock", lock.store.Location(lock.key))
				said = why
			}
		case !held:
			why := holder.Holder + " holds the " + lock.surface + " lock"
			state.set(false, why)
			if said != holder.Holder {
				slog.InfoContext(ctx, lock.surface+": running without it; another worker holds the lock", "holder", holder.Holder, "until", holder.Expires)
				said = holder.Holder
			}
		default:
			said = ""
			state.set(true, "")
			slog.InfoContext(ctx, lock.surface+": holding the lock", "lock", lock.store.Location(lock.key))
			if !pollHeld(ctx, lock, poll) {
				state.set(false, "the "+lock.surface+" lock was lost")
				continue
			}
			lock.release(context.WithoutCancel(ctx))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

// pollHeld polls until ctx ends, answering true, or a renewal fails, when
// it stops polling before the lock can lapse and answers false.
func pollHeld(ctx context.Context, lock *chatLock, poll func(context.Context)) bool {
	pollCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); poll(pollCtx) }()
	renewals := time.NewTicker(chatLockTTL / 3)
	defer renewals.Stop()
	for {
		select {
		case <-done:
			return true
		case <-renewals.C:
			if err := lock.renew(ctx); err != nil {
				if ctx.Err() != nil {
					<-done
					return true
				}
				slog.WarnContext(ctx, lock.surface+": stopped; the lock could not be renewed", "err", err)
				cancel()
				<-done
				return false
			}
		}
	}
}

// envChatLockBucket names a bucket for the surfaces' locks alone, read by the
// metadata server's token: the hosted worker's, which keeps its run records
// on its own disk and so cannot name CAPPY_GCS_BUCKET, which would move them.
const envChatLockBucket = "CAPPY_CHAT_LOCK_BUCKET"

// chatLockStore is where a surface's lock lives, in shared custody, so a
// workstation's worker and the hosted one read the same object. Hosted that
// is CAPPY_GCS_BUCKET, as dataStore reads it, or the worker VM's
// CAPPY_CHAT_LOCK_BUCKET, under the same prefix. **A workstation's worker
// reaches the same bucket through the operator's gcloud login** —
// application default credentials, `gcloud auth application-default login` —
// at config.toml's [fetch] bucket, and a login that has lapsed is a lock it
// cannot read, so it runs without chat rather than listening blind. With no
// bucket named at all the lock is the data root's: two workers on one
// machine are kept apart, and a hosted one is not seen.
func chatLockStore(cfg config.Config) (objectstore.Store, error) {
	if bucket := os.Getenv(envBucket); bucket != "" {
		return bucketStore(bucket), nil
	}
	if bucket := os.Getenv(envChatLockBucket); bucket != "" {
		return gcs.New(bucket, gcs.WithPrefix(defaultPrefix), gcs.WithTokenSource(gcs.NewMetadataTokens())), nil
	}
	if cfg.Fetch.Bucket != "" {
		prefix := defaultPrefix
		if cfg.Fetch.Prefix != nil {
			prefix = *cfg.Fetch.Prefix
		}
		return gcs.New(cfg.Fetch.Bucket, gcs.WithPrefix(prefix), gcs.WithTokenSource(gcs.NewUserTokens())), nil
	}
	root, err := datadir.Root()
	if err != nil {
		return nil, err
	}
	slog.Warn("no bucket names the surfaces' locks; each is this data root's, and a hosted worker on the same token is not seen")
	return localfs.New(root), nil
}
