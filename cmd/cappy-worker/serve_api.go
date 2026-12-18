package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/entra"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/platform/web"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

// The environment the worker's API reads. Unlike the read-only HTTP
// surface's, it writes, so it is off until somebody says who may call it:
// the IAP pool on a host, or the operator on a workstation.
const (
	envAPIPort     = "CAPPY_API_PORT"
	defaultAPIPort = "17082"
	envAPIAddr     = "CAPPY_API_ADDR"
	// envAPIOperator is the workstation's caller: every request on loopback
	// is this address's, because loopback is the whole of who can send one.
	envAPIOperator = "CAPPY_API_OPERATOR"
	// envIAPAudience and envIAPWorkforcePool are `cappy-corpus serve`'s, read
	// the same way: set, the listener is behind IAP and verifies the assertion
	// on every request.
	envIAPAudience      = "CAPPY_IAP_AUDIENCE"
	envIAPWorkforcePool = "CAPPY_IAP_WORKFORCE_POOL"
	// envEntraTenant and envEntraAudience are `cappy-corpus serve`'s too: set,
	// a hosted listener also believes an Entra bearer token, arriving around
	// IAP on the gateway's /entra/ path (entra's doc).
	envEntraTenant   = "CAPPY_ENTRA_TENANT"
	envEntraAudience = "CAPPY_ENTRA_AUDIENCE"
)

// The bounds on the API's server. A recording is minutes of speech over a
// desk's uplink, so reading a body may take minutes; there is no
// WriteTimeout, because /v1/events is an answer that lasts as long as its
// client does.
const (
	apiReadHeaderTimeout = 10 * time.Second
	apiReadTimeout       = 10 * time.Minute
	apiIdleTimeout       = 120 * time.Second
	apiShutdownGrace     = 10 * time.Second
	eventsHeld           = 512
)

// errAPIOff is the API nobody configured a caller for: one log line, never a
// failure, as every surface but chat is.
var errAPIOff = errors.New("no caller is configured: set " + envAPIOperator + " on a workstation, or " +
	envIAPWorkforcePool + " and " + envIAPAudience + " behind IAP")

// apiBind is who the API believes and where it listens.
type apiBind struct {
	identifier surfaceapi.Identifier
	address    string
	hosted     bool
}

