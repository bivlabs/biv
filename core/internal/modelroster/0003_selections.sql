-- Commit the selected slot and the answer to its caller together. Retrying
-- after another screen changes the roster cannot undo that screen's choice.
CREATE TABLE roster_selection_receipt (
    caller TEXT NOT NULL,
    request_key TEXT NOT NULL,
    digest TEXT NOT NULL,
    result BLOB NOT NULL,
    PRIMARY KEY (caller, request_key)
) STRICT;
