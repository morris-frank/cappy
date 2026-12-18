// Package zotero mirrors one Zotero group library into cappy's custody, and
// reads only.
//
// The team shares its literature in one Zotero group. The capture takes, per
// item, the file of the item's best attachment as Zotero's storage serves it
// — Zotero's own choice, the parent's links.attachment — with the item's
// CSL-JSON beside it in the sidecar. An item with no stored file is custodied
// as its CSL-JSON alone. What CSL-JSON has no slot for is the item's metadata
// beside it: its data's own fields, its tags, its collections by name, its
// child notes, and each attachment with the annotations made on it. A note or
// an annotation is part of an item and not an item anybody cites, so it is
// never a capture of its own: a changed one brings the item it belongs to
// into the sweep, and what is held is one capture per top-level item, counted
// against Zotero's own items/top.
//
// The endpoints are called by hand over internal/platform/httpx rather than
// through an SDK: the API port is six GETs a test pins, so a write needs a
// method there first. A deletion in Zotero removes nothing here — custody is
// immutable, and what the library no longer holds is still what it held.
// Nor does a deleted note or annotation move anything: Zotero reports a
// deletion only to a /deleted read this port does not make, so the item's
// metadata drops it the next time the item changes.
package zotero

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// The two artifact kinds an item yields.
const (
	// KindAttachment is the file of an item's attachment, as downloaded.
	KindAttachment = "attachment"
	// KindCitation is an item's CSL-JSON, custodied where there is no file.
	KindCitation = "citation"
)

// MediaTypeCSL is CSL-JSON's registered media type.
const MediaTypeCSL = "application/vnd.citationstyles.csl+json"

// API is what the connector asks Zotero, and every method is a GET.
type API interface {
	Items(ctx context.Context, since, start int) (Page, error)
	ItemsByKey(ctx context.Context, keys []string) (Page, error)
	Children(ctx context.Context, key string, start int) (Page, error)
	Collections(ctx context.Context, start int) (Page, error)
	File(ctx context.Context, key string) (io.ReadCloser, error)
	TopKeys(ctx context.Context) ([]string, error)
}

// Item is one citable item in the library.
type Item struct {
	// Key is Zotero's item key, stable across edits.
	Key string
	// Locator names the item under its group, so the store recognises a
	// re-fetch and records a changed file as a second capture beside the first.
	Locator string
	// Association carries the item's CSL-JSON, as Zotero returned it, and its
	// metadata beyond it.
	Association domain.Association
	// Attachment is the item's best attachment with a stored file, and zero
	// where it has none.
	Attachment Attachment
}

// Attachment is the file an item's projection is extracted from.
type Attachment struct {
	Key       string
	MediaType string
	// Name is the key under the media type's extension: the extractor needs
	// a name, and a filename is the uploader's, not a fact about the bytes.
	Name string
	// MD5 is Zotero's hash of the stored file, where Zotero states one: how a
	// pass knows the file is one it holds without downloading it.
	MD5 string
}

// Sweep is what one pass found.
type Sweep struct {
	// Found is how many citable items the changes came to, each handed on.
	Found int
	// Changed is how many items, of every type, Zotero reported modified.
	Changed int
	// Version is the library's Last-Modified-Version when the pass began:
	// the watermark the next pass asks since.
	Version int
}

// Checkpointed is an item as a pass hands it on, with the watermark it earns.
type Checkpointed struct {
	Item
	// Through is a version every change the pass listed up to has been handed
	// on by this item or one before it: once those are kept, a next pass may
	// ask since Through and skip nothing. The last item's is the sweep's
	// Version.
	Through int
}

// childReaders is how many items' children are read from Zotero at once. A
// bulk import of ~3,640 items read them one at a time at ~2.4 s an item, close
// to the hosted job's three hours; four keeps well inside what Zotero serves
// one key, and a 429 or a Backoff from it holds every reader (Client.get).
const childReaders = 4

// Connector reads one group library.
type Connector struct {
	api   API
	group string
}

