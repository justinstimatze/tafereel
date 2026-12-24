# lru

A cache that forgets what was used longest ago.

- `New(n)` holds at most `n` entries. `New(0)` holds none.
- `Get` and `Put` both count as a use of the key.
- Putting a key that is already there replaces its value and evicts nothing.
- `Len` is how many entries it holds.
