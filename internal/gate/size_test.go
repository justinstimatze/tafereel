package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
	"github.com/justinstimatze/tafereel/internal/view"
)

// An agent's filing or patch with a section over SectionMax, or a done-when
// line over DoneWhenWords, is refused with every overlong part named. A
// section no longer than its longest version so far, and a long done-when
// line any version of it held, pass, and the import's batch is not capped.
func TestAnOverlongSectionOrDoneWhenLineIsRefusedWhenWritten(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@casey", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	g := Gate{Repo: r, Auth: keys, Store: store, Read: read}

	big := strings.Repeat("x", SectionMax+1)
	words := func(n int) string { return "- [ ] " + strings.TrimSpace(strings.Repeat("w ", n-3)) }
	file := func(task string, secs map[string]string) error {
		_, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: task, Sections: secs})
		return err
	}
	err = file("t1", map[string]string{"spec": "fine", "notes": big, "done-when": words(DoneWhenWords) + "\n" + words(DoneWhenWords+1) + "\n" + words(DoneWhenWords+5)})
	var ref *kernel.Refusal
	if !errors.As(err, &ref) || !errors.Is(err, ErrTooLong) || len(ref.Reasons) != 3 ||
		!strings.Contains(err.Error(), "section notes is") || !strings.Contains(err.Error(), "done-when line 2 is 61 words") ||
		!strings.Contains(err.Error(), "done-when line 3 is 65 words") {
		t.Fatalf("filing with a long section and two long lines: %v", err)
	}
	if err := file("t1", map[string]string{"spec": strings.Repeat("x", SectionMax), "notes": words(DoneWhenWords + 20), "done-when": words(DoneWhenWords)}); err != nil {
		t.Fatalf("filing at the limits: %v", err)
	}

	base := func(task, sec string) string {
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks[task].Sections[sec].Current.ID
	}
	patch := func(task, sec, text string) error {
		if _, err := g.Missed(task); err != nil {
			t.Fatal(err)
		}
		_, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: task, Section: sec, Base: base(task, sec), Text: text})
		return err
	}
	if err := patch("t1", "spec", big); !errors.Is(err, ErrTooLong) {
		t.Fatalf("patch growing a section past the cap: %v", err)
	}
	if err := patch("t1", "done-when", words(DoneWhenWords)+"\n"+words(DoneWhenWords+1)); !errors.Is(err, ErrTooLong) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("patch adding a long line: %v", err)
	}

	// An imported task arrives long through the batch, and an agent may tick
	// a box in it without shortening it.
	long := strings.Repeat("y", 2*SectionMax) + "\n" + words(DoneWhenWords+10)
	if _, _, err := g.AppendBatch(w, []kernel.Event{{Kind: kernel.KindFile, Task: "imp", Sections: map[string]string{"spec": "imported", "done-when": long}}}, 1); err != nil {
		t.Fatalf("the import's batch: %v", err)
	}
	if err := patch("imp", "done-when", strings.Replace(long, "y", "z", 1)); err != nil {
		t.Fatalf("an edit that does not lengthen a long section: %v", err)
	}
	if err := patch("imp", "done-when", long+"y"); !errors.Is(err, ErrTooLong) {
		t.Fatalf("an edit that lengthens a long section: %v", err)
	}

	// A patch that cuts a long section to a stub can be undone: the old text
	// goes back, though nothing longer than it does.
	if err := patch("imp", "done-when", "stub"); err != nil {
		t.Fatalf("cutting a long section short: %v", err)
	}
	if err := patch("imp", "done-when", "stub, edited"); err != nil {
		t.Fatal(err)
	}
	if err := patch("imp", "done-when", long); err != nil {
		t.Fatalf("putting back the text a patch cut short: %v", err)
	}
	if err := patch("imp", "done-when", "stub"); err != nil {
		t.Fatal(err)
	}
	if err := patch("imp", "done-when", long+"y"); !errors.Is(err, ErrTooLong) {
		t.Fatalf("growing past the longest version after a cut: %v", err)
	}
}

// A filing or patch with a section named title is refused, saying the
// title is the spec's first line, alongside any other section problem in
// the same refusal. A filing without one passes.
func TestATitleSectionIsRefusedAndToldWhereTheTitleGoes(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@casey", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	g := Gate{Repo: r, Auth: keys, Store: store, Read: func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }}
	where := "title is the first line of its spec"

	_, err = g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{
		"spec": "the work", "title": "A short title", "notes": strings.Repeat("x", SectionMax+1)}})
	var ref *kernel.Refusal
	if !errors.As(err, &ref) || !errors.Is(err, ErrTitleSection) || len(ref.Reasons) != 2 || !strings.Contains(err.Error(), where) {
		t.Fatalf("filing with a title section and a long one: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": "A short title\n\nthe work"}}); err != nil {
		t.Fatalf("filing with the title in the spec: %v", err)
	}
	_, err = g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "title", Text: "A better title"})
	if !errors.Is(err, ErrTitleSection) || !strings.Contains(err.Error(), where) {
		t.Fatalf("patching a title section: %v", err)
	}
	st, _, err := rd.Read()
	if err != nil {
		t.Fatal(err)
	}
	if st.Tasks["t1"].Sections["title"] != nil {
		t.Fatal("a refused title section was written")
	}
}

