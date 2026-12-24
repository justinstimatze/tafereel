# base62

Encode a uint64 in base 62, and decode it back.

- The digits, in order, are `0-9`, `A-Z`, `a-z`.
- `Encode(0)` is `"0"`. No other result starts with `0`.
- `Decode` returns an error for an empty string, for a character that is not a
  digit, and for a value that does not fit in a uint64.
