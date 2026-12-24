# csvline

Split one line of comma-separated values into its fields.

- A field may be wrapped in double quotes. Inside quotes a comma is text and
  `""` is one quote.
- Spaces are kept.
- An empty line is one empty field.
- A quote that never closes is an error, and so is text between a closing
  quote and the next comma.
