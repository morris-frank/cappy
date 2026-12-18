-- What an arrival needs to write a conversation row alone (slice 3, S3.5):
-- the thread its message is in, so the rows of the messages it joins are
-- selected by it rather than by reading every capture of the kind, and the
-- capture key a conversation or library row was drawn from, which those
-- messages are read back by. '' where neither applies; a replay fills both.
ALTER TABLE document ADD COLUMN thread text NOT NULL DEFAULT '';
ALTER TABLE document ADD COLUMN capture text NOT NULL DEFAULT '';
CREATE INDEX document_thread ON document (thread) WHERE thread <> '';
