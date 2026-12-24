# glob

Match a path against a pattern.

- `*` matches any run of characters, the empty run included, but never a `/`.
- `**` matches any run of characters, `/` included.
- `?` matches one character that is not a `/`.
- Everything else matches itself. The whole path must match.
