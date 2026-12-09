import { atom, read, update } from 'claude-code'
import type { EngineInterface, Register } from 'claude-code'

import type { Shipped, Snapshot } from '../types'

// The workspace comes from the session's environment, as `tafereel hook`
// reads it: TAFEREEL_REPO or TAFEREEL_CLONE, and TAFEREEL_ROOTS_FILE. Every
// read runs `tafereel export` as a child process on a timer, never inside a
// hook a person waits on, so a slow remote never holds a prompt. It passes
// -local: a poll every 30 seconds in every open session would otherwise
// fetch from the remote nearly every time. The prompt hook's background sync
// keeps the clone current.
const PANE = 'tafereel'
const EVERY_MS = 30_000
// At a fleet's pace a window ships hundreds of tasks, and its newest few are
// noise: the pane counts them by objective (the export's matched). One task
// is the least the export lists while still carrying those counts.
const OBJECTIVES = 5
// The poll reads open work only: totals and decisions come from the open
// tasks, and the finished ones are most of a workspace (on a 5.9k-task copy
// a warm poll of done work peaked at 150 MB, of claimed work at 78 MB).
// -cache: every open session polls the same clone, and the fold behind one
// poll takes seconds and tens of MB on a fleet's workspace; with it the
// sessions share one fold for each change of the workspace's refs, and a poll
// that finds them unchanged reads a saved answer in a few ms. CACHE_S bounds
// how long a lease that lapsed with no write still counts as working.
export const CACHE_S = 120
export const POLL = ['tafereel', 'export', '-local', '-detail', 'summary', '-status', 'claimed', '-limit', '1', '-cache', `${CACHE_S}s`]
// What shipped is read when the pane opens, at most every SHIPPED_EVERY_S.
export const SHIPPED = ['tafereel', 'export', '-local', '-detail', 'summary', '-status', 'done', '-since', '14d', '-limit', '1', '-cache', `${CACHE_S}s`]
const SHIPPED_EVERY_S = 600
// A cold fold, the first after a rebuild, took 8 s on that copy with the
// host idle and longer under memory pressure. Cut short, it leaves no
// snapshot and every later poll is cold again, so the ceiling is generous.
const TIMEOUT_MS = 120_000
// After a failed poll the next waits 2^n polls, at most 2^MAX_BACKOFF.
const MAX_BACKOFF = 4

const empty: Snapshot = { tip: '', totals: {}, decisions: [], error: '', at: 0, staleSince: 0 }
const snapshot = atom({ plugin: 'tafereel-view', key: 'snapshot' } as const, empty, { shape: 'snapshot-4' })
const none: Shipped = { count: 0, byObjective: [], error: '', at: 0, staleSince: 0 }
const shipped = atom({ plugin: 'tafereel-view', key: 'shipped' } as const, none, { shape: 'shipped-1' })

// One export of each kind runs at a time: a tick while one runs joins it,
// so a slow fold never has company. Module state, so a reload starts over.
let polling: Promise<void> | undefined
let shipping: Promise<void> | undefined
let failures = 0
let skipUntil = 0

// parse turns one export, as JSON lines (tafereel.export.lines/1: a header,
// then one objective, decision or task a line), into what the status line
// and the pane show.
type Parsed = Snapshot & { shippedCount: number; byObjective: Shipped['byObjective'] }

// clean keeps task text to one printable line: it was written by agents and
// people, and a control character or bidi override in it would draw as
// something other than text.
export function clean(v: unknown): string {
  return String(v ?? '').replace(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]+/g, ' ').trim()
}

