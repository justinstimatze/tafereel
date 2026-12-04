package gate

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/justinstimatze/tafereel/internal/kernel"
)

// Every listed kind is recognised. Each sample is built at run time, so no
// key-shaped literal sits in the source.
func TestEachKeyKindIsRecognised(t *testing.T) {
	r := strings.Repeat
	for kind, text := range map[string]string{
		"GitHub token":                    "gh" + "o_" + r("aB3", 12),
		"GitLab token":                    "glp" + "at-" + r("xY7_", 5),
		"Anthropic key":                   "sk-" + "ant-" + r("aB3", 10),
		"OpenAI key":                      "use sk-" + "proj-" + r("Ab9_", 12) + " here",
		"Stripe live key":                 "rk_" + "live_" + r("Zz9", 8),
		"Linear key":                      "lin_" + "api_" + r("Ab12", 10),
		"AWS access key id":               "AK" + "IA" + r("Q7", 8),
		"AWS secret key":                  "aws_secret_" + "access_key = " + r("aB3/", 10),
		"Slack token":                     "xo" + "xb-" + r("12ab", 4),
		"Google API key":                  "AI" + "za" + r("Ab3", 11) + "xy",
		"private key":                     "-----BEGIN RSA " + "PRIVATE KEY-----",
		"password in a connection string": "postgres://app:" + "Hunter2x" + "@db.internal:5432/main",
	} {
		if got := shapeOf(text); got != kind {
			t.Errorf("%s: recognised as %q", kind, got)
		}
	}
	if got := shapeOf("sk-" + r("Ab3x", 12)); got != "OpenAI key" {
		t.Errorf("a 48-character sk- key: %q", got)
	}
}

// A key wrapped in base64, as a config blob or a pasted header carries it,
// is recognised and named as base64, never echoed.
func TestABase64WrappedKeyIsRefused(t *testing.T) {
	key := "gh" + "p_" + strings.Repeat("Q7", 18)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		wrapped := enc.EncodeToString([]byte(`{"token":"` + key + `"}`))
		err := keyShaped(map[string]string{"text": "config: " + wrapped})
		if !errors.Is(err, ErrKeyShaped) || !strings.Contains(err.Error(), "GitHub token (base64)") || strings.Contains(err.Error(), wrapped) || strings.Contains(err.Error(), key) {
			t.Fatalf("base64-wrapped key: %v", err)
		}
	}
}

// Text that sits near a key's shape passes: hashes, ids, paths, kebab
// names, binary base64 and a connection string with a placeholder password.
func TestProseThatLooksNearAKeyIsAllowed(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x01\x00\x00\x00\x01\x00\x08\x06\x00\x00\x00\x5c\x72\xa8\x66\xff\xfe"))
	cases := []string{
		"fixed in commit be38e2d4f0a1c2b3d4e5f60718293a4b5c6d7e8f",
		"request 3f1c9a2e-7b4d-4e8a-9c1f-0a2b3c4d5e6f failed",
		"logo " + png,
		"see https://example.com/acme/issues/blob/main/DESIGN.md",
		"mail dev@host.example or ssh git@example.com",
		"we use sk-learn here, and sk-learn-preprocessing-pipeline-helpers too",
		"import example.com/modelcontextprotocol/go-sdk/mcp",
		"DATABASE_URL=postgres://app:password@localhost:5432/main",
		"postgres://app:<secret>@db/main and redis://u:${REDIS_PASS}@cache",
		"Authorization: Bearer <token>",
		"internal/kernel/refold_incremental_snapshot_reader_test.go",
		"MixedCaseIdentifiersLikeTestTheToolListStaysInsideItsTokenBudget",
	}
	for _, text := range cases {
		if err := keyShaped(map[string]string{"text": text}); err != nil {
			t.Errorf("%q refused: %v", text, err)
		}
	}
}

// A batch, the path the Linear import writes through, refuses a key in any
// of its events and names every one at once.
func TestAKeyInABatchIsRefusedWithEveryReason(t *testing.T) {
	g, s := batchFixture(t)
	gh := "gh" + "p_" + strings.Repeat("Q7", 18)
	first, last := file("t1", ""), file("t3", "")
	first.Sections["spec"] = "imported: " + gh
	last.Sections["spec"] = "xo" + "xb-" + strings.Repeat("12ab", 4)
	_, _, err := g.AppendBatch(s, []kernel.Event{first, file("t2", ""), last}, 100)
	if !errors.Is(err, ErrKeyShaped) || !strings.Contains(err.Error(), "event 0") || !strings.Contains(err.Error(), "event 2") || strings.Contains(err.Error(), gh) {
		t.Fatalf("want events 0 and 2 refused without the value: %v", err)
	}
	if st, _ := g.Read(); st.Tasks["t2"] != nil {
		t.Fatal("a refused batch wrote some of its events")
	}
}
