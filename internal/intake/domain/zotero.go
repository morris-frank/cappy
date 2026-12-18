package domain

import "time"

// ZoteroItem is what a Zotero item is beyond its CSL-JSON, as a fetch read
// it: the item's own data, its tags, its collections by name, its child notes
// and each attachment with the annotations on it. A note or an annotation is
// part of the item and never a capture of its own. Every name is Zotero's.
type ZoteroItem struct {
	// Version is the highest library version among the item and every child
	// recorded here: a child note's edit or a new annotation moves it, though
	// Zotero leaves the item's own version where it was.
	Version          int
	ItemType         string
	Creators         []ZoteroCreator
	Date             string
	DOI              string
	URL              string
	AbstractNote     string
	PublicationTitle string
	Extra            string
	DateModified     time.Time
	Tags             []ZoteroTag
	// Collections are the names of the collections holding the item, as the
	// library named them when the fetch read it.
	Collections []string
	Notes       []ZoteroNote
	Attachments []ZoteroAttachment
	// BestAttachment is the attachment Zotero names the item's best, whose
	// file a capture of a file holds.
	BestAttachment string
}

// ZoteroCreator is a creator in either of Zotero's shapes: a first and last
// name, or Name alone.
type ZoteroCreator struct {
	CreatorType, FirstName, LastName, Name string
}

// ZoteroTag is a tag, and whether Zotero added it rather than a person.
type ZoteroTag struct {
	Tag       string
	Automatic bool
}

// ZoteroNote is a child note, its HTML as Zotero holds it.
type ZoteroNote struct {
	Key          string
	HTML         string
	DateModified time.Time
}

// ZoteroAttachment is one of an item's attachments. MD5 is Zotero's hash of
// its stored file: a lookup key, never the identity, which is the bytes'
// content hash.
type ZoteroAttachment struct {
	Key, Title, ContentType, MD5 string
	Annotations                  []ZoteroAnnotation
}

// ZoteroAnnotation is one annotation made on an attachment.
type ZoteroAnnotation struct {
	Key, Type, Text, Comment, Color, PageLabel string
	DateModified                               time.Time
}