// New returns a Connector over api, for the group it reads.
func New(api API, group string) *Connector { return &Connector{api: api, group: group} }

// item is the part of an item the sweep reads.
type item struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
	Links   struct {
		Alternate struct {
			Href string `json:"href"`
		} `json:"alternate"`
		Attachment *struct {
			Href           string `json:"href"`
			AttachmentType string `json:"attachmentType"`
		} `json:"attachment"`
		Enclosure *struct {
			Type string `json:"type"`
		} `json:"enclosure"`
	} `json:"links"`
	CSLJSON json.RawMessage `json:"csljson"`
	Data    struct {
		ItemType   string `json:"itemType"`
		ParentItem string `json:"parentItem"`
		Title      string `json:"title"`
		// DateAdded is a fact the listing's data gives that its CSL-JSON
		// does not; so is everything below it.
		DateAdded        time.Time `json:"dateAdded"`
		DateModified     time.Time `json:"dateModified"`
		Date             string    `json:"date"`
		DOI              string    `json:"DOI"`
		URL              string    `json:"url"`
		AbstractNote     string    `json:"abstractNote"`
		PublicationTitle string    `json:"publicationTitle"`
		Extra            string    `json:"extra"`
		Creators         []struct {
			CreatorType string `json:"creatorType"`
			FirstName   string `json:"firstName"`
			LastName    string `json:"lastName"`
			Name        string `json:"name"`
		} `json:"creators"`
		Tags []struct {
			Tag  string `json:"tag"`
			Type int    `json:"type"`
		} `json:"tags"`
		Collections []string `json:"collections"`
		// Note is a note's HTML.
		Note string `json:"note"`
		// ContentType and MD5 are an attachment's stored file's.
		ContentType string `json:"contentType"`
		MD5         string `json:"md5"`
		// LinkMode linked_url is a link with no file; see annotatable.
		LinkMode string `json:"linkMode"`
		// The annotation's fields, an annotation alone carrying them.
		AnnotationType      string `json:"annotationType"`
		AnnotationText      string `json:"annotationText"`
		AnnotationComment   string `json:"annotationComment"`
		AnnotationColor     string `json:"annotationColor"`
		AnnotationPageLabel string `json:"annotationPageLabel"`
		AnnotationSortIndex string `json:"annotationSortIndex"`
	} `json:"data"`
}

// Collect finds every item modified after version since, or every item when
// since is zero, and hands each to keep with its metadata, stopping at the
// first error either returns.
//
// A file added to an item does not move the item's own version, so a changed
// attachment brings its parent into the sweep: the parent is what is cited.
// So does a changed note, and a changed annotation brings the item whose
// attachment it was made on. The version is the first page's, so an edit
// made while the pass pages is asked for again by the next.
//
// Items are handed on in the order of the oldest change that brings each in,
// each with the watermark it earns, so a pass cut short — the hosted job's
// timeout — keeps what it kept: watermarking only a completed pass made a
// bulk import too long for one pass fail every pass after it. The listing is
// read whole first, being a page a hundred items; children are read
// childReaders items ahead of keep.
func (c *Connector) Collect(ctx context.Context, since int, keep func(context.Context, Checkpointed) error) (Sweep, error) {
	changed, version, err := c.changedSince(ctx, since)
	if err != nil {
		return Sweep{}, err
	}
	sorted := sortChanged(changed)
	tops, err := c.resolve(ctx, sorted)
	if err != nil {
		return Sweep{}, err
	}
	sweep := Sweep{Found: len(tops), Changed: len(changed), Version: version}
	through := checkpoints(tops, sorted.claims, since, version)
	return sweep, c.build(ctx, tops, through, c.childrenSource(since, changed), keep)
}

// checkpoints is the watermark each of tops earns, tops in the order of
// their claims: a change not yet handed on is one claiming a later item, so
// at least the next item's claim, and the version just below it is one every
// change up to has been. Never past the sweep's version, which an edit made
// while the pass paged may have outrun, and never behind since.
func checkpoints(tops []item, claims map[string]int, since, version int) []int {
	through := make([]int, len(tops))
	for i := range tops {
		through[i] = version
		if i+1 < len(tops) {
			through[i] = max(since, min(version, claims[tops[i+1].Key]-1))
		}
	}
	return through
}

