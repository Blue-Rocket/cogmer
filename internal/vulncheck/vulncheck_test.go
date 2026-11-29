package vulncheck

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// db is the Go vulnerability database govulncheck reads.
const db = "https://vuln.go.dev/index/db.json.gz"

// TestNoKnownVulnerabilityIsInCodeThisModuleCalls fails when govulncheck finds a known
// vulnerability in a function this module's code can reach, in the standard library of the
// Go that go.mod's toolchain line selects or in any module it depends on. A vulnerability
// only in a package or module this module imports, with no call to the vulnerable function,
// does not fail it. The fix is a toolchain line naming a patched Go, or a dependency raised
// to its fixed version.
func TestNoKnownVulnerabilityIsInCodeThisModuleCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("govulncheck reads the vulnerability database over the network and takes tens of seconds")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, db, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Skipf("govulncheck did not run: the vulnerability database at %s cannot be reached: %v", db, err)
	}
	resp.Body.Close()
	root := filepath.Join("..", "..")
	readSources(t, root)
	// The go command runs the toolchain go.mod names, whose standard library is the one
	// checked.
	cmd := exec.Command("go", "tool", "govulncheck", "./...")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("govulncheck: %v\n%s", err, out)
	}
}

// readSources reads go.mod, go.sum and every Go file under root. go test caches a passing
// result until a file the test read changes, so without these reads a change to a dependency
// or to code in another package would be answered from the cache without govulncheck running.
// A change to the vulnerability database alone does not clear the cache; -count=1 does.
func readSources(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if !d.IsDir() && (strings.HasSuffix(path, ".go") || d.Name() == "go.mod" || d.Name() == "go.sum") {
			_, err = os.ReadFile(path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
