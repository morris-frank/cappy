package gitremote

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/packfile"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/memory"
)

// Main is the one ref the team vault takes a push to.
const Main = "refs/heads/main"

var flush = []byte("0000")

// Command is one ref update a push asks for.
type Command struct {
	Old, New plumbing.Hash
	Ref      string
}

// Push is a receive-pack request as the client sent it: its commands, the
// capabilities it asked for, and its pack.
type Push struct {
	Commands     []Command
	Capabilities []string
	Pack         []byte
}

// Refusal is why one ref's update is not forwarded.
type Refusal struct {
	Ref    string
	Reason string
}

// Refuse answers every reason push may not reach the upstream as caller's,
// none when it may: a ref but main, a deletion, a commit caller did not
// author, or an update of main that is not a fast-forward. The fast-forward
// is judged from the pack alone: main's tip must be reached from the new tip
// through the commits pushed, so a history that joins main only through a
// commit the upstream already holds elsewhere is refused, never guessed at.
//
// The old tip is the client's word; the upstream's receive-pack refuses it
// unless it is still main's, so checking ancestry against it is checking
// against main.
func Refuse(push Push, caller string) []Refusal {
	var refusals []Refusal
	var mains []Command
	for _, c := range push.Commands {
		switch {
		case c.Ref != Main:
			refusals = append(refusals, Refusal{c.Ref, "only main is pushed to the team vault, not " + strings.TrimPrefix(c.Ref, "refs/heads/")})
		case c.New.IsZero():
			refusals = append(refusals, Refusal{c.Ref, "main is never deleted"})
		default:
			mains = append(mains, c)
		}
	}
	if len(mains) == 0 {
		return refusals
	}
	commits, err := packCommits(push.Pack)
	if err != nil {
		return append(refusals, Refusal{Main, "the pack could not be read: " + err.Error()})
	}
	for _, hash := range sortedHashes(commits) {
		author := strings.ToLower(strings.TrimSpace(commits[hash].Author.Email))
		if author != strings.ToLower(caller) {
			refusals = append(refusals, Refusal{Main, fmt.Sprintf(
				"commit %s is authored by %s, and %s pushes only their own", short(hash), author, caller)})
		}
	}
	for _, c := range mains {
		if !c.Old.IsZero() && !reaches(commits, c.New, c.Old) {
			refusals = append(refusals, Refusal{Main, fmt.Sprintf(
				"%s is not a fast-forward of main at %s", short(c.New), short(c.Old))})
		}
	}
	return refusals
}

// packCommits reads every commit in a self-contained pack.
func packCommits(pack []byte) (map[plumbing.Hash]*object.Commit, error) {
	commits := map[plumbing.Hash]*object.Commit{}
	if len(pack) == 0 {
		return commits, nil
	}
	storage := memory.NewStorage()
	if err := packfile.UpdateObjectStorage(storage, bytes.NewReader(pack)); err != nil {
		return nil, err
	}
	iter, err := storage.IterEncodedObjects(plumbing.CommitObject)
	if err != nil {
		return nil, err
	}
	err = iter.ForEach(func(o plumbing.EncodedObject) error {
		commit, err := object.DecodeCommit(storage, o)
		if err != nil {
			return err
		}
		commits[commit.Hash] = commit
		return nil
	})
	return commits, err
}

// reaches answers whether target is from or an ancestor of it through the
// commits pushed.
func reaches(commits map[plumbing.Hash]*object.Commit, from, target plumbing.Hash) bool {
	seen := map[plumbing.Hash]bool{}
	queue := []plumbing.Hash{from}
	for len(queue) > 0 {
		hash := queue[0]
		queue = queue[1:]
		if hash == target {
			return true
		}
		commit, pushed := commits[hash]
		if seen[hash] || !pushed {
			continue
		}
		seen[hash] = true
		queue = append(queue, commit.ParentHashes...)
	}
	return false
}

func sortedHashes(commits map[plumbing.Hash]*object.Commit) []plumbing.Hash {
	hashes := make([]plumbing.Hash, 0, len(commits))
	for hash := range commits {
		hashes = append(hashes, hash)
	}
	slices.SortFunc(hashes, func(a, b plumbing.Hash) int { return strings.Compare(a.String(), b.String()) })
	return hashes
}

func short(hash plumbing.Hash) string { return hash.String()[:7] }