// changedSince pages the listing of every item modified after since, and
// the version it reports is the first page's. A page Zotero answers not
// modified ends the pass with nothing changed.
func (c *Connector) changedSince(ctx context.Context, since int) ([]item, int, error) {
	var changed []item
	version := 0
	for start := 0; ; {
		page, err := c.api.Items(ctx, since, start)
		if err != nil {
			return nil, 0, err
		}
		if start == 0 {
			version = page.Version
		}
		if page.NotModified {
			return nil, version, nil
		}
		for _, raw := range page.Items {
			decoded, err := decode(raw)
			if err != nil {
				return nil, 0, err
			}
			changed = append(changed, decoded)
		}
		start += len(page.Items)
		if len(page.Items) == 0 || start >= page.Total {
			return changed, version, nil
		}
	}
}

// sorted is a changed listing split by what each changed item brings into
// the sweep.
type sorted struct {
	// tops are the changed items cited as themselves.
	tops []item
	// seen are the tops' keys, which need no asking for.
	seen map[string]bool
	// parents are the keys of the items a changed child belongs to.
	parents []string
	// attachments are the keys of annotations' attachments the listing did
	// not hold, each naming its item once asked for.
	attachments []string
	// claims is, per item the sweep cites, the oldest version among the
	// changes that bring it in: what orders the pass and its watermarks.
	claims map[string]int
	// pending is, per attachment in attachments, the oldest version among
	// its annotations: a claim on its item, once that is known.
	pending map[string]int
}

// claim records version against key where it is the oldest seen.
func claim(claims map[string]int, key string, version int) {
	if held, ok := claims[key]; !ok || version < held {
		claims[key] = version
	}
}

// sortChanged decides, for each changed item, whether it is cited itself or
// brings in the item it belongs to.
func sortChanged(changed []item) sorted {
	listed := map[string]item{}
	for _, it := range changed {
		listed[it.Key] = it
	}
	s := sorted{seen: map[string]bool{}, claims: map[string]int{}, pending: map[string]int{}}
	for _, it := range changed {
		switch it.Data.ItemType {
		case "annotation":
			// An annotation hangs off an attachment, which hangs off the item.
			if attachment, ok := listed[it.Data.ParentItem]; ok {
				s.parents = append(s.parents, owner(attachment))
				claim(s.claims, owner(attachment), it.Version)
			} else if it.Data.ParentItem != "" {
				s.attachments = append(s.attachments, it.Data.ParentItem)
				claim(s.pending, it.Data.ParentItem, it.Version)
			}
		case "note":
			// A standalone note is nobody's metadata, and nothing to cite.
			if it.Data.ParentItem != "" {
				s.parents = append(s.parents, it.Data.ParentItem)
				claim(s.claims, it.Data.ParentItem, it.Version)
			}
		case "attachment":
			switch {
			case it.Data.ParentItem != "":
				s.parents = append(s.parents, it.Data.ParentItem)
				claim(s.claims, it.Data.ParentItem, it.Version)
			case it.Links.Enclosure != nil:
				s.seen[it.Key] = true
				s.tops = append(s.tops, it)
				claim(s.claims, it.Key, it.Version)
			}
			// A standalone attachment with no stored file is a name and
			// nothing else, and there is nothing to cite.
		default:
			s.seen[it.Key] = true
			s.tops = append(s.tops, it)
			claim(s.claims, it.Key, it.Version)
		}
	}
	return s
}

