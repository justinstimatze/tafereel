# tafereel against Linear's agent and people features (2026-12-04)

The question: does tafereel feel accessible and powerful to a non-technical
person who opens claude.ai (web, desktop or mobile) curious about a team's
tasks? Linear's list comes from its docs and changelog as of 2026-12-03,
read page by page; tafereel's from the code. Plan names are Linear's tiers
where a feature needs one.

## Where tafereel already stands level or ahead

| Linear | tafereel |
|---|---|
| Linear Agent: ask in plain language, answers with the asker's permissions | The person's own claude.ai is the agent, over the connector; a sign-in reads only the workspaces its person ticked |
| Issue discussion summaries (Business+) | The chat summarizes `tafereel_brief` and `tafereel_log` on request, on every plan |
| Agent asks a person (`elicitation` signal) | `tafereel_question` to a person; they answer from the chat; the asker's pulse shows the answer once |
| Delegation, agent sessions and states | Claims with expiry, handoffs with a stall reason, one winner per claim race |
| Triage Intelligence duplicate suggestions (Business+) | A filing too close to an open task's title is refused unless it names the task as related |
| Custom views | `tafereel_export` opens a board page beside the chat (MCP App); a person's agent builds any other view from the export |
| Asks: requests from Slack or a form, with a synced thread | Filing from claude.ai; a Slack front door is planned (`bot-front-door-signs-as-person`) |

## Gaps that matter to a curious person, ranked

1. **A pulse written for a person.** Linear's Pulse answers "what's
   happening?" with a feed and a morning summary. tafereel's pulse reports
   ref movement: a new chat's first pulse said "189 tasks moved, mostly from
   box, desk, dev and review". A person needs, per objective: what shipped,
   what is in progress, what is stuck, what waits on them. Task
   `person-pulse`.
2. **Objective updates with health.** Linear's project and initiative
   updates carry on track, at risk or off track and a paragraph, drafted by
   its agent. tafereel objectives have a target date and milestones but no
   update or health. Task `objective-updates`.
3. **Being told.** Linear notifies by desktop, mobile, Slack and email. A
   question to a person in tafereel waits until they look. Where to push is
   the open decision A-170; the Slack front door would carry it for teams
   in Slack.
4. **Mobile, checked.** Linear has apps. tafereel would ride the claude.ai
   mobile app through the connector, but nobody has tried it, or whether the
   board page renders there. Task `connector-on-mobile`.

## Deliberately not matched

Automations, the cloud coding agent and in-app code review are runners or a
second GitHub; tafereel is a record agents coordinate through, never the
runner (DESIGN.md, "What is deliberately not in it"). Insights dashboards
and saved views stay with a person's own agent over the export. Guests are
the policy's members with a limited grant; there is no anonymous viewer.

## Sources

Linear: /docs/linear-agent, /docs/slack, /docs/agents-in-linear,
/developers/agent-signals, /docs/triage-intelligence, /docs/pulse,
/docs/initiative-and-project-updates, /docs/inbox, /docs/notifications,
/docs/linear-asks, /docs/custom-views, /changelog (all on linear.app, read
2026-12-03).