// A patch that cuts a section of CutLines or more lines to under
// 1/CutFraction of its bytes is refused with both sizes named and nothing
// written, unless the gate is told the writer means it (Shrink). A short
// section, or a rewrite that keeps a fair part of the text, is no cut.
func TestAPatchThatCutsALongSectionShortIsRefusedUnlessItMeansTo(t *testing.T) {
	g, w, read := sizeGate(t)
	lines := func(n int) string {
		var b []string
		for i := range n {
			b = append(b, "a line of the imported description, number "+strings.Repeat("i", i+1))
		}
		return strings.Join(b, "\n")
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": lines(CutLines + 2), "notes": lines(CutLines - 1)}}); err != nil {
		t.Fatal(err)
	}
	cur := func(sec string) kernel.Version {
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks["t1"].Sections[sec].Current
	}
	patch := func(g Gate, sec, text string) error {
		_, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: sec, Base: cur(sec).ID, Text: text})
		return err
	}
	was := cur("spec")
	err := patch(g, "spec", "- one line meant to be added")
	var ref *kernel.Refusal
	if !errors.As(err, &ref) || !errors.Is(err, ErrCut) || !strings.Contains(err.Error(), "from 10 lines (") || !strings.Contains(err.Error(), "to 1 lines (28 bytes)") || !strings.Contains(err.Error(), "shrink") {
		t.Fatalf("a patch cutting a long section to a stub: %v", err)
	}
	if cur("spec").ID != was.ID {
		t.Fatal("a refused cut was written")
	}
	if err := patch(g, "spec", lines(4)); err != nil {
		t.Fatalf("a rewrite keeping a fair part of the text: %v", err)
	}
	if err := patch(g, "notes", "short now"); err != nil {
		t.Fatalf("cutting a section under CutLines lines: %v", err)
	}
	if err := patch(g, "spec", lines(CutLines+2)); err != nil {
		t.Fatal(err)
	}
	g.Shrink = true
	if err := patch(g, "spec", "short on purpose"); err != nil {
		t.Fatalf("a cut the writer means: %v", err)
	}
}

// A patch through a gate set to add puts its text after the section as it
// stood at the patch's base: the agent sends one line, not the whole
// section, and a long section takes it without tripping the cut check. A
// base that is no version of the section is refused; a new section takes
// the text as it is.
func TestAPatchCanAddLinesWithoutResendingTheSection(t *testing.T) {
	g, w, read := sizeGate(t)
	long := strings.TrimSpace(strings.Repeat("a line of a long imported description\n", CutLines+4))
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindFile, Task: "t1", Sections: map[string]string{"spec": long + "\n"}}); err != nil {
		t.Fatal(err)
	}
	sec := func(name string) *kernel.Section {
		st, err := read()
		if err != nil {
			t.Fatal(err)
		}
		return st.Tasks["t1"].Sections[name]
	}
	g.Adding = true
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "spec", Base: sec("spec").Current.ID, Text: "- the added line"}); err != nil {
		t.Fatalf("adding a line: %v", err)
	}
	if got := sec("spec").Current.Text; got != long+"\n- the added line" {
		t.Fatalf("the section after adding a line:\n%s", got)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "spec", Base: "nope", Text: "x"}); !errors.Is(err, ErrNoBase) {
		t.Fatalf("adding on a base that is no version: %v", err)
	}
	if _, err := g.Append(w, kernel.Event{Kind: kernel.KindPatch, Task: "t1", Section: "notes", Text: "first note"}); err != nil || sec("notes").Current.Text != "first note" {
		t.Fatalf("adding to a new section: %v", err)
	}
}

func sizeGate(t *testing.T) (Gate, kernel.Signer, func() (*kernel.State, error)) {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "--bare", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	w := kernel.Signer{Agent: "w1@casey", Key: k}
	keys := kernel.Keys{w.Agent: k.Public().(ed25519.PublicKey)}
	r := kernel.OpenRepo(dir)
	rd := kernel.NewReader(r, keys)
	store, err := view.OpenStore(dir, w.Agent)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*kernel.State, error) { st, _, err := rd.Read(); return st, err }
	return Gate{Repo: r, Auth: keys, Store: store, Read: read}, w, read
}
