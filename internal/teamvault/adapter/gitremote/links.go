package gitremote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/packfile"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/memory"

	"github.com/morris-frank/cappy/internal/teamvault/domain"
)

// mount is where a checkout of the team vault sits under the vault root, as
// cappy keeps it, so a link written from the root still resolves.
const mount = "team"

// deadLinks answers every link, in every note the push changes, that
// resolves nowhere in the team tree as it would stand after the push, by
// domain's rule. The pack holds only what the upstream lacks, so the tree of
// the upstream's main is fetched beside it, without history or blobs: the
// vault's attachments run to hundreds of MB, more than serve holds. A changed
// note the pack lacks — a rename — is then fetched by hash.
func (p *Proxy) deadLinks(ctx context.Context, push Push) ([]Refusal, error) {
	storage := memory.NewStorage()
	if err := packfile.UpdateObjectStorage(storage, bytes.NewReader(push.Pack)); err != nil {
		return []Refusal{{Main, "the pack could not be read: " + err.Error()}}, nil
	}
	if err := p.fetchMain(ctx, storage); err != nil {
		return nil, err
	}
	befores := make([]map[string]plumbing.Hash, len(push.Commands))
	afters := make([]map[string]plumbing.Hash, len(push.Commands))
	var missing []plumbing.Hash
	for i, c := range push.Commands {
		var err error
		if befores[i], err = treeFiles(storage, c.Old); err != nil {
			return nil, err
		}
		if afters[i], err = treeFiles(storage, c.New); err != nil {
			return nil, err
		}
		for name, hash := range afters[i] {
			if changedNote(name, befores[i], afters[i]) && storage.HasEncodedObject(hash) != nil {
				missing = append(missing, hash)
			}
		}
	}
	if err := p.fetchBlobs(ctx, storage, missing); err != nil {
		return nil, err
	}
	var refusals []Refusal
	for i, c := range push.Commands {
		before, after := befores[i], afters[i]
		paths := make([]string, 0, len(after))
		for name := range after {
			paths = append(paths, name)
		}
		sort.Strings(paths)
		tree := domain.NewTree(mount, paths)
		for _, name := range paths {
			if !changedNote(name, before, after) {
				continue
			}
			body, err := blobBytes(storage, after[name])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			for _, r := range tree.Refuse(name, body) {
				refusals = append(refusals, Refusal{c.Ref, r.String() + " resolves nowhere in the team tree"})
			}
		}
	}
	return refusals, nil
}

func changedNote(name string, before, after map[string]plumbing.Hash) bool {
	return strings.EqualFold(path.Ext(name), ".md") && before[name] != after[name]
}

// fetchMain adds the upstream's main to storage: its tip commit and trees,
// no parent and no blob. An upstream with no main adds nothing.
func (p *Proxy) fetchMain(ctx context.Context, storage *memory.Storage) error {
	return p.fetch(ctx, storage, true, func(advertisement []byte) []plumbing.Hash {
		if tip, found := advertised(advertisement, Main); found {
			return []plumbing.Hash{tip}
		}
		return nil
	})
}

// fetchBlobs adds blobs, each reachable from a ref, to storage.
func (p *Proxy) fetchBlobs(ctx context.Context, storage *memory.Storage, blobs []plumbing.Hash) error {
	if len(blobs) == 0 {
		return nil
	}
	return p.fetch(ctx, storage, false, func([]byte) []plumbing.Hash { return blobs })
}

// fetch is a version 0 fetch of what wants answers from the advertisement,
// with no side-band, so the pack follows the NAK raw; shallow asks for the
// wanted commits' trees alone (GitHub's `deepen` and `filter`).
func (p *Proxy) fetch(ctx context.Context, storage *memory.Storage, shallow bool, wants func(advertisement []byte) []plumbing.Hash) error {
	session, err := p.upstream.Open(ctx, uploadPack, "")
	if err != nil {
		return err
	}
	advertisement, err := readSection(session.Out)
	if err != nil {
		_ = session.In.Close()
		return errors.Join(err, session.Wait())
	}
	wanted := wants(advertisement)
	if len(wanted) == 0 {
		_, _ = session.In.Write(flush)
		_ = session.In.Close()
		return session.Wait()
	}
	capabilities := " ofs-delta"
	if shallow {
		capabilities += " shallow filter"
	}
	var request bytes.Buffer
	for _, hash := range wanted {
		request.Write(pkt("want " + hash.String() + capabilities + "\n"))
		capabilities = ""
	}
	if shallow {
		request.Write(pkt("deepen 1\n"))
		request.Write(pkt("filter blob:none\n"))
	}
	request.Write(flush)
	request.Write(pkt("done\n"))
	_, err = session.In.Write(request.Bytes())
	_ = session.In.Close()
	if err == nil && shallow {
		// The shallow commits, to a flush, before the NAK.
		_, err = readSection(session.Out)
	}
	if err == nil {
		var nak []byte
		if nak, err = readPkt(session.Out); err == nil && string(nak) != "NAK\n" {
			err = fmt.Errorf("the upstream answered a fetch with %q", nak)
		}
	}
	if err == nil {
		err = packfile.UpdateObjectStorage(storage, session.Out)
	}
	_, _ = io.Copy(io.Discard, session.Out)
	return errors.Join(err, session.Wait())
}

// advertised is ref's hash in a version 0 advertisement.
func advertised(advertisement []byte, ref string) (plumbing.Hash, bool) {
	reader := bytes.NewReader(advertisement)
	for {
		line, err := readPkt(reader)
		if err != nil || line == nil {
			return plumbing.ZeroHash, false
		}
		text, _, _ := strings.Cut(strings.TrimSuffix(string(line), "\n"), "\x00")
		hash, name, _ := strings.Cut(text, " ")
		if name == ref {
			return plumbing.FromHex(hash)
		}
	}
}

// treeFiles is every file in commit's tree by path, none for the zero hash.
func treeFiles(storage *memory.Storage, commit plumbing.Hash) (map[string]plumbing.Hash, error) {
	files := map[string]plumbing.Hash{}
	if commit.IsZero() {
		return files, nil
	}
	c, err := object.GetCommit(storage, commit)
	if err != nil {
		return nil, fmt.Errorf("commit %s: %w", short(commit), err)
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, fmt.Errorf("commit %s: %w", short(commit), err)
	}
	walker := object.NewTreeWalker(tree, true, nil)
	defer walker.Close()
	for {
		name, entry, err := walker.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("commit %s: %w", short(commit), err)
		}
		if entry.Mode.IsFile() {
			files[name] = entry.Hash
		}
	}
}

func blobBytes(storage *memory.Storage, hash plumbing.Hash) ([]byte, error) {
	blob, err := object.GetBlob(storage, hash)
	if err != nil {
		return nil, err
	}
	r, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	return io.ReadAll(r)
}
