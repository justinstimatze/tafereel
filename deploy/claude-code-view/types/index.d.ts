// A window's shipped tasks under one objective, from the export's matched.
export type ShippedUnder = { title: string; count: number }
export type Decision = { objective: string; kind: string; why: string }
// What the 30-second poll of open work shows. A failed poll keeps the last
// counts: staleSince is when polls started failing (0 while fresh), at when
// the counts were read, error the latest failure.
export type Snapshot = {
  tip: string
  totals: Record<string, number>
  decisions: Decision[]
  error: string
  at: number
  staleSince: number
}
// What shipped in the last 14 days, read when the pane opens, at most every
// ten minutes; staleSince as in Snapshot.
export type Shipped = {
  count: number
  byObjective: ShippedUnder[]
  error: string
  at: number
  staleSince: number
}

declare module 'claude-code' {
  interface PluginState {
    'tafereel-view': { snapshot: Shaped<Snapshot>; shipped: Shaped<Shipped> }
  }
}
