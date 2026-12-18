-- state_5.sqlite's threads table as Codex 0.156.1 writes it, trimmed to the
-- columns before its first migration plus three it added, and its rows for
-- testdata/agentsession's codex-oldest and codex-newest rollouts, scrubbed by
-- that directory's README's rules. The newest's git columns are NULL because
-- its cwd was no repository.
CREATE TABLE threads (
    id TEXT PRIMARY KEY,
    rollout_path TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    source TEXT NOT NULL,
    model_provider TEXT NOT NULL,
    cwd TEXT NOT NULL,
    title TEXT NOT NULL,
    sandbox_policy TEXT NOT NULL,
    approval_mode TEXT NOT NULL,
    tokens_used INTEGER NOT NULL DEFAULT 0,
    has_user_event INTEGER NOT NULL DEFAULT 0,
    archived INTEGER NOT NULL DEFAULT 0,
    archived_at INTEGER,
    git_sha TEXT,
    git_branch TEXT,
    git_origin_url TEXT
, cli_version TEXT NOT NULL DEFAULT '', first_user_message TEXT NOT NULL DEFAULT '', originator TEXT);
INSERT INTO threads VALUES('019ee08b-f861-7d11-82a3-585189dd594f','/Users/operator/.codex/sessions/2026/06/19/rollout-2026-06-19T17-42-10-019ee08b-f861-7d11-82a3-585189dd594f.jsonl',1781883730,1781884474,'vscode','openai','/Users/operator/code/example-owner/.config','Add git-go env detection','{"type":"disabled"}','never',4895154,0,0,NULL,'ad88a34f04e122461de575f72e2240ce0f0a45ca','main','git@github.com:example-owner/.config.git','0.142.0-alpha.1','git-go-env is supposed to [trimmed]',NULL);
INSERT INTO threads VALUES('01a0d8f2-f170-7611-b4be-89f4d54cd500','/Users/operator/.codex/sessions/2026/09/25/rollout-2026-09-25T16-23-15-01a0d8f2-f170-7611-b4be-89f4d54cd500.jsonl',1790346195,1790346228,'exec','openai','/private/tmp/claude-501/-Users-operator-code-acme-org-cappy/1a1f67c3-c38d-48ae-9cc8-6ff64a062c4c/scratchpad','Run the shell command ''sleep 25'' then reply done','{"type":"managed","file_system":{"type":"restricted","entries":[{"path":{"type":"special","value":{"kind":"root"}},"access":"read"}]},"network":"restricted"}','never',45390,0,0,NULL,NULL,NULL,NULL,'0.156.1','Run the shell command ''sleep 25'' then reply done','codex_exec');
