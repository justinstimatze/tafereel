import { expect, mock, test } from 'claude-code/testing'

import { clean, hhmm, parse } from './register'

// What `tafereel export` prints: JSON lines, a header then one item a line.
const EXPORT = [
  { schema: 'tafereel.export.lines/1', detail: 'summary', tip: 'abc', omitted: 140,
    totals: { open: 4, ready: 3, claimed: 2, done: 9, closed: 1 }, objectives: 6, decisions: 3, tasks: 1 },
  ...[['ship', 90], ['docs', 30], ['infra', 12], ['ux', 5], ['perf', 3], ['misc', 1]].map(([id, n]) =>
    ({ objective: { id, title: `${id} work`, tasks: 200, done: 150, matched: n } })),
  { decision: { objective: 'ship', kind: 'budget', why: 'ship has spent its budget' } },
  { decision: { objective: 'ship', kind: 'question', why: 'which region?', to: 'w2@justin', task: 't3', q: 'Q1' } },
  { decision: { objective: 'ship', kind: 'question', why: 'keep the laptop target?', to: 'justin', task: 't4', q: 'Q1' } },
  { task: { id: 't7', status: 'done', title: 'Release notes from evidence', done_at: 1763700000 } },
].map(l => JSON.stringify(l)).join('\n') + '\n'

const BAND = {
  plugin: 'tafereel-view', component: 'AbovePrompt', surface: 'terminal',
  props: { hasSurvey: false, isCollapsed: false, isWorking: false, maxRows: 10, bodyColumns: 80, scroll: { offset: 0, bodyRows: 9 }, view: {} },
} as const

async function band($: any): Promise<string | undefined> {
  const ui = await $.ui.mount(BAND)
  const text = (await ui.find({ type: 'Text' }))?.text
  await ui.unmount()
  return text
}

const PANE = {
  plugin: 'tafereel-view', component: 'Pane', requestId: 'tafereel',
  props: { title: 'tafereel', isFocused: false, bodyColumns: 60, placement: 'dock', scroll: { offset: 0, bodyRows: 20 }, view: {} },
} as const

// spawned answers $.process.spawn from run, which gives the child's whole
// output ({ value: { exitCode, stdout, stderr } }), or a promise of it.
function spawned(run: (argv: readonly string[]) => any) {
  return async function* (_: any, e: any) {
    const got = await run(e.argv)
    const r = got?.value ?? got
    if (r.stdout) yield { stream: 'stdout' as const, text: r.stdout }
    if (r.stderr) yield { stream: 'stderr' as const, text: r.stderr }
    return { value: { code: r.exitCode, signal: null } }
  }
}

function engine(on: any, run: (...a: any[]) => any, statuses: (string | undefined)[]) {
  on('command.register', () => ({ value: { command: 'tafereel' } }))
  on('ui.open', () => ({ value: { isPlaced: true } }))
  on('clock.now', () => ({ value: 1763800000000 }))
  on('clock.every', () => ({ value: { cancel() {} } }))
  on('process.spawn', spawned(argv => run(undefined, { argv })))
  on('ui.status', (_: any, e: any) => { statuses.push(e.text); return { value: undefined } })
  on('session.start', (_: any, e: any) => ({ cwd: e.cwd }))
}

test('the band above the prompt counts work in flight and what waits on you, dim, never as a pinned status', async ($, on) => {
  const statuses: (string | undefined)[] = []
  let argv: readonly string[] = []
  engine(on, (_: any, e: any) => { argv = e.argv; return { value: { exitCode: 0, stdout: EXPORT, stderr: '' } } }, statuses)
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  expect(argv.slice(0, 2).join(' ')).toBe('tafereel export')
  expect(argv.slice(argv.indexOf('-limit'), argv.indexOf('-limit') + 2).join(' ')).toBe('-limit 1')
  // Every session shares one fold per change of the workspace's refs.
  expect(argv.slice(argv.indexOf('-cache'), argv.indexOf('-cache') + 2).join(' ')).toBe('-cache 120s')
  expect(await band($)).toBe('tafereel · 2 working · 3 ready · 2 for you')
  expect(statuses.every(s => s === undefined)).toBe(true)
})

test('the pane lists the decision, counts what shipped by objective without listing tasks, on every surface', async ($, on) => {
  engine(on, () => ({ value: { exitCode: 0, stdout: EXPORT, stderr: '' } }), [])
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await $.command.run(OPEN)
  for (const surface of ['terminal', 'desktop', 'vscode', 'mobile'] as const) {
    const ui = await $.ui.mount({ ...PANE, surface })
    expect((await ui.find({ type: 'Text', text: /spent its budget/ }))?.text).toBe('ship: ship has spent its budget')
    expect((await ui.find({ type: 'Text', text: /^Shipped/ }))?.text).toBe('Shipped, last 14 days: 141')
    expect((await ui.find({ type: 'Text', text: /ship work/ }))?.text).toBe('  90  ship work')
    expect((await ui.find({ type: 'Text', text: /perf work/ }))?.text).toBe('   3  perf work')
    expect(await ui.find({ type: 'Text', text: /misc work/ })).toBeUndefined()
    expect((await ui.find({ type: 'Text', text: /more objective/ }))?.text).toBe('      and 1 more objective')
    expect(await ui.find({ type: 'Text', text: /Release notes/ })).toBeUndefined()
    await ui.unmount()
  }
})

