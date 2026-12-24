# semver

Order two versions.

- A version is `MAJOR.MINOR.PATCH`, with an optional leading `v` and an
  optional `-PRERELEASE`. Anything else is an error.
- Numbers compare as numbers. A version with a prerelease comes before the
  same version without one.
- Prereleases compare part by part, split on dots: two numbers as numbers, a
  number before a word, two words as strings. When one runs out first, the
  shorter comes first.
