package kernel

import (
	"container/heap"
	"sort"
)

// causalOrder orders events so that each comes after what it depends on,
// and every dependency is within the event's own task: the nearest earlier
// event of the same task in its lane, the version a patch or resolve names,
// the comment a reply answers, the event a redaction names, and the event
// that filed the task. Among a task's events whose dependencies are met, the
// earliest commit time goes first, then the lower oid; if the dependencies
// ever form a cycle, the earliest remaining event is taken. Tasks are then
// merged by taking, each step, the earliest next event of any task whose
// previous event in its lane, whatever its task, has been taken, so a
// writer's events across tasks keep the order it wrote them in; where the
// two orders deadlock, the earliest next event is taken.
//
// So a task's order depends only on the set of its own events, never on
// another task's clock, and a reader can fold one task again without the
// rest (Refold). The order across tasks matters only to short names and
// budgets, where the first event wins, and Refold leaves those to a full
// fold.
func causalOrder(evs []Recorded) []Recorded {
	tp := taskParents(evs)
	groups := map[string][]int{}
	for i, e := range evs {
		groups[e.Task] = append(groups[e.Task], i)
	}
	less := func(a, b int) bool {
		if evs[a].At != evs[b].At {
			return evs[a].At < evs[b].At
		}
		return evs[a].ID < evs[b].ID
	}
	byID := make(map[string]int, len(evs))
	for i, e := range evs {
		byID[e.ID] = i
	}
	after := func(i int) int { // the lane event i waits for, or -1
		if j, ok := byID[evs[i].Parent]; ok && j != i && evs[i].Parent != "" {
			return j
		}
		return -1
	}
	var seqs [][]int
	for _, g := range groups {
		seqs = append(seqs, orderTask(evs, g, tp, less))
	}
	m := &merge{less: func(a, b int) bool { return less(seqs[a][0], seqs[b][0]) }}
	taken := make([]bool, len(evs))
	waiting := map[int][]int{} // lane event -> the sequences whose next event waits for it
	offer := func(q int) {
		if j := after(seqs[q][0]); j >= 0 && !taken[j] {
			waiting[j] = append(waiting[j], q)
			return
		}
		heap.Push(m, q)
	}
	for q := range seqs {
		offer(q)
	}
	out := make([]Recorded, 0, len(evs))
	for len(out) < len(evs) {
		if m.Len() == 0 { // deadlocked: take the earliest waiting sequence
			at, k := -1, -1
			for j, qs := range waiting {
				for n, q := range qs {
					if at < 0 || less(seqs[q][0], seqs[waiting[at][k]][0]) {
						at, k = j, n
					}
				}
			}
			q := waiting[at][k]
			if waiting[at] = append(waiting[at][:k:k], waiting[at][k+1:]...); len(waiting[at]) == 0 {
				delete(waiting, at)
			}
			heap.Push(m, q)
		}
		q := heap.Pop(m).(int)
		i := seqs[q][0]
		taken[i] = true
		out = append(out, evs[i])
		if seqs[q] = seqs[q][1:]; len(seqs[q]) > 0 {
			offer(q)
		}
		for _, w := range waiting[i] {
			heap.Push(m, w)
		}
		delete(waiting, i)
	}
	return out
}

// taskParents finds, for each event, the nearest event before it in its
// lane that is on the same task (-1 if none), walking each lane forward
// from where its chain starts in evs.
func taskParents(evs []Recorded) []int {
	byID := make(map[string]int, len(evs))
	for i, e := range evs {
		byID[e.ID] = i
	}
	children := map[int][]int{}
	var roots []int
	for i, e := range evs {
		if j, ok := byID[e.Parent]; ok && j != i && e.Parent != "" {
			children[j] = append(children[j], i)
		} else {
			roots = append(roots, i)
		}
	}
	tp := make([]int, len(evs))
	for i := range tp {
		tp[i] = -1
	}
	// Depth first with undo, so a fork in a lane gives each branch the same
	// view of what came before it, whatever order the input is in.
	type frame struct {
		i, prev int
		exit    bool
	}
	last := map[string]int{}
	for _, r := range roots {
		stack := []frame{{i: r}}
		for len(stack) > 0 {
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			task := evs[f.i].Task
			if f.exit {
				if f.prev < 0 {
					delete(last, task)
				} else {
					last[task] = f.prev
				}
				continue
			}
			prev, ok := last[task]
			if !ok {
				prev = -1
			}
			tp[f.i] = prev
			last[task] = f.i
			stack = append(stack, frame{i: f.i, prev: prev, exit: true})
			for _, c := range children[f.i] {
				stack = append(stack, frame{i: c})
			}
		}
	}
	return tp
}

// orderTask orders one task's events (g, indexes into evs) causally.
func orderTask(evs []Recorded, g []int, tp []int, less func(a, b int) bool) []int {
	byID := make(map[string]int, len(g))
	var filed []int
	for _, i := range g {
		byID[evs[i].ID] = i
		if evs[i].Kind == KindFile {
			filed = append(filed, i)
		}
	}
	deps := make(map[int]map[int]bool, len(g))
	users := map[int][]int{}
	add := func(i, j int) {
		if j >= 0 && j != i && !deps[i][j] {
			deps[i][j] = true
			users[j] = append(users[j], i)
		}
	}
	named := func(i int, id string) {
		if j, ok := byID[id]; ok {
			add(i, j)
		}
	}
	for _, i := range g {
		e := evs[i]
		deps[i] = map[int]bool{}
		add(i, tp[i])
		named(i, e.Base)
		named(i, e.Winner)
		named(i, e.ReplyTo)
		named(i, e.Redacts)
		named(i, e.Answers) // an answer naming its ask by id folds after it
		for _, id := range e.Rejects {
			named(i, id)
		}
		if e.Kind != KindFile {
			for _, j := range filed {
				add(i, j)
			}
		}
	}
	done := map[int]bool{}
	out := make([]int, 0, len(g))
	var ready []int
	for _, i := range g {
		if len(deps[i]) == 0 {
			ready = append(ready, i)
		}
	}
	for len(out) < len(g) {
		if len(ready) == 0 { // cycle: take the earliest undone event
			pick := -1
			for _, i := range g {
				if !done[i] && (pick < 0 || less(i, pick)) {
					pick = i
				}
			}
			ready = append(ready, pick)
		}
		sort.Slice(ready, func(a, b int) bool { return less(ready[a], ready[b]) })
		i := ready[0]
		ready = ready[1:]
		if done[i] {
			continue
		}
		done[i] = true
		out = append(out, i)
		for _, u := range users[i] {
			delete(deps[u], i)
			if len(deps[u]) == 0 && !done[u] {
				ready = append(ready, u)
			}
		}
	}
	return out
}

// merge is a heap of per-task sequences, by number, ordered by their next
// event.
type merge struct {
	q    []int
	less func(a, b int) bool
}

func (m *merge) Len() int           { return len(m.q) }
func (m *merge) Less(a, b int) bool { return m.less(m.q[a], m.q[b]) }
func (m *merge) Swap(a, b int)      { m.q[a], m.q[b] = m.q[b], m.q[a] }
func (m *merge) Push(x any)         { m.q = append(m.q, x.(int)) }
func (m *merge) Pop() any {
	x := m.q[len(m.q)-1]
	m.q = m.q[:len(m.q)-1]
	return x
}
