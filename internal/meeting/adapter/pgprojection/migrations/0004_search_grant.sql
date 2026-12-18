-- The roster digest the search index's grants were last checked against
-- (Store.Regrant): a roster change owes every searchable document a
-- regrant check, which the index answers without a model call.
CREATE TABLE search_grant (
	singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
	digest    text NOT NULL
);
