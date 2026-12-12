-- The route a conversation's next turns take once the person chose one in
-- words, and the answer each such choice gave, committed together so a
-- replayed choice answers the same.
CREATE TABLE conversation_route (
    thread TEXT NOT NULL PRIMARY KEY,
    provider TEXT NOT NULL,
    auth TEXT NOT NULL CHECK (auth = 'oauth'),
    model TEXT NOT NULL,
    effort TEXT NOT NULL
) STRICT;
CREATE TABLE model_choice_receipt (
    request_key TEXT NOT NULL PRIMARY KEY,
    digest TEXT NOT NULL,
    result BLOB NOT NULL
) STRICT;