export function parse(stdout: string, at: number): Parsed {
  const lines = stdout.split('\n').filter(l => l.trim() !== '').map(l => JSON.parse(l))
  const head = lines[0] ?? {}
  if (head.schema !== 'tafereel.export.lines/1') {
    return { ...empty, shippedCount: 0, byObjective: [], error: `unknown export schema ${String(head.schema)}`, at }
  }
  const decisions = lines.filter((l: any) => l.decision).map((l: any) => l.decision)
  const tasks = lines.filter((l: any) => l.task).map((l: any) => l.task)
  const objectives = lines.filter((l: any) => l.objective).map((l: any) => l.objective)
  if (decisions.length !== head.decisions || tasks.length !== head.tasks || objectives.length !== head.objectives) {
    return { ...empty, shippedCount: 0, byObjective: [], error: 'tafereel: export cut short', at }
  }
  return {
    tip: head.tip,
    totals: head.totals ?? {},
    // A question to an agent (<agent>@<person>) is that agent's to answer, not a person's.
    decisions: decisions.filter((d: any) => !String(d.to ?? '').includes('@'))
      .map((d: any) => ({ objective: clean(d.objective), kind: clean(d.kind), why: clean(d.why) })),
    shippedCount: tasks.length + (head.omitted ?? 0),
    byObjective: objectives.filter((o: any) => (o.matched ?? 0) > 0)
      .map((o: any) => ({ title: clean(o.title || o.id), count: o.matched }))
      .sort((a: any, b: any) => b.count - a.count || a.title.localeCompare(b.title)),
    error: '',
    at,
    staleSince: 0,
  }
}

// hhmm is a time as the session's clock reads it, for "as of".
export function hhmm(at: number): string {
  const d = new Date(at * 1000)
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0')
}

// A failed poll keeps the last counts it had, marked with their time; the
// error shows only while there are none.
export function statusLine(s: Snapshot): string | undefined {
  if (s.error && !s.tip) return s.error
  if (!s.tip) return undefined
  const n = (k: string) => s.totals[k] ?? 0
  const parts = [`${n('claimed')} working`, `${n('ready')} ready`]
  if (s.decisions.length > 0) parts.push(`${s.decisions.length} for you`)
  return 'tafereel · ' + parts.join(' · ') + (s.staleSince ? ` (as of ${hhmm(s.at)})` : '')
}

// runChild runs argv to its end, or kills it at ms: a timed-out export left
// running would fold on beside the next one ($.process.run's timeout does
// not end the child).
async function runChild($: EngineInterface, argv: readonly string[], ms: number) {
  const child = $.process.spawn({ argv })
  let stdout = ''
  let stderr = ''
  const stop = new AbortController()
  const late = $.clock.sleep(ms, { signal: stop.signal }).then(() => 'late' as const, () => new Promise<never>(() => {}))
  try {
    for (;;) {
      const r = await Promise.race([child.next(), late])
      if (r === 'late') {
        void child.return(undefined as never).catch(() => {})
        return { code: null, stdout, stderr: `tafereel: export killed after ${ms / 1000} s` }
      }
      if (r.done) return { code: r.value.code, stdout, stderr }
      if (r.value.stream === 'stdout') stdout += r.value.text
      else stderr += r.value.text
    }
  } finally {
    stop.abort()
  }
}

async function exportOnce($: EngineInterface, argv: readonly string[], now: number): Promise<Parsed> {
  const failed = (error: string): Parsed => ({ ...empty, shippedCount: 0, byObjective: [], error, at: now })
  try {
    const ran = await runChild($, argv, TIMEOUT_MS)
    return ran.code === 0 ? parse(ran.stdout, now) : failed(ran.stderr.trim().split('\n')[0] || `export exited ${ran.code}`)
  } catch (err) {
    return failed('tafereel not runnable: ' + String((err as Error)?.message ?? err))
  }
}

const nowS = async ($: EngineInterface) => Math.floor((await $.clock.now()) / 1000)

function refresh($: EngineInterface): Promise<void> {
  polling ??= poll($).finally(() => { polling = undefined })
  return polling
}

