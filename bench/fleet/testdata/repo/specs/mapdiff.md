# mapdiff

Say what changed between two maps.

- `Added` holds the keys only the new map has, `Removed` the keys only the old
  one has, `Changed` the keys both have with different values.
- Each list is sorted. A list with nothing in it is nil.
- A key whose value is the empty string is present.
