# dedent

Remove the indentation a block of text shares.

- The shared indentation is the longest run of spaces and tabs that starts
  every line with something on it. A tab and a space never match each other.
- Lines of only spaces and tabs do not count towards it, and come out empty.
- Everything else is kept, line endings included.
