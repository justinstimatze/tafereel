# wrap

Wrap text to a width.

- Words are what spaces and newlines separate. A line holds as many words as
  fit in `width` characters, with one space between them.
- A word longer than `width` gets a line of its own, whole.
- Width counts characters, not bytes.
- A blank line between paragraphs is kept as one blank line.
