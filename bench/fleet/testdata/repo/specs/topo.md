# topo

Order tasks so each comes after what it needs.

- `needs[x]` lists what `x` needs. A name that appears only in a list is a
  task too, one that needs nothing.
- Of the tasks that could come next, the alphabetically first does.
- A cycle is an error, and a task that needs itself is a cycle.
