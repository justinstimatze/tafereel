# tokens

A token bucket that limits how often something may happen.

- `New(size, every)` starts full with `size` tokens and gains one each `every`,
  never holding more than `size`.
- `Allow(now)` takes a token if there is one and says whether it did.
- Part of an `every` that has passed is not lost: it counts towards the next
  token.
- A `now` earlier than the last one seen gains nothing and loses nothing.
