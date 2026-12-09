package kernel

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// A tip kept from one listing of the workspace's refs does not keep that
// whole listing alive. A slim reader keeps the tips of refs that did not move
// from read to read, so a server that wrote often held another listing of
// every ref for each write (half a MB on a workspace of 8,000 refs).
func TestATipKeptFromAListingDoesNotKeepTheListing(t *testing.T) {
	r := newRepo(t)
	blob, err := r.git("x", "hash-object", "-w", "--stdin")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&b, "create refs/tafereel/test/a-long-enough-ref-name-%05d %s\n", i, strings.TrimSpace(blob))
	}
	if _, err := r.git(b.String(), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	var kept []string
	before := heap()
	for i := 0; i < 40; i++ {
		tips, _, err := r.Tips("refs/tafereel/")
		if err != nil {
			t.Fatal(err)
		}
		kept = append(kept, tips["refs/tafereel/test/a-long-enough-ref-name-00007"])
		for ref := range tips {
			if strings.HasSuffix(ref, "-00011") {
				kept = append(kept, ref)
			}
		}
	}
	// 40 listings of 4,000 refs are about 16 MB; 40 oids and names are 4 KB.
	if grew := int64(heap()) - int64(before); grew > 4<<20 {
		t.Fatalf("keeping 40 tips kept %d MB", grew>>20)
	}
	runtime.KeepAlive(kept)
}