// apiBinding decides the listener from the environment. Hosted, every
// request is verified and the listener takes every interface unless told
// otherwise, as `cappy-corpus serve` does. On a workstation the caller is the
// operator, which is only true of a loopback bind, so a wider one is refused
// rather than believed.
func apiBinding(getenv func(string) string) (apiBind, error) {
	audience := strings.TrimSpace(getenv(envIAPAudience))
	pool := strings.TrimSpace(getenv(envIAPWorkforcePool))
	port := strings.TrimSpace(getenv(envAPIPort))
	if port == "" {
		port = defaultAPIPort
	}
	host := strings.TrimSpace(getenv(envAPIAddr))
	bearer, err := entra.Configured(getenv(envEntraTenant), getenv(envEntraAudience))
	if err != nil {
		return apiBind{}, err
	}

	if pool != "" || audience != "" {
		if pool == "" || audience == "" {
			return apiBind{}, fmt.Errorf("%s and %s are both needed for a caller to verify, and one is unset", envIAPWorkforcePool, envIAPAudience)
		}
		var identifier surfaceapi.Identifier = iap.New(audience, pool)
		if bearer != nil {
			identifier = entra.Either{IAP: identifier, Entra: bearer}
		}
		return apiBind{identifier: identifier, address: net.JoinHostPort(host, port), hosted: true}, nil
	}
	if bearer != nil {
		return apiBind{}, fmt.Errorf("%s is set without %s: a bearer token is believed only beside IAP, on a hosted worker", envEntraTenant, envIAPWorkforcePool)
	}

	operator := strings.TrimSpace(getenv(envAPIOperator))
	if operator == "" {
		return apiBind{}, errAPIOff
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if !isLoopback(host) {
		return apiBind{}, fmt.Errorf("%s=%s is beyond loopback, and without %s every request there would be believed to be %s's",
			envAPIAddr, host, envIAPWorkforcePool, operator)
	}
	return apiBind{identifier: surfaceapi.Operator(operator), address: net.JoinHostPort(host, port)}, nil
}

// workerRoster is who may make what happen, through the API and Slack alike,
// so the two apply one table: config.toml's [[roster]], or, where it lists
// nobody, the operator CAPPY_API_OPERATOR names, as one member holding every
// row. A
// written roster is the whole of it; the environment adds nobody to it.
// [employees] names who holds the defaults beside it, on the API alone.
func workerRoster(cfg config.Config, getenv func(string) string) (surfaceapi.Roster, error) {
	roster, err := namedRoster(cfg, getenv)
	return roster.WithEmployees(cfg.Employees.Domain), err
}

func namedRoster(cfg config.Config, getenv func(string) string) (surfaceapi.Roster, error) {
	if len(cfg.Roster) == 0 {
		email := strings.TrimSpace(getenv(envAPIOperator))
		if email == "" {
			return surfaceapi.Roster{}, nil
		}
		return surfaceapi.NewRoster([]surfaceapi.Member{{
			Email: email, Entitlements: []surfaceapi.Entitlement{surfaceapi.EntitlementOperator},
		}})
	}
	members := make([]surfaceapi.Member, 0, len(cfg.Roster))
	for _, m := range cfg.Roster {
		held := make([]surfaceapi.Entitlement, 0, len(m.Entitlements))
		for _, e := range m.Entitlements {
			held = append(held, surfaceapi.Entitlement(e))
		}
		members = append(members, surfaceapi.Member{Name: m.Name, Email: m.Email, Entitlements: held})
	}
	return surfaceapi.NewRoster(members)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// workerNav is where the worker's token page links the corpus: at the origin this
// build was stamped with (corpusOrigin, platform's worker image build), the
// one address of it a worker is configured with; unstamped, it is drawn
// unlinked. A link is not a grant: the corpus asks IAP itself.
func workerNav() web.Nav {
	return web.Nav{Corpus: web.Origin(corpusOrigin)}
}

// serveAPI answers the catalogue's api rows until the daemon is signalled.
//
// It is the listener that writes, acting with every credential cappy-worker
// holds, so it identifies every caller first.
// The argument is the Inbound HTTP bullet in AGENTS.md. The endpoint's
// handler is its token page at `/token` too, behind the same identifier as every row,
// and GitHub's webhook, the one route outside it, verified by its signature instead.
//
// ready, when non-nil, is sent the listening address. Only the tests pass one.
func serveAPI(ctx context.Context, bind apiBind, roster surfaceapi.Roster, ports surfaceapi.Ports, ready chan<- string) error {
	endpoint, err := surfaceapi.New(console.Default(), ports, bind.identifier, roster, slog.Default())
	if err != nil {
		return err
	}
	endpoint.WithNav(workerNav())
	requests := requestTraces()
	defer requests.Close()
	server := &http.Server{
		Handler:           requests.Handler(endpoint.Handler()),
		ReadHeaderTimeout: apiReadHeaderTimeout,
		ReadTimeout:       apiReadTimeout,
		IdleTimeout:       apiIdleTimeout,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", bind.address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", bind.address, err)
	}
	slog.InfoContext(ctx, "serve: the worker's api is listening", "addr", listener.Addr().String(), "hosted", bind.hosted)
	if ready != nil {
		ready <- listener.Addr().String()
	}

	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	var serveErr error
	select {
	case serveErr = <-served:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	case <-ctx.Done():
	}
	// An open event stream never ends by itself, so draining waits the grace
	// and then closes what is left.
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), apiShutdownGrace)
	defer cancel()
	if err := server.Shutdown(drain); err != nil {
		_ = server.Close()
	}
	return serveErr
}

// requestTraces is every API request a trace task and one log line, its
// board read's stages in Server-Timing, and a read over steptrace's budget
// captured into the data root's traces directory.
func requestTraces() *steptrace.Server {
	opts := steptrace.Options{Surface: "worker api", Logger: slog.Default()}
	if dir, err := datadir.Path("traces"); err != nil {
		slog.Warn("serve: a slow read's trace will not be kept", "err", err)
	} else {
		opts.Keep = steptrace.InDir(dir)
	}
	return steptrace.New(opts)
}

// serveWorkerAPI is serveAPI as one of the daemon's optional surfaces: an API
// nobody configured is one log line, and one that stops leaves the rest up.
func serveWorkerAPI(ctx context.Context, events *surfaceapi.Broker, chat *chatState) {
	bind, err := apiBinding(os.Getenv)
	if errors.Is(err, errAPIOff) {
		slog.InfoContext(ctx, "serve: the worker's api is off", "reason", err.Error())
		return
	}
	if err != nil {
		slog.ErrorContext(ctx, "serve: the worker's api will not start; the daemon is still up", "err", err)
		return
	}
	var roster surfaceapi.Roster
	cfg, err := config.LoadFromDataDir()
	if err == nil {
		roster, err = workerRoster(cfg, os.Getenv)
	}
	if err != nil {
		slog.ErrorContext(ctx, "serve: the worker's api will not start without its roster; the daemon is still up", "err", err)
		return
	}
	starter, err := newReviewStarter(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "serve: the worker's api cannot launch an agent; the daemon is still up", "err", err)
		return
	}
	defer starter.Stop()

	// One set of burn readers for the stream's poll and every board read, so
	// each rescans only what moved since either last read it.
	burns := burnSourcesOf(os.Getenv)
	stopEvents := watchEvents(ctx, events, burns)
	defer stopEvents()

	err = serveAPI(ctx, bind, roster, workerPorts(starter, events, chat, burns), nil)
	switch {
	case err == nil, errors.Is(err, context.Canceled):
	default:
		slog.ErrorContext(ctx, "serve: the worker's api stopped; the daemon is still up", "err", err)
	}
}
