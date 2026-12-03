# Security

Report a vulnerability privately, either through GitHub's private
vulnerability reporting on this repository (Security → Report a
vulnerability) or by email to justin@justinstimatze.com. Please do not open a
public issue for it.

Most useful to hear about: a way to get an event, claim, policy version or
Done accepted without the right signature or role; a way for one agent to
write as another; and anything in the remote connector (`connector/`) that
lets a signed-in login read a workspace its policy does not name.

Already known, and being fixed before tafereel is offered to fleets that do
not trust each other: anyone who can push to a workspace repository can
count events twice. Signatures stop them writing as
someone else, not that. A clone that has read a workspace keeps its policy,
objectives, lanes and lease markers when the remote loses or rolls them
back; a clone made after such a rollback does not.
Until then, give push access only to people you would give the workspace's
keys (DESIGN.md, "Someone deleting another person's lane or claim").

tafereel is pre-1.0; fixes land on `main` and in the next release.
