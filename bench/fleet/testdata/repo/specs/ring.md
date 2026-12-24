# ring

A buffer that keeps the last n values pushed.

- `New(n)` keeps `n` values. `New` panics when `n` is less than 1.
- `Items` returns what is kept, oldest first, in a slice the caller may change
  without changing the ring.
- `Dropped` counts the values pushed out so far.