// resolve asks Zotero by key for the items s names but does not hold, and is
// every top-level item the sweep cites, oldest claim first.
func (c *Connector) resolve(ctx context.Context, s sorted) ([]item, error) {
	// An annotation's attachment the listing did not hold names the item.
	held, err := c.byKey(ctx, unique(s.attachments, nil))
	if err != nil {
		return nil, err
	}
	parents := s.parents
	for _, attachment := range held {
		parents = append(parents, owner(attachment))
		claim(s.claims, owner(attachment), s.pending[attachment.Key])
	}
	// A parent deleted since its child changed is simply absent, and so is
	// its claim: nothing is left to hand on for it.
	fetched, err := c.byKey(ctx, unique(parents, s.seen))
	if err != nil {
		return nil, err
	}
	tops := append(s.tops, fetched...)
	slices.SortStableFunc(tops, func(a, b item) int { return cmp.Compare(s.claims[a.Key], s.claims[b.Key]) })
	return tops, nil
}

// childrenSource decides where an item's children are read from: the
// changed listing where it is the whole library, else Zotero, asked.
func (c *Connector) childrenSource(since int, changed []item) func(context.Context, string) ([]item, error) {
	if since != 0 {
		return c.askChildren
	}
	// A full listing already holds every child of every item.
	index := map[string][]item{}
	for _, it := range changed {
		if it.Data.ParentItem != "" {
			index[it.Data.ParentItem] = append(index[it.Data.ParentItem], it)
		}
	}
	return func(_ context.Context, key string) ([]item, error) { return index[key], nil }
}

// build hands keep each top-level item with its metadata, in order, the
// metadata of the next childReaders read meanwhile, and the library's
// collections read at most once across them all.
func (c *Connector) build(ctx context.Context, tops []item, through []int, children func(context.Context, string) ([]item, error), keep func(context.Context, Checkpointed) error) error {
	type built struct {
		meta *domain.ZoteroItem
		err  error
	}
	var readers sync.WaitGroup
	defer readers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	collections := &collectionNames{api: c.api}
	results := make([]chan built, len(tops))
	for i := range results {
		results[i] = make(chan built, 1)
	}
	// A slot is held from an item's read until keep is handed it, so the
	// readers never run more than childReaders items ahead.
	slots := make(chan struct{}, childReaders)
	readers.Go(func() {
		for i, top := range tops {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			readers.Go(func() {
				meta, err := c.metadata(ctx, top, children, collections)
				results[i] <- built{meta, err}
			})
		}
	})
	for i, top := range tops {
		var b built
		select {
		case b = <-results[i]:
		case <-ctx.Done():
			return ctx.Err()
		}
		<-slots
		if b.err != nil {
			return b.err
		}
		if err := keep(ctx, Checkpointed{Item: c.found(top, b.meta), Through: through[i]}); err != nil {
			return err
		}
	}
	return nil
}

// annotatable is whether Zotero answers children for it: any item but an
// attachment, and of attachments a stored PDF, EPUB or snapshot. Zotero
// refuses the rest (an image, a linked URL) with HTTP 400.
func annotatable(it item) bool {
	if it.Data.ItemType != "attachment" {
		return true
	}
	switch it.Data.ContentType {
	case "application/pdf", "application/epub+zip", "text/html":
		return it.Data.LinkMode != "linked_url"
	}
	return false
}

// owner is the item an attachment belongs to: its parent, or itself where
// it stands alone.
func owner(attachment item) string {
	if attachment.Data.ParentItem != "" {
		return attachment.Data.ParentItem
	}
	return attachment.Key
}

// unique is keys once each, in order, leaving out those already seen.
func unique(keys []string, seen map[string]bool) []string {
	var out []string
	once := map[string]bool{}
	for _, key := range keys {
		if !seen[key] && !once[key] {
			once[key] = true
			out = append(out, key)
		}
	}
	return out
}

