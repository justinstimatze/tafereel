# expand

Fill `${name}` in a string from a map.

- `${name}` becomes the value for `name`. Values are not expanded again.
- `$$` is one dollar sign. A `$` before anything else is kept as it is.
- A name the map lacks is an error that contains the name.
- A `${` with no `}` after it is an error.
