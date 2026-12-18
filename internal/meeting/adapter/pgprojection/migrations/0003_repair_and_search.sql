-- Repair and search, slice 3. 0002 is the corpus listing's (document).

-- Every bucket object the projection was last written from, by kind
-- ('document', a meetings/store document by its hash; 'override', a
-- meetings/overrides record by its hash) with the digest the bucket's listing
-- reports for it ('' where the writer did not know it). Reconcile compares a
-- listing of keys and digests with this, never the objects' contents.
CREATE TABLE projected_object (
	kind   text NOT NULL CHECK (kind IN ('document', 'override')),
	hash   text NOT NULL,
	digest text NOT NULL DEFAULT '',
	PRIMARY KEY (kind, hash)
);

-- The search index's changes not yet pushed, in the order the writes that
-- made them committed (every write holds the one write lock, so seq order is
-- commit order). The drainer pushes them, the last op per locator winning,
-- and deletes them; a failure keeps them for next_at.
CREATE TABLE search_outbox (
	seq         bigserial PRIMARY KEY,
	locator     text NOT NULL,
	class       text NOT NULL,
	op          text NOT NULL CHECK (op IN ('upsert', 'delete')),
	enqueued_at timestamptz NOT NULL DEFAULT now(),
	attempts    integer NOT NULL DEFAULT 0,
	next_at     timestamptz NOT NULL DEFAULT now(),
	last_error  text NOT NULL DEFAULT ''
);
