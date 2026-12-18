-- The corpus listing, slice 2: one row per corpus item of every source, the
-- fields the listing orders, filters and prefilters access on as columns,
-- and the rest as the item serve draws (item) and its words (body). Derived
-- from the bucket and disposable: `poltergust corpus projection --replay`
-- rebuilds every row.
--
-- class: 'meeting' a current meeting, 'conversation' a Slack, HubSpot or
-- other conversation capture, 'library' a document kind libraryRows serves,
-- 'capture' a held capture custody lists (never a listing row).
-- date is the listing's own (corpusapp Entry.Date), '' undated, which the
-- listing orders last. handle_keys are app.HandleKey of every participant
-- handle, the access prefilter; MayRead over item's participants decides.
-- inputs are the content hashes of the captures it holds, what an arrival
-- or a purge selects the rows it touches by.
CREATE TABLE document (
	locator      text PRIMARY KEY,
	class        text NOT NULL CHECK (class IN ('meeting', 'conversation', 'library', 'capture')),
	kind         text NOT NULL,
	date         text NOT NULL DEFAULT '',
	title        text NOT NULL DEFAULT '',
	handle_keys  text[] NOT NULL DEFAULT '{}',
	inputs       text[] NOT NULL DEFAULT '{}',
	item         jsonb NOT NULL,
	body         text NOT NULL DEFAULT '',
	provenance   jsonb NOT NULL DEFAULT '{}',
	projected_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX document_listing ON document (date DESC, locator) WHERE class <> 'capture';
CREATE INDEX document_class_kind ON document (class, kind);
CREATE INDEX document_handle_keys ON document USING gin (handle_keys);
CREATE INDEX document_inputs ON document USING gin (inputs);

-- version moves on every write to document, so serve keys what it caches
-- per page on it; replayed_at is null until a replay loaded every source,
-- which leaves the listing uncertain and its reads failing closed.
CREATE TABLE listing_state (
	singleton   boolean PRIMARY KEY DEFAULT true CHECK (singleton),
	version     bigint NOT NULL DEFAULT 0,
	replayed_at timestamptz,
	documents   integer
);
INSERT INTO listing_state DEFAULT VALUES;
