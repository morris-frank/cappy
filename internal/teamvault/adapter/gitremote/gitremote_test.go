package gitremote_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/morris-frank/cappy/internal/teamvault/adapter/gitremote"
)

// callerHeader stands in for serve's IAP gate: whoever the test says is
// calling. serve's own tests prove the gate itself.
const callerHeader = "X-Test-Caller"

// vault is a bare repository standing in for Acme/vault on GitHub,
// reached over a real SSH socket by the deploy key, and the proxy in front of
// it on a real HTTP one.
type vault struct {
	bare string
	url  string
}

func newVault(t *testing.T) *vault {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	git(t, root, "", "init", "--quiet", "--bare", "--initial-branch=main", bare)
	// As GitHub's: a fetch may filter blobs out and want one by hash.
	git(t, bare, "", "config", "uploadpack.allowFilter", "true")
	git(t, bare, "", "config", "uploadpack.allowReachableSHA1InWant", "true")
	seed := filepath.Join(root, "seed")
	git(t, root, "", "clone", "--quiet", bare, seed)
	commitAs(t, seed, "ada@acme.example", "README.md", "the team vault\n")
	git(t, seed, "", "push", "--quiet", "origin", "HEAD:main")

	key := newKey(t)
	deploy, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	addr, hostKey := serveSSH(t, bare, deploy.PublicKey())
	keyPEM, err := ssh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := gitremote.NewSSH(addr, "git", "Acme/vault.git", pem.EncodeToMemory(keyPEM), hostKey)
	if err != nil {
		t.Fatal(err)
	}
	proxy := gitremote.New(upstream, func(r *http.Request) (string, bool) {
		caller := r.Header.Get(callerHeader)
		return caller, caller != ""
	}, slog.New(slog.DiscardHandler))
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)
	return &vault{bare: bare, url: server.URL}
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// serveSSH is GitHub's half: an SSH server accepting the deploy key alone,
// running the one git service a session execs against bare, with the
// GIT_PROTOCOL the session asked for, as GitHub does.
func serveSSH(t *testing.T, bare string, authorized ssh.PublicKey) (string, ssh.PublicKey) {
	t.Helper()
	host, err := ssh.NewSignerFromKey(newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(authorized.Marshal()) {
			return nil, errors.New("not the deploy key")
		}
		return &ssh.Permissions{}, nil
	}}
	config.AddHostKey(host)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSSHConn(conn, config, bare)
		}
	}()
	return listener.Addr().String(), host.PublicKey()
}

