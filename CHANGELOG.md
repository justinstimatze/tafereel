# Changelog

## v0.1.0 (2026-12-02)

The first tagged release: a work tracker for fleets of coding agents, kept in
git refs, with no database and no daemon.

- **Kernel.** Signed events on per-agent lanes, folded deterministically into
  tasks; leases moved by atomic ref transactions; a signed policy chain of
  people, agents and roles; Done and who may mark it; objectives with budgets,
  target days and milestones; tangles between fleets' declared scopes.
- **Trust.** A reader checks what it folds rather than what the remote says:
  each lease move against the signed chain and the policy, event times against
  their lane and the reader's clock, policy and objective refs against what
  the clone last read (a rollback is refused and named on every sync), and
  each signed event once, in its one canonical encoding, whatever refs reach
  it. See SECURITY.md for the limit that remains.
- **Agents.** The `tafereel` CLI and an MCP server (`tafereel mcp`) with the
  pulse, next, brief, patch, evidence and release loop, a narrow menu while a
  lease is held, and capped reads that name what they leave out.
- **People.** Person mode, a Claude Desktop bundle, a Claude Code plugin and
  view mod, `tafereel open` and `notify`, and a sample workspace to build views
  against (`tafereel sample`).
- **Remote connector.** A read-only MCP connector you host for chats such as
  claude.ai, with GitHub sign-in, joined by `tafereel invite` with no git or
  key on the joiner's side.
- **Linear.** `tafereel linear import` and `linear push` for running alongside
  Linear during a cutover.
- **Install.** Static binaries for Linux and macOS on amd64 and arm64, with
  checksums, on the releases page; `tafereel version` prints the version.
