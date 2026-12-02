package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// srcDir is the package's source directory, for tests that read source
// files: TestMain moves the working directory away from it.
var srcDir string

// TestMain runs the gate tests from a scratch directory, since a Gate built
// without a Store keeps its read state under seen/ relative to the working
// directory, and fails the run if any of it lands in the source tree.
func TestMain(m *testing.M) {
	src, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	srcDir = src
	tmp, err := os.MkdirTemp("", "gate-cwd-")
	if err != nil {
		panic(err)
	}
	if err := os.Chdir(tmp); err != nil {
		panic(err)
	}
	code := m.Run()
	os.Chdir(src)
	os.RemoveAll(tmp)
	if _, err := os.Stat(filepath.Join(src, "seen")); err == nil {
		fmt.Println("FAIL: the gate tests left seen/ in the source tree")
		code = 1
	}
	os.Exit(code)
}
