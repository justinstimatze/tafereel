package gate

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// An answer written as Q1 is stored naming the ask Q1 was when it was
// written, by that ask's id: an ask that arrives later but folds earlier
// (a clock behind) takes the number Q1, and the answer still closes the
// question it answered.
func TestAnAnswerNamesTheAskItAnsweredEvenIfAnotherAskArrivesFirst(t *testing.T) {
	g, s := batchFixture(t)
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	other := kernel.Signer{Agent: "work", Key: k}
	keys := g.Auth.(kernel.Keys)
	keys["work"] = k.Public().(ed25519.PublicKey)
	clock := int64(200)
	g.Now = func() int64 { return clock }
	if _, _, err := g.AppendBatch(s, []kernel.Event{file("t1", "")}, clock); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Append(s, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "Which region?"}); err != nil {
		t.Fatal(err)
	}
	clock = 201
	if _, err := g.Append(s, kernel.Event{Kind: kernel.KindAnswer, Task: "t1", Answers: "Q1", Text: "us-east"}); err != nil {
		t.Fatal(err)
	}
	clock = 150 // another writer, whose clock runs behind
	if _, err := g.Append(other, kernel.Event{Kind: kernel.KindAsk, Task: "t1", Text: "Keep the flag?"}); err != nil {
		t.Fatal(err)
	}
	st, _ := g.Read()
	qs := st.Tasks["t1"].Questions
	if len(qs) != 2 || qs[0].Text != "Keep the flag?" || qs[1].Text != "Which region?" {
		t.Fatalf("questions %+v", qs)
	}
	if qs[0].Answer != nil || qs[1].Answer == nil || qs[1].Answer.Text != "us-east" {
		t.Fatalf("the answer closed the wrong question: Q1 %+v, Q2 %+v", qs[0].Answer, qs[1].Answer)
	}
}