func serveSSHConn(conn net.Conn, config *ssh.ServerConfig, bare string) {
	_, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for incoming := range chans {
		channel, requests, err := incoming.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer func() { _ = channel.Close() }()
			var env []string
			for req := range requests {
				switch req.Type {
				case "env":
					var kv struct{ Name, Value string }
					_ = ssh.Unmarshal(req.Payload, &kv)
					env = append(env, kv.Name+"="+kv.Value)
					_ = req.Reply(true, nil)
				case "exec":
					var command struct{ Value string }
					_ = ssh.Unmarshal(req.Payload, &command)
					service, repo, _ := strings.Cut(command.Value, " ")
					if repo != "'Acme/vault.git'" {
						_ = req.Reply(false, nil)
						return
					}
					_ = req.Reply(true, nil)
					cmd := exec.CommandContext(context.Background(), "git", strings.TrimPrefix(service, "git-"), bare)
					cmd.Env = append(os.Environ(), env...)
					cmd.Stdin, cmd.Stdout, cmd.Stderr = channel, channel, channel.Stderr()
					status := uint32(0)
					if cmd.Run() != nil {
						status = 1
					}
					_ = channel.CloseWrite()
					var payload [4]byte
					binary.BigEndian.PutUint32(payload[:], status)
					_, _ = channel.SendRequest("exit-status", false, payload[:])
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}

func git(t *testing.T, dir, caller string, args ...string) string {
	t.Helper()
	out, err := tryGit(t, dir, caller, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(out)
}

func tryGit(t *testing.T, dir, caller string, args ...string) (string, error) {
	t.Helper()
	if caller != "" {
		args = append([]string{"-c", "http.extraHeader=" + callerHeader + ": " + caller}, args...)
	}
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func commitAs(t *testing.T, dir, email, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "", "add", name)
	git(t, dir, "", "-c", "user.name=someone", "-c", "user.email="+email, "commit", "--quiet", "-m", "edit "+name)
	return git(t, dir, "", "rev-parse", "HEAD")
}

func (v *vault) main(t *testing.T) string {
	t.Helper()
	return git(t, v.bare, "", "rev-parse", "main")
}

func (v *vault) clone(t *testing.T, caller string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	git(t, "", caller, "clone", "--quiet", v.url, dir)
	return dir
}

func TestAVerifiedCallerClonesAndPushesTheirOwnCommit(t *testing.T) {
	v := newVault(t)
	dir := v.clone(t, "ada@acme.example")
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("the clone holds no README: %v", err)
	}
	pushed := commitAs(t, dir, "Ada@Acme.example", "notes.md", "nitrogen\n")
	git(t, dir, "ada@acme.example", "push", "--quiet", "origin", "main")
	if got := v.main(t); got != pushed {
		t.Errorf("upstream main = %s, want the pushed %s", got, pushed)
	}

	// And the next clone sees it: the fetch side reads what the push wrote.
	if _, err := os.Stat(filepath.Join(v.clone(t, "bob@acme.example"), "notes.md")); err != nil {
		t.Errorf("a second clone misses the pushed note: %v", err)
	}
}

func TestAPushIsRefusedInWordsBeforeItReachesGitHub(t *testing.T) {
	for _, tc := range []struct {
		name  string
		push  func(t *testing.T, dir string) []string
		words string
	}{
		{
			name: "a commit somebody else authored",
			push: func(t *testing.T, dir string) []string {
				commitAs(t, dir, "bob@acme.example", "notes.md", "bob's words\n")
				return []string{"push", "origin", "main"}
			},
			words: "authored by bob@acme.example",
		},
		{
			name: "a ref other than main",
			push: func(t *testing.T, dir string) []string {
				commitAs(t, dir, "ada@acme.example", "notes.md", "a branch\n")
				return []string{"push", "origin", "HEAD:refs/heads/draft"}
			},
			words: "only main",
		},
		{
			name: "a force push",
			push: func(t *testing.T, dir string) []string {
				git(t, dir, "", "commit", "--quiet", "--amend", "-m", "rewritten")
				return []string{"push", "--force", "origin", "main"}
			},
			words: "not a fast-forward",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVault(t)
			before := v.main(t)
			dir := v.clone(t, "ada@acme.example")
			git(t, dir, "", "config", "user.email", "ada@acme.example")
			git(t, dir, "", "config", "user.name", "Ada")
			out, err := tryGit(t, dir, "ada@acme.example", tc.push(t, dir)...)
			if err == nil {
				t.Fatalf("the push succeeded:\n%s", out)
			}
			if !strings.Contains(out, tc.words) {
				t.Errorf("the refusal does not say %q:\n%s", tc.words, out)
			}
			if got := v.main(t); got != before {
				t.Errorf("upstream main moved to %s", got)
			}
			if refs := git(t, v.bare, "", "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
				t.Errorf("upstream refs = %q, want main alone", refs)
			}
		})
	}
}

func TestAnUnidentifiedRequestReachesNothing(t *testing.T) {
	v := newVault(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, v.url+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestAPushedNoteLinkingTheTeamTreeIsForwarded(t *testing.T) {
	v := newVault(t)
	dir := v.clone(t, "ada@acme.example")
	if err := os.MkdirAll(filepath.Join(dir, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	commitAs(t, dir, "ada@acme.example", "projects/trial.md", "the maize trial\n")
	commitAs(t, dir, "ada@acme.example", "diagram.png", "png\n")
	git(t, dir, "ada@acme.example", "push", "--quiet", "origin", "main")

	// The targets are upstream already, so only the tree as it stands after
	// the push, not the pack, can resolve them.
	pushed := commitAs(t, dir, "ada@acme.example", "notes.md",
		"See [[trial]], [[projects/trial#Plots|the plots]], ![[diagram.png]] and [the trial](projects/trial.md).\n")
	git(t, dir, "ada@acme.example", "push", "--quiet", "origin", "main")
	if got := v.main(t); got != pushed {
		t.Errorf("upstream main = %s, want the pushed %s", got, pushed)
	}
}

func TestARenamedNoteWhoseBytesAreUpstreamIsForwarded(t *testing.T) {
	v := newVault(t)
	dir := v.clone(t, "ada@acme.example")
	commitAs(t, dir, "ada@acme.example", "notes.md", "See [[README]].\n")
	git(t, dir, "ada@acme.example", "push", "--quiet", "origin", "main")

	// The pack carries no blob, so the note's bytes are fetched by hash.
	git(t, dir, "", "mv", "notes.md", "renamed.md")
	git(t, dir, "", "-c", "user.name=someone", "-c", "user.email=ada@acme.example", "commit", "--quiet", "-m", "rename")
	pushed := git(t, dir, "", "rev-parse", "HEAD")
	git(t, dir, "ada@acme.example", "push", "--quiet", "origin", "main")
	if got := v.main(t); got != pushed {
		t.Errorf("upstream main = %s, want the pushed %s", got, pushed)
	}
}

// A dead link is a warning, not a refusal: an unattended desk (`cappy
// watch`) pushes whatever was saved, and one bad note must not hold back
// every later edit.
func TestAPushedNoteLinkingOutsideTheTeamTreeLandsWithAWarningNamingNoteAndLink(t *testing.T) {
	for _, link := range []string{
		"[[meetings/2026-10-01 standup]]",
		"[[private/salaries]]",
		"[[nowhere]]",
		"![[meetings/2026-10-01 standup.png]]",
		"[the standup](meetings/2026-10-01%20standup.md)",
	} {
		t.Run(link, func(t *testing.T) {
			t.Parallel()
			v := newVault(t)
			dir := v.clone(t, "ada@acme.example")
			commitAs(t, dir, "ada@acme.example", "notes.md", "From the README.md: "+link+"\n")
			pushed := git(t, dir, "", "rev-parse", "HEAD")
			out, err := tryGit(t, dir, "ada@acme.example", "push", "origin", "main")
			if err != nil {
				t.Fatalf("the push failed: %v\n%s", err, out)
			}
			if !strings.Contains(out, "warning: notes.md: "+link) {
				t.Errorf("the warning does not name notes.md and %s:\n%s", link, out)
			}
			if got := v.main(t); got != pushed {
				t.Errorf("upstream main = %s, want the pushed %s", got, pushed)
			}
		})
	}
}

// countedUpstream answers every session with one advertisement and counts
// the sessions opened.
type countedUpstream struct{ opened int }

func (u *countedUpstream) Open(context.Context, string, string) (gitremote.Session, error) {
	u.opened++
	return gitremote.Session{
		In:   nopWriteCloser{},
		Out:  strings.NewReader("000eversion 2\n0013ls-refs=unborn\n0000"),
		Wait: func() error { return nil },
	}, nil
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(b []byte) (int, error) { return len(b), nil }
func (nopWriteCloser) Close() error                { return nil }

// Upload-pack's version 2 advertisement names no ref, so a fetch's first
// request is answered as held; version 0's lists the refs and is read anew.
func TestProxyHoldsTheVersion2Advertisement(t *testing.T) {
	upstream := &countedUpstream{}
	proxy := gitremote.New(upstream, func(*http.Request) (string, bool) { return "ada@acme.example", true }, slog.New(slog.DiscardHandler))
	refs := func(protocol string) string {
		t.Helper()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/info/refs?service=git-upload-pack", nil)
		request.Header.Set("Git-Protocol", protocol)
		response := httptest.NewRecorder()
		proxy.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("info/refs answered %d", response.Code)
		}
		return response.Body.String()
	}
	first := refs("version=2")
	if again := refs("version=2"); again != first || upstream.opened != 1 {
		t.Fatalf("a second version 2 advertisement opened %d sessions and answered %q, want one and %q", upstream.opened, again, first)
	}
	refs("")
	refs("")
	if upstream.opened != 3 {
		t.Fatalf("version 0's advertisement opened %d sessions in all, want one each", upstream.opened)
	}
}
