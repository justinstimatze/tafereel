package mcpserver

import (
	"strings"
	"testing"
)

// A trial agent on the plugin worked from the server's instructions alone and
// had its first tick refused for want of a citation; the instructions say so
// up front.
func TestTheInstructionsNameTheCitationATickedLineNeeds(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if in := cs.InitializeResult().Instructions; !strings.Contains(in, "commit:<sha>") || !strings.Contains(in, "typed citation") {
		t.Fatalf("instructions: %q", in)
	}
}

// A fleet whose CI runs outlast the default lease released mid-task with a
// handoff; renew takes any ttl, and the instructions say to use it.
func TestTheInstructionsSayToRenewForALongWaitRatherThanRelease(t *testing.T) {
	f := newFixture(t, "t1")
	cs, _ := connect(t, f)
	if in := cs.InitializeResult().Instructions; !strings.Contains(in, "renew with a ttl that covers it rather than releasing") {
		t.Fatalf("instructions: %q", in)
	}
}
