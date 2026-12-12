CREATE TABLE ext_plugin_selection (
    name TEXT PRIMARY KEY,
    digest TEXT NOT NULL CHECK(length(digest) = 64)
) STRICT;