async function poll($: EngineInterface) {
  const now = await nowS($)
  const got = await exportOnce($, POLL, now)
  const prev = await read($, snapshot)
  if (got.error) {
    failures++
    // From when it failed: a poll killed at the timeout started minutes ago.
    skipUntil = (await nowS($)) + (EVERY_MS / 1000) * 2 ** Math.min(failures, MAX_BACKOFF)
    if (prev.tip) {
      if (!prev.staleSince) await update($, snapshot, p => ({ ...p, error: got.error, staleSince: now }))
    } else {
      await update($, snapshot, () => ({ ...empty, error: got.error, at: now }))
    }
    return
  }
  failures = 0
  skipUntil = 0
  const next: Snapshot = { tip: got.tip, totals: got.totals, decisions: got.decisions, error: '', at: now, staleSince: 0 }
  if (prev.tip === next.tip && !prev.error && !prev.staleSince) return
  await update($, snapshot, () => next)
}

async function tick($: EngineInterface) {
  if ((await nowS($)) < skipUntil) return
  await refresh($)
}

function refreshShipped($: EngineInterface): Promise<void> {
  shipping ??= ship($).finally(() => { shipping = undefined })
  return shipping
}

async function ship($: EngineInterface) {
  const now = await nowS($)
  const prev = await read($, shipped)
  if (prev.at && !prev.error && !prev.staleSince && now - prev.at < SHIPPED_EVERY_S) return
  const got = await exportOnce($, SHIPPED, now)
  if (got.error) {
    if (prev.at && !prev.error) {
      await update($, shipped, p => ({ ...p, staleSince: p.staleSince || now }))
    } else {
      await update($, shipped, () => ({ ...none, error: got.error, at: now }))
    }
    return
  }
  await update($, shipped, () => ({ count: got.shippedCount, byObjective: got.byObjective, error: '', at: now, staleSince: 0 }))
}

export const register: Register = on => {
  on('session.start', async ($, e, next) => {
    // A dim row above the prompt, not $.ui.status: Claude Code draws a mod's
    // status as a yellow warning notice, too loud for counts that never stop.
    $.ui.status(undefined)
    await $.command.register({ name: 'tafereel', description: 'Show decisions waiting and what shipped in the last two weeks' })
    await refresh($)
    void $.clock.every(EVERY_MS, () => { void tick($) })
    return next(e)
  })

  on('command.run', { command: 'tafereel' }, async $ => {
    await Promise.all([refresh($), refreshShipped($)])
    await $.ui.open({ id: PANE, title: 'tafereel', closeOnEscape: true })
    return { text: 'tafereel pane opened.' }
  })

  on('ui.render', { component: 'AbovePrompt' }, async ($, e, next) => {
    const line = statusLine(await read($, snapshot))
    if (e.props.hasSurvey || !line) return next(e)
    const { Text } = $.ui.resolve(e)
    return <Text dimColor wrap="truncate">{line}</Text>
  })

  on('ui.render', { component: 'Pane', requestId: PANE }, async ($, e) => {
    const { Box, Text } = $.ui.resolve(e)
    const s = await read($, snapshot)
    const w = await read($, shipped)
    if (s.error && !s.tip) return <Text color="red">{s.error}</Text>
    const more = w.byObjective.length - OBJECTIVES
    return (
      <Box flexDirection="column">
        <Text bold>For you{s.staleSince ? ` (as of ${hhmm(s.at)}: ${s.error})` : ''}</Text>
        {s.decisions.length === 0 && <Text dimColor>Nothing waiting on you.</Text>}
        {s.decisions.map(d => (
          <Text>{d.objective}: {d.why}</Text>
        ))}
        {w.error ? <Text color="red">{w.error}</Text> : null}
        <Text bold>Shipped, last 14 days: {w.count}{w.staleSince ? ` (as of ${hhmm(w.at)})` : ''}</Text>
        {w.count === 0 && !w.error && <Text dimColor>Nothing verified done yet.</Text>}
        {w.byObjective.slice(0, OBJECTIVES).map(o => (
          <Text>{String(o.count).padStart(4)}  {o.title}</Text>
        ))}
        {more > 0 && <Text dimColor>      and {more} more {more === 1 ? "objective" : "objectives"}</Text>}
      </Box>
    )
  })
}
