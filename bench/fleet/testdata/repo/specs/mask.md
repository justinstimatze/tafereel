# mask

Hide most of an email address, for a log that many people read.

- Keep the first character of the part before the `@`, then `***`, then the
  `@` and the domain: `ada@example.org` becomes `a***@example.org`.
- Always exactly three stars. The number of stars must not tell a reader how
  long the hidden part is.
- Anything with no `@`, or nothing before it, becomes `***`.
