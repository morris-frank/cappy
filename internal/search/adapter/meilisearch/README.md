# The corpus index

The Meilisearch index cappy-corpus's hosted pass keeps in step with the corpus,
behind `$CAPPY_CORPUS_INDEX=meilisearch` (`cmd/cappy-corpus/meili.go`). The
package doc in `meilisearch.go` says what it writes and why it has no read path.

## What a purge leaves behind

`corpus purge --delete`, switched on, removes a purged meeting's passages,
compacts the index and forgets the deletion tasks that name its locator
(`Client.Purge` in `purge.go`). Two places still hold traces afterwards. Both
are written down here, not engineered away:

- **The index's other internal keys.** Compaction rewrites the index's files
  without the deleted documents, but the locator can stay in the index's
  other internal keys, such as its word and filter databases, which
  compaction does not clear. A locator is the meeting's
  document hash (`sha256:…`), or a conversation's source locator, never its
  words. Nothing in cappy reads those structures, and no reader query can
  reach a deleted document through them.
- **Snapshots and backups on the VM's data disk.** Meilisearch snapshots, and
  any disk snapshot or backup of the VM that holds the index, keep purged
  documents whole, text included, until they age out under their own
  retention. A purge does not touch them.

So a purge is complete for every query the index answers, and incomplete for
anyone holding the VM's disk until that retention runs out.
