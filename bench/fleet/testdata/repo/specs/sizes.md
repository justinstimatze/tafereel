# sizes

Write a byte count for a person to read.

- Units are `B`, `KiB`, `MiB`, `GiB`, `TiB`, each 1024 of the one before, with
  a space before the unit.
- Use the largest unit whose value is at least 1. Past `TiB`, keep `TiB`.
- Bytes are whole. Other units show one decimal, cut and not rounded, and a
  `.0` is left off.
- A negative count has a leading `-`.
