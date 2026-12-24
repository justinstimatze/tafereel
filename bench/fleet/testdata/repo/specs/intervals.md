# intervals

Merge a list of closed integer intervals.

- Intervals that overlap or share an end point become one. `[1,2]` and `[3,4]`
  share nothing and stay apart.
- The result is sorted by start.
- An interval given backwards, such as `[5,2]`, means `[2,5]`.
- The input is not changed.
