package gitremote

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// GitHub's published ed25519 host key, pinned: a deploy key that can write
// the vault is offered to nobody else. Rotated by GitHub, this line changes.
const gitHubHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

// SSH is the upstream over git's SSH transport, authenticated by one
// private key, in Go rather than by running ssh and git: the hosted image is
// distroless and has neither, and a session is one exec on one channel.
type SSH struct {
	addr   string
	repo   string
	config *ssh.ClientConfig
}

// GitHub is repo ("Acme/vault.git") on github.com, reached with the
// deploy key privateKey, an OpenSSH or PEM private key.
func GitHub(repo string, privateKey []byte) (*SSH, error) {
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(gitHubHostKey))
	if err != nil {
		return nil, err
	}
	return NewSSH("github.com:22", "git", repo, privateKey, hostKey)
}

// NewSSH is repo at addr as user, the server known by hostKey alone.
func NewSSH(addr, user, repo string, privateKey []byte, hostKey ssh.PublicKey) (*SSH, error) {
	if repo == "" || strings.ContainsAny(repo, "'\\") {
		return nil, fmt.Errorf("gitremote: %q is not a repository path", repo)
	}
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("gitremote: the deploy key: %w", err)
	}
	return &SSH{addr: addr, repo: repo, config: &ssh.ClientConfig{
		User:              user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback:   ssh.FixedHostKey(hostKey),
		HostKeyAlgorithms: []string{hostKey.Type()},
		Timeout:           10 * time.Second,
	}}, nil
}

// Open is one connection and one session: service exec'd on the repository,
// as git's own ssh transport does, ended by Wait or by ctx.
func (u *SSH) Open(ctx context.Context, service, protocol string) (Session, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", u.addr)
	if err != nil {
		return Session{}, fmt.Errorf("gitremote: dial %s: %w", u.addr, err)
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, u.addr, u.config)
	if err != nil {
		_ = conn.Close()
		return Session{}, fmt.Errorf("gitremote: ssh handshake with %s: %w", u.addr, err)
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	fail := func(err error) (Session, error) {
		_ = client.Close()
		return Session{}, fmt.Errorf("gitremote: %s: %w", service, err)
	}
	session, err := client.NewSession()
	if err != nil {
		return fail(err)
	}
	if protocol != "" {
		// A server declining the variable answers version 0, which every
		// client reads; git's own transport sends it the same way.
		_ = session.Setenv("GIT_PROTOCOL", protocol)
	}
	in, err := session.StdinPipe()
	if err != nil {
		return fail(err)
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	var stderr bytes.Buffer
	session.Stderr = &stderr
	if err := session.Start(service + " '" + u.repo + "'"); err != nil {
		return fail(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	return Session{In: in, Out: out, Wait: func() error {
		defer stop()
		err := session.Wait()
		_ = client.Close()
		if err != nil {
			return fmt.Errorf("gitremote: %s: %w: %s", service, err, strings.TrimSpace(stderr.String()))
		}
		return nil
	}}, nil
}

var _ Upstream = (*SSH)(nil)