// byKey asks for the named items, keysPerRequest at a time.
func (c *Connector) byKey(ctx context.Context, keys []string) ([]item, error) {
	var out []item
	for len(keys) > 0 {
		batch := keys[:min(keysPerRequest, len(keys))]
		keys = keys[len(batch):]
		page, err := c.api.ItemsByKey(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Items {
			decoded, err := decode(raw)
			if err != nil {
				return nil, err
			}
			out = append(out, decoded)
		}
	}
	return out, nil
}

// askChildren reads every child of one item from Zotero, page by page.
func (c *Connector) askChildren(ctx context.Context, key string) ([]item, error) {
	var out []item
	for start := 0; ; {
		page, err := c.api.Children(ctx, key, start)
		if err != nil {
			return nil, err
		}
		for _, raw := range page.Items {
			decoded, err := decode(raw)
			if err != nil {
				return nil, err
			}
			out = append(out, decoded)
		}
		start += len(page.Items)
		if len(page.Items) == 0 || start >= page.Total {
			return out, nil
		}
	}
}

// collectionNames reads the library's collections once, the first time an
// item names one, however many readers ask.
type collectionNames struct {
	api   API
	mu    sync.Mutex
	names map[string]string
}

func (n *collectionNames) of(ctx context.Context, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.names == nil {
		n.names = map[string]string{}
		for start := 0; ; {
			page, err := n.api.Collections(ctx, start)
			if err != nil {
				return nil, err
			}
			for _, raw := range page.Items {
				var collection struct {
					Key  string `json:"key"`
					Data struct {
						Name string `json:"name"`
					} `json:"data"`
				}
				if err := json.Unmarshal(raw, &collection); err != nil {
					return nil, fmt.Errorf("zotero: decode collection: %w", err)
				}
				n.names[collection.Key] = collection.Data.Name
			}
			start += len(page.Items)
			if len(page.Items) == 0 || start >= page.Total {
				break
			}
		}
	}
	var out []string
	for _, key := range keys {
		// A collection deleted since the item was filed in it names nothing.
		if name := n.names[key]; name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

// metadata is a top-level item's data, its notes, and each attachment with
// the annotations on it; a standalone attachment is its own one attachment.
func (c *Connector) metadata(ctx context.Context, it item, children func(context.Context, string) ([]item, error), collections *collectionNames) (*domain.ZoteroItem, error) {
	d := it.Data
	meta := &domain.ZoteroItem{
		Version: it.Version, ItemType: d.ItemType, Date: d.Date, DOI: d.DOI, URL: d.URL,
		AbstractNote: d.AbstractNote, PublicationTitle: d.PublicationTitle, Extra: d.Extra, DateModified: d.DateModified,
	}
	for _, creator := range d.Creators {
		meta.Creators = append(meta.Creators, domain.ZoteroCreator{
			CreatorType: creator.CreatorType, FirstName: creator.FirstName, LastName: creator.LastName, Name: creator.Name,
		})
	}
	for _, tag := range d.Tags {
		meta.Tags = append(meta.Tags, domain.ZoteroTag{Tag: tag.Tag, Automatic: tag.Type == 1})
	}
	names, err := collections.of(ctx, d.Collections)
	if err != nil {
		return nil, err
	}
	meta.Collections = names

	var kids []item
	if annotatable(it) {
		if kids, err = children(ctx, it.Key); err != nil {
			return nil, err
		}
	}
	if d.ItemType == "attachment" {
		attachment, version := attachmentOf(it, kids)
		meta.Attachments, meta.Version = []domain.ZoteroAttachment{attachment}, max(meta.Version, version)
		return meta, nil
	}
	slices.SortStableFunc(kids, func(a, b item) int {
		return cmp.Or(a.Data.DateAdded.Compare(b.Data.DateAdded), strings.Compare(a.Key, b.Key))
	})
	for _, kid := range kids {
		meta.Version = max(meta.Version, kid.Version)
		switch kid.Data.ItemType {
		case "note":
			meta.Notes = append(meta.Notes, domain.ZoteroNote{Key: kid.Key, HTML: kid.Data.Note, DateModified: kid.Data.DateModified})
		case "attachment":
			var annotations []item
			if annotatable(kid) {
				if annotations, err = children(ctx, kid.Key); err != nil {
					return nil, err
				}
			}
			attachment, version := attachmentOf(kid, annotations)
			meta.Attachments, meta.Version = append(meta.Attachments, attachment), max(meta.Version, version)
		}
	}
	return meta, nil
}

// attachmentOf is an attachment with the annotations among its children, in
// Zotero's reading order, and the highest version among them all.
func attachmentOf(it item, children []item) (domain.ZoteroAttachment, int) {
	attachment := domain.ZoteroAttachment{Key: it.Key, Title: it.Data.Title, ContentType: it.Data.ContentType, MD5: it.Data.MD5}
	version := it.Version
	var annotations []item
	for _, kid := range children {
		if kid.Data.ItemType == "annotation" {
			annotations = append(annotations, kid)
		}
	}
	slices.SortStableFunc(annotations, func(a, b item) int {
		return cmp.Or(strings.Compare(a.Data.AnnotationSortIndex, b.Data.AnnotationSortIndex), strings.Compare(a.Key, b.Key))
	})
	for _, a := range annotations {
		version = max(version, a.Version)
		attachment.Annotations = append(attachment.Annotations, domain.ZoteroAnnotation{
			Key: a.Key, Type: a.Data.AnnotationType, Text: a.Data.AnnotationText, Comment: a.Data.AnnotationComment,
			Color: a.Data.AnnotationColor, PageLabel: a.Data.AnnotationPageLabel, DateModified: a.Data.DateModified,
		})
	}
	return attachment, version
}

// Open downloads an item's attachment. The caller closes it.
func (c *Connector) Open(ctx context.Context, it Item) (io.ReadCloser, error) {
	return c.api.File(ctx, it.Attachment.Key)
}

// TopLevel is the key of every top-level item in the library: Zotero's own
// count of what the capture holds one of each.
func (c *Connector) TopLevel(ctx context.Context) ([]string, error) {
	return c.api.TopKeys(ctx)
}

// Annotations answers which of keys Zotero holds as annotations. A key Zotero
// no longer holds is not one: what the library deleted is still what it held.
func (c *Connector) Annotations(ctx context.Context, keys []string) ([]string, error) {
	items, err := c.byKey(ctx, keys)
	if err != nil {
		return nil, err
	}
	var annotations []string
	for _, it := range items {
		if it.Data.ItemType == "annotation" {
			annotations = append(annotations, it.Key)
		}
	}
	return annotations, nil
}

// KeyOf is the item key a capture's locator names, and false for a locator
// under any other group.
func (c *Connector) KeyOf(locator string) (string, bool) {
	key, ok := strings.CutPrefix(locator, c.locator(""))
	if !ok || key == "" || strings.Contains(key, "/") {
		return "", false
	}
	return key, true
}

func (c *Connector) locator(key string) string {
	return "zotero/groups/" + c.group + "/items/" + key
}

func (c *Connector) found(it item, meta *domain.ZoteroItem) Item {
	out := Item{
		Key:     it.Key,
		Locator: c.locator(it.Key),
		Association: domain.Association{
			Title:     it.Data.Title,
			SourceURL: it.Links.Alternate.Href,
			Citation:  it.CSLJSON,
			AddedAt:   it.Data.DateAdded,
			Zotero:    meta,
		},
	}
	switch {
	case it.Links.Attachment != nil:
		out.Attachment = attachment(path.Base(it.Links.Attachment.Href), it.Links.Attachment.AttachmentType)
	case it.Data.ItemType == "attachment" && it.Links.Enclosure != nil:
		out.Attachment = attachment(it.Key, it.Links.Enclosure.Type)
	}
	meta.BestAttachment = out.Attachment.Key
	for _, a := range meta.Attachments {
		if a.Key == out.Attachment.Key {
			out.Attachment.MD5 = a.MD5
		}
	}
	return out
}

// extensions are the formats the extractor converts, named as it needs them.
var extensions = map[string]string{
	"application/pdf": ".pdf",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
}

func attachment(key, mediaType string) Attachment {
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return Attachment{Key: key, MediaType: mediaType, Name: key + extensions[mediaType]}
}

func decode(raw json.RawMessage) (item, error) {
	var it item
	if err := json.Unmarshal(raw, &it); err != nil {
		return item{}, fmt.Errorf("zotero: decode item: %w", err)
	}
	if it.Key == "" {
		return item{}, fmt.Errorf("zotero: an item without a key")
	}
	return it, nil
}
