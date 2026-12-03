package derive

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fake(out string) Runner {
	return func(string, ...string) ([]byte, error) { return []byte(out), nil }
}

// Only completed red check runs are gaps, once each however often re-run;
// pending, passing, skipped and neutral runs are not.
func TestOnlyRedChecksAreGaps(t *testing.T) {
	out := `{"name":"test","status":"completed","conclusion":"failure","html_url":"u1"}
{"name":"test","status":"completed","conclusion":"failure","html_url":"u2"}
{"name":"lint","status":"completed","conclusion":"success","html_url":"u3"}
{"name":"e2e","status":"in_progress","conclusion":"","html_url":"u4"}
{"name":"docs","status":"completed","conclusion":"skipped","html_url":"u5"}
{"name":"build","status":"completed","conclusion":"timed_out","html_url":"u6"}
`
	gaps, err := Checks(fake(out), "o/r", "abc123")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range gaps {
		got = append(got, g.Source)
	}
	if want := []string{"check:build@abc123", "check:test@abc123"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("gaps %v, want %v", got, want)
	}
}

// An open PR untouched for the age limit is a gap; a fresher one or a draft
// is not.
func TestStalePRsAreGapsDraftsAndFreshOnesAreNot(t *testing.T) {
	now := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	out := `[{"number":7,"title":"old","updatedAt":"2026-10-01T00:00:00Z","isDraft":false,"url":"u7"},
{"number":8,"title":"new","updatedAt":"2026-11-20T00:00:00Z","isDraft":false,"url":"u8"},
{"number":9,"title":"draft","updatedAt":"2026-09-01T00:00:00Z","isDraft":true,"url":"u9"}]`
	gaps, err := StalePRs(fake(out), "o/r", now, 14*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || gaps[0].Source != "pr-stale:7" || !strings.Contains(gaps[0].Title, "51 days") {
		t.Fatalf("gaps %+v", gaps)
	}
}

// A gaps file with a misspelt field is refused. Read leniently, it would
// come back as gaps with empty sources.
func TestGapsFileRefusesUnknownFields(t *testing.T) {
	if _, err := File([]byte(`[{"sorce":"check:x@1"}]`)); err == nil {
		t.Fatal("misspelt field accepted")
	}
	gaps, err := File([]byte(`[{"source":"check:x@1","title":"x","priority":2}]`))
	if err != nil || len(gaps) != 1 || gaps[0].Priority != 2 {
		t.Fatalf("%+v %v", gaps, err)
	}
}

// A branch of origin with commits citing a task, no open pull request and
// no commit for the age limit is a gap, named by its branch so every tick
// derives the same one; a fresh branch, one with an open pull request, one
// whose commits cite no task, and main are not.
func TestAStrandedBranchCitingATaskIsAGap(t *testing.T) {
	now := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	old, fresh := now.Add(-20*24*time.Hour).Unix(), now.Add(-2*24*time.Hour).Unix()
	logs := map[string]string{
		"origin/HEAD..origin/old-task":   "Fix the thing\n\nTask: t1\n\nAnd more\n\nTask: t2\nTask: t1\n",
		"origin/HEAD..origin/fresh-task": "Wip\n\nTask: t3\n",
		"origin/HEAD..origin/old-pr":     "Done\n\nTask: t4\n",
		"origin/HEAD..origin/old-notask": "Tidy up\n",
	}
	run := func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "gh":
			return []byte(`[{"headRefName":"old-pr"}]`), nil
		case args[2] == "for-each-ref":
			return []byte(fmt.Sprintf("HEAD %d\nmain %d\nold-task %d\nfresh-task %d\nold-pr %d\nold-notask %d\n", old, old, old, fresh, old, old)), nil
		case args[2] == "log":
			return []byte(logs[args[4]]), nil
		}
		return nil, fmt.Errorf("unexpected %s %v", name, args)
	}
	gaps, err := StrandedBranches(run, "/code", "o/r", now, 14*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) != 1 || gaps[0].Source != "branch-stranded:old-task" || !strings.Contains(gaps[0].Title, "for t1, t2, no pull request") || !strings.Contains(gaps[0].Title, "20 days") {
		t.Fatalf("gaps %+v", gaps)
	}
}

// The adapters' commands (gh) never see tafereel's secrets.
func TestAnAdaptersCommandSeesNoneOfTafereelsSecrets(t *testing.T) {
	t.Setenv("TAFEREEL_GITHUB_TOKEN", "sekrit-github")
	t.Setenv("LINEAR_API_KEY", "sekrit-linear")
	out, err := Exec("env")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "PATH=") || strings.Contains(string(out), "sekrit") {
		t.Fatalf("an adapter's environment:\n%s", out)
	}
}
