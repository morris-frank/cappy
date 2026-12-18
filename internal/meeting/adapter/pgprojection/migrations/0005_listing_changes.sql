-- The listing's changes since a version (Store.Changes), so serve catches its
-- copy up by the rows a write touched rather than reading every row again.
-- version is listing_state's as of the write that last put the row; a
-- removed row leaves its locator here at the write's version. A replay
-- clears these and moves whole_since, so a copy older than the replay is
-- read whole: the tombstones never outgrow one replay's worth of removals.
ALTER TABLE document ADD COLUMN version bigint NOT NULL DEFAULT 0;
CREATE INDEX document_version ON document (version);

CREATE TABLE document_removed (
	locator text PRIMARY KEY,
	version bigint NOT NULL
);

ALTER TABLE listing_state ADD COLUMN whole_since bigint NOT NULL DEFAULT 0;
