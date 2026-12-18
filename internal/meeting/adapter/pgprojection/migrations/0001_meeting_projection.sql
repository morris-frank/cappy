-- The meeting projection, slice 1: what the attendee read and domain.Index
-- decide on, per stored meeting document. Derived from the bucket and
-- disposable: `poltergust corpus projection --replay` rebuilds every row.

CREATE TABLE capture (
	content_hash text PRIMARY KEY,
	intake_id    text NOT NULL,
	kind         text NOT NULL
);

-- One row per stored document, displaced and excluded ones included, as the
-- bucket keeps them. The view meeting is the current ones.
CREATE TABLE meeting_document (
	hash        text PRIMARY KEY,
	version     integer NOT NULL,
	date        text NOT NULL,
	occurred_at timestamptz,
	state       text NOT NULL DEFAULT 'displaced' CHECK (state IN ('current', 'displaced', 'excluded')),
	reason      text NOT NULL DEFAULT '',
	projected_at timestamptz NOT NULL DEFAULT now()
);

CREATE VIEW meeting AS SELECT hash, date, occurred_at FROM meeting_document WHERE state = 'current';

-- Capture membership, in the document's order: len(Parts) counts in
-- domain.Index's supersession, so a capture held twice is two rows.
CREATE TABLE meeting_part (
	document     text NOT NULL REFERENCES meeting_document (hash) ON DELETE CASCADE,
	position     integer NOT NULL,
	content_hash text NOT NULL,
	intake_id    text NOT NULL,
	kind         text NOT NULL,
	PRIMARY KEY (document, position)
);
CREATE INDEX meeting_part_content_hash ON meeting_part (content_hash);

-- The participant handles as the source stated them, never a resolved
-- reader: MayRead resolves them through the roster at read time. handle_key
-- is app.HandleKey(handle), the lookup's prefilter.
CREATE TABLE meeting_participant (
	document   text NOT NULL REFERENCES meeting_document (hash) ON DELETE CASCADE,
	position   integer NOT NULL,
	handle     text NOT NULL,
	handle_key text NOT NULL,
	PRIMARY KEY (document, position)
);
CREATE INDEX meeting_participant_handle_key ON meeting_participant (handle_key);

CREATE TABLE meeting_override (
	document text NOT NULL REFERENCES meeting_document (hash) ON DELETE CASCADE,
	hash     text NOT NULL,
	kind     text NOT NULL,
	PRIMARY KEY (document, hash)
);
CREATE INDEX meeting_override_hash ON meeting_override (hash);

-- Every override record the bucket held at the last write, in force or not:
-- which are in force is domain.InForce's, never a column.
CREATE TABLE override_record (
	hash    text PRIMARY KEY,
	kind    text NOT NULL,
	anchors text[] NOT NULL,
	date    text NOT NULL,
	reason  text NOT NULL,
	revokes text NOT NULL
);

-- A writer's change to custody not projected yet (app.ProjectionStore.Pending).
CREATE TABLE projection_pending (
	id        bigserial PRIMARY KEY,
	opened_at timestamptz NOT NULL DEFAULT now(),
	captures  text[] NOT NULL,
	via       text NOT NULL
);
CREATE INDEX projection_pending_captures ON projection_pending USING gin (captures);

CREATE TABLE projection_state (
	singleton   boolean PRIMARY KEY DEFAULT true CHECK (singleton),
	replayed_at timestamptz,
	documents   integer
);