test('a failing first export, with no counts yet, says why', async ($, on) => {
  const statuses: (string | undefined)[] = []
  engine(on, () => ({ value: { exitCode: 1, stdout: '', stderr: 'tafereel: no policy at refs/tafereel/policy\n' } }), statuses)
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  expect(await band($)).toBe('tafereel: no policy at refs/tafereel/policy')
})

test('an export cut short says so instead of showing part of the workspace', async ($, on) => {
  const statuses: (string | undefined)[] = []
  const cut = EXPORT.trim().split('\n').slice(0, 2).join('\n')
  engine(on, () => ({ value: { exitCode: 0, stdout: cut, stderr: '' } }), statuses)
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  expect(await band($)).toBe('tafereel: export cut short')
})

// The engine beneath the plugin with a clock the test moves: the poll's timer
// fires only when the test advances it.
function timed(on: any, run?: (argv: readonly string[]) => any) {
  const clock = mock.clock(on, { now: 1763800000000 })
  on('command.register', () => ({ value: { command: 'tafereel' } }))
  on('ui.open', () => ({ value: { isPlaced: true } }))
  if (run) on('process.spawn', spawned(run))
  on('ui.status', () => ({ value: undefined }))
  on('session.start', (_: any, e: any) => ({ cwd: e.cwd }))
  return clock
}

const ok = { value: { exitCode: 0, stdout: EXPORT, stderr: '' } }

// /tafereel as a person types it at the terminal.
const OPEN = { command: 'tafereel', args: '', origin: { kind: 'composer' as const }, presentation: { isFullscreen: false, columns: 120 } }

test('two ticks and /tafereel while one export runs start one export', async ($, on) => {
  let runs = 0
  let release = () => {}
  const clock = timed(on, argv => {
    if (!argv.includes('claimed')) return ok
    runs++
    if (runs === 1) return ok
    return new Promise(done => { release = () => done(ok) })
  })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await clock.advance(30_000)
  await clock.advance(30_000)
  void $.command.run(OPEN)
  await clock.settle()
  await clock.advance(30_000)
  expect(runs).toBe(2)
  release()
  await clock.settle()
  await clock.advance(30_000)
  expect(runs).toBe(3)
})

test('a timed-out poll keeps the last counts with their time and backs off', async ($, on) => {
  let runs = 0
  const clock = timed(on, () => {
    runs++
    return runs === 1 ? ok : { value: { exitCode: 1, stdout: '', stderr: 'tafereel: process timed out\n' } }
  })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  const read = Math.floor(clock.now() / 1000)
  await clock.advance(30_000)
  expect(runs).toBe(2)
  expect(await band($)).toBe(`tafereel · 2 working · 3 ready · 2 for you (as of ${hhmm(read)})`)
  await clock.advance(30_000)
  expect(runs).toBe(2)
})

test('the status-line poll does not read finished work', async ($, on) => {
  const seen: string[] = []
  const clock = timed(on, argv => { seen.push(argv.join(' ')); return ok })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  await clock.advance(30_000)
  expect(seen.length).toBe(2)
  expect(seen.some(a => a.includes('-status done'))).toBe(false)
  await $.command.run(OPEN)
  expect(seen.filter(a => a.includes('-status done')).length).toBe(1)
  await clock.advance(60_000)
  await $.command.run(OPEN)
  expect(seen.filter(a => a.includes('-status done')).length).toBe(1)
})

test('an export past its timeout is killed and the last counts stay', async ($, on) => {
  let starts = 0
  let killed = false
  const clock = timed(on)
  on('process.spawn', async function* () {
    starts++
    if (starts === 1) {
      yield { stream: 'stdout' as const, text: EXPORT }
      return { value: { code: 0, signal: null } }
    }
    try {
      for (;;) {
        await clock.sleep(10_000)
        yield { stream: 'stderr' as const, text: '.' }
      }
    } finally {
      killed = true
    }
  })
  await $.session.start({ cwd: '/', surface: 'terminal', isInteractive: true })
  const read = Math.floor(clock.now() / 1000)
  await clock.advance(30_000)
  await clock.advance(100_000)
  expect(killed).toBe(false)
  await clock.advance(40_000)
  expect(killed).toBe(true)
  expect(starts).toBe(2)
  expect(await band($)).toBe(`tafereel · 2 working · 3 ready · 2 for you (as of ${hhmm(read)})`)
})

test('task text from the export reaches the pane as one printable line', async () => {
  const out = [
    { schema: 'tafereel.export.lines/1', detail: 'summary', tip: 'abc', totals: {}, objectives: 1, decisions: 1, tasks: 0 },
    { objective: { id: 'o', title: 'o\u001b[2Jwork\u202egnp', matched: 1 } },
    { decision: { objective: 'o', kind: 'budget', why: 'spent\r\nfake line\u0085' } },
  ].map(l => JSON.stringify(l)).join('\n')
  const p = parse(out, 0)
  const shown = p.byObjective[0]!.title + p.decisions[0]!.why
  expect(/[\u0000-\u001f\u007f-\u009f\u202a-\u202e]/.test(shown)).toBe(false)
  expect(p.decisions[0]!.why).toBe('spent fake line')
  expect(clean(undefined)).toBe('')
})
