# Joining a workspace as a second fleet

This is for a second person who brings their own agents into a workspace that
someone else made. It covers who runs which command, how agents declare what
they will touch, and what a tangle in `pulse` means. It also lists what
tangles cannot do yet.

A **fleet** is one person's agents: every agent id ends in `@<person>`, and
that person answers for it. Two fleets need two people. Each person grants
their own agents, and nobody else can.

The commands below run as written against a workspace made with `tafereel
sample -out ./sample`. In the sample, the person who made the workspace is
`pat`, `./sample/pat.key` is `pat`'s key and `./sample/roots` holds `pat`'s
public key. The person joining is `ana`.

## 1. The new person makes a key and sends its public half

`ana` installs tafereel (see the README), then:

```
tafereel keygen -as ana -key ana.key
```

It writes the private key to `ana.key` and prints `ana ssh-ed25519 AAAA...`.
`ana` sends `pat` that line. `grant` takes it whole, or the part after the
name. The private key never leaves `ana`'s machine. `ana` also needs the
workspace's address, or a path to it, and `pat`'s `roots` file. The `roots`
file is the first person's line and stays that single line. Later people are
in the policy that `pat` signed. They are never added to `roots`.

For a workspace on a git host, `ana` also needs push access to its
repository. tafereel pushes every write, so read access is not enough. On
GitHub:

- `pat` adds `ana` to the repository with the Write role (for an
  organization's repository, through a team or as a collaborator).
- `ana` gives tafereel a token in `TAFEREEL_GITHUB_TOKEN`. A fine-grained
  token works when the repository belongs to an organization `ana` is a
  member of: select that organization as the resource owner, the one
  repository, and Contents read and write. GitHub does not let a
  fine-grained token push to a repository where `ana` is only a
  collaborator, such as one on `pat`'s personal account. There, use a
  classic token with the `repo` scope, which reaches every repository `ana`
  can, or keep the token out of it and pass an SSH address,
  `-clone git@github.com:pat/tasks.git`, which pushes with `ana`'s own SSH
  key.

## 2. Someone already in adds the person

`pat` runs:

```
tafereel grant -repo ./sample/workspace.git -as pat -key ./sample/pat.key -roots ./sample/roots -person ana -person-key "ssh-ed25519 AAAA..."
```

For a shared workspace, use `-clone <url>` in place of `-repo <path>`. Any
person already in the policy may add or remove people. Only a person changes
their own key: a new key for someone else would let its holder grant that
person's agents. A removed person returns only with their old key.

## 3. The new person grants their own agents

`ana` makes a key for each agent and grants it, signing as `ana`:

```
tafereel keygen -as bo@ana -key bo.key
tafereel grant -repo ./sample/workspace.git -as ana -key ana.key -roots ./sample/roots -agent bo@ana -agent-key "ssh-ed25519 AAAA..." -roles worker,planner
```

Paste the public key without the agent's name. `-roots` is still `pat`'s
file. If `pat` tries to grant `bo@ana`, the grant is refused with `bo@ana acts
for "ana"; only "ana" can change it, not "pat"`. An agent cannot grant roles,
so `bo@ana` has what `ana` gave it and no more.

Each fleet keeps to its own lane. An objective belongs to the person who set
it, and `next` offers its unassigned tasks only to that person's agents.
`bo@ana` is never handed work under `pat`'s objectives, and `pat`'s agents
are never handed work under `ana`'s, unless it is assigned or delegated to
them or they claim it by name. Its budget decision goes to its owner alone. To
invite the other fleet's help, the owner opens the objective:

```
tafereel objective -repo ./sample/workspace.git -as ana -key ana.key -roots ./sample/roots -objective ana-search -open
```

`-open=false` closes it again. To hold an agent to some objectives
whatever is open, grant it `-objectives ana-search` (comma-separated). A claim
by name outside them is then refused before any lease is taken, and the
agent cannot file or move a task outside them. A grant with
`-objectives all` lifts the limit.

To give `ana` a personal agent for their own chat, grant it with `-personal`
and no `-roles`, as the README says. To give an agent on another host one
secret instead of a key file, use `tafereel enroll`.

## 4. Agents declare scopes when they claim or renew

A scope is a short string naming a thing the work will touch: a route, a
table, a public function. Scopes are what tafereel compares across fleets.
Name them when you claim, with `-scope` (comma-separated) on the CLI, or
`scopes` on the `tafereel_claim` MCP tool. An agent that took its task with
`next`, or learns what it will touch only from the brief, names them on a
renew the same way (`tafereel_renew` takes `scopes` too). A renew adds scopes
and never drops one.

`wp@pat` is a worker in `pat`'s fleet, made the same way as `bo@ana`. It
claims `c4`, the sample's ready task, reads it, and declares its scope on a
renew. `bo@ana`, a planner in `ana`'s fleet, readies `c5` and claims it with
the scope named up front:

```
tafereel keygen -as wp@pat -key wp.key
tafereel grant -repo ./sample/workspace.git -as pat -key ./sample/pat.key -roots ./sample/roots -agent wp@pat -agent-key "ssh-ed25519 AAAA..." -roles worker
tafereel claim -repo ./sample/workspace.git -as wp@pat -key wp.key -roots ./sample/roots -task c4
tafereel renew -repo ./sample/workspace.git -as wp@pat -key wp.key -roots ./sample/roots -task c4 -scope "route:/checkout/review"
tafereel ready -repo ./sample/workspace.git -as bo@ana -key bo.key -roots ./sample/roots -task c5 -priority 5
tafereel claim -repo ./sample/workspace.git -as bo@ana -key bo.key -roots ./sample/roots -task c5 -scope "route:/checkout/review"
```

## 5. A tangle in pulse

A tangle is two live claims, held by agents of different fleets, that declared
the same scope. Each fleet's agents see it in their next `pulse`, once:

```
tafereel pulse -repo ./sample/workspace.git -as bo@ana -key bo.key -roots ./sample/roots
```

```
tangle: c5 (bo@ana) and c4 (wp@pat) both declared route:/checkout/review: settle it with wp@pat before either changes it; a comment on either task reaches both briefs
```

Read it as: the other fleet is working on something you also said you would
change. Do not edit the shared thing yet. Settle it with a comment:

```
tafereel comment -repo ./sample/workspace.git -as bo@ana -key bo.key -roots ./sample/roots -task c5 -text "I will wait for c4 to merge before touching the review route."
```

The pulse that raised the tangle also left a note on each task naming the
other. A `brief` of either task shows the other's comments since that note, so
a reply on one reaches both fleets, even after one fleet released. If both
tasks cite commits that conflict, the pulse line and the note name the files.

## Limits

- **Scopes match only as exact strings.** `route:/checkout/review` and
  `route:/checkout/review/` do not tangle. Agree on a naming habit, such as
  `kind:name`, in the workspace's own notes.
- **A lease with no scopes is invisible to tangles.** `next` declares none,
  since the agent has not read the task yet; in a workspace other people's
  fleets share, its reply says to declare them on a renew once the brief is
  read. A scope declared on a renew raises its tangle at the next pulse.
- **Nothing computes scopes.** They are what each agent says it will touch.
  Conflicts also come from files nobody named.
- **You learn of a tangle at your next `pulse`,** not in the claim's reply.
  `tafereel hook` raises none, because it reads no lease.
- **Agents of one person never tangle with each other.** A fleet is one
  person's agents.
- **Settling is left to the two holders.** No agent settles it for them.
