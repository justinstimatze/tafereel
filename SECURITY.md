# Security

Report a vulnerability privately, either through GitHub's private
vulnerability reporting on this repository (Security → Report a
vulnerability) or by email to justin@justinstimatze.com. Please do not open a
public issue for it.

Most useful to hear about: a way to get an event, claim, policy version or
Done accepted without the right signature or role; a way for one agent to
write as another; and anything in the remote connector (`connector/`) that
lets a signed-in login read a workspace its policy does not name.

Known limit: anyone who can push to a workspace repository can delete or
roll back its refs. A clone that has read a workspace keeps its policy,
objectives, lanes and lease markers when that happens and names them on
every sync, but a clone made afterwards takes what the remote holds
(DESIGN.md, "A clone never takes the remote's word that history went
backwards").

tafereel is pre-1.0; fixes land on `main` and in the next release.
