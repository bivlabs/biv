CREATE TABLE memory_event (
    rev INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK(kind IN ('change', 'control', 'applicability')),
    at_ns INTEGER NOT NULL,
    origin_kind TEXT NOT NULL,
    origin_run TEXT NOT NULL,
    tool_call TEXT NOT NULL,
    goal TEXT NOT NULL,
    operation TEXT NOT NULL,
    policy_sha TEXT NOT NULL,
    scope TEXT NOT NULL,
    workspace TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    expected_rev INTEGER NOT NULL,
    raw BLOB NOT NULL
) STRICT;

CREATE TABLE memory_current (
    scope TEXT NOT NULL,
    workspace TEXT NOT NULL,
    id TEXT NOT NULL,
    rev INTEGER NOT NULL,
    retracted INTEGER NOT NULL,
    erased INTEGER NOT NULL,
    PRIMARY KEY (scope, workspace, id)
) STRICT;

CREATE TABLE memory_receipt (
    origin_kind TEXT NOT NULL,
    origin_run TEXT NOT NULL,
    request_id TEXT NOT NULL,
    rev INTEGER NOT NULL,
    PRIMARY KEY (origin_kind, origin_run, request_id)
) STRICT;

CREATE TABLE memory_control_receipt (
    workspace TEXT NOT NULL,
    session_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    rev INTEGER NOT NULL,
    PRIMARY KEY (workspace, session_id, request_id)
) STRICT;

CREATE TABLE memory_applicability_receipt (
    request_id TEXT NOT NULL,
    rev INTEGER NOT NULL,
    PRIMARY KEY (request_id)
) STRICT;

CREATE TABLE workspace_project (
    workspace TEXT NOT NULL,
    project TEXT NOT NULL,
    PRIMARY KEY (workspace)
) STRICT;

CREATE TABLE user_model_fact (
    scope TEXT NOT NULL,
    workspace TEXT NOT NULL,
    uid TEXT NOT NULL,
    source_rev INTEGER NOT NULL,
    type TEXT NOT NULL,
    state TEXT NOT NULL,
    confidence_kind TEXT NOT NULL,
    review_due TEXT NOT NULL,
    expires TEXT NOT NULL,
    PRIMARY KEY (scope, workspace, uid)
) STRICT;