// parsePush reads a receive-pack request: commands to a flush, the first
// carrying the capabilities; push options to a second flush when asked for;
// and the pack. A signed push is refused, because nothing here verifies one.
func parsePush(body []byte) (Push, error) {
	reader := bytes.NewReader(body)
	var push Push
	for {
		line, err := readPkt(reader)
		if err != nil {
			return Push{}, fmt.Errorf("the push's commands: %w", err)
		}
		if line == nil {
			break
		}
		text := strings.TrimSuffix(string(line), "\n")
		if strings.HasPrefix(text, "shallow ") {
			continue
		}
		if strings.HasPrefix(text, "push-cert") {
			return Push{}, errors.New("a signed push is not taken by the team vault")
		}
		text, caps, _ := strings.Cut(text, "\x00")
		if push.Commands == nil {
			push.Capabilities = strings.Fields(caps)
		}
		fields := strings.Fields(text)
		if len(fields) != 3 {
			return Push{}, fmt.Errorf("a malformed command %q", text)
		}
		old, okOld := plumbing.FromHex(fields[0])
		updated, okNew := plumbing.FromHex(fields[1])
		if !okOld || !okNew {
			return Push{}, fmt.Errorf("a malformed command %q", text)
		}
		push.Commands = append(push.Commands, Command{Old: old, New: updated, Ref: fields[2]})
	}
	if slices.Contains(push.Capabilities, "push-options") {
		for {
			line, err := readPkt(reader)
			if err != nil {
				return Push{}, fmt.Errorf("the push's options: %w", err)
			}
			if line == nil {
				break
			}
		}
	}
	pack, err := io.ReadAll(reader)
	if err != nil {
		return Push{}, err
	}
	push.Pack = pack
	return push, nil
}

// refusal is receive-pack's answer refusing the whole push: each reason on
// the side-band's message channel, as `remote: error: …`, and a report
// marking every ref rejected, refused or not, because none was forwarded.
func refusal(push Push, refusals []Refusal) []byte {
	reasons := map[string]string{}
	for _, r := range refusals {
		if _, held := reasons[r.Ref]; !held {
			reasons[r.Ref] = r.Reason
		}
	}
	var report bytes.Buffer
	report.Write(pkt("unpack ok\n"))
	for _, c := range push.Commands {
		reason, refused := reasons[c.Ref]
		if !refused {
			reason = "refused with the rest of the push"
		}
		report.Write(pkt("ng " + c.Ref + " " + reason + "\n"))
	}
	report.Write(flush)

	if !slices.Contains(push.Capabilities, "side-band-64k") && !slices.Contains(push.Capabilities, "side-band") {
		return report.Bytes()
	}
	var out bytes.Buffer
	for _, r := range refusals {
		out.Write(pkt("\x02error: " + r.Reason + "\n"))
	}
	out.Write(pkt("\x01" + report.String()))
	out.Write(flush)
	return out.Bytes()
}

// warning is each of warnings as a `remote: warning:` line, on the progress
// band ahead of the upstream's own report; a client without a side band sees
// none.
func warning(push Push, warnings []Refusal) []byte {
	if !slices.Contains(push.Capabilities, "side-band-64k") && !slices.Contains(push.Capabilities, "side-band") {
		return nil
	}
	var out bytes.Buffer
	for _, w := range warnings {
		out.Write(pkt("\x02warning: " + w.Reason + "\n"))
	}
	return out.Bytes()
}

// withCapability adds capability to the first line of a version 0
// advertisement, which is where every capability is.
func withCapability(advertisement []byte, capability string) []byte {
	reader := bytes.NewReader(advertisement)
	first, err := readPkt(reader)
	if err != nil || first == nil || !bytes.Contains(first, []byte{0}) {
		return advertisement
	}
	rest, _ := io.ReadAll(reader)
	line := strings.TrimSuffix(string(first), "\n") + " " + capability + "\n"
	return append(pkt(line), rest...)
}

// readSection reads pkt-lines through the next flush and answers them as
// they were sent, the flush included.
func readSection(r io.Reader) ([]byte, error) {
	var section bytes.Buffer
	// Unbuffered: whatever follows the flush is the response's, not ours.
	reader := io.TeeReader(r, &section)
	for {
		line, err := readPkt(reader)
		if err != nil {
			return nil, fmt.Errorf("the upstream's advertisement: %w", err)
		}
		if line == nil {
			return section.Bytes(), nil
		}
	}
}

// readPkt reads one pkt-line's payload, nil at a flush.
func readPkt(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	size, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil {
		return nil, fmt.Errorf("a malformed pkt-line length %q", head)
	}
	switch {
	case size == 0:
		return nil, nil
	case size < 4:
		return nil, fmt.Errorf("an unexpected pkt-line %04x", size)
	}
	payload := make([]byte, size-4)
	_, err = io.ReadFull(r, payload)
	return payload, err
}

func pkt(payload string) []byte {
	return fmt.Appendf(nil, "%04x%s", len(payload)+4, payload)
}
