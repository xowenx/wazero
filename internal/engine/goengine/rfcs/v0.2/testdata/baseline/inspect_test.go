// This test classifies existing behavior. Its PASS is not v0.2 acceptance.
package binary

import (
	"fmt"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/wasm"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestRFCInputStages(t *testing.T) {
	fixtures := os.Getenv("PROBE_FIXTURES")
	var files []string
	for _, pattern := range []string{"*.wasm", "invalid/*.wasm", "unsupported/*.wasm"} {
		paths, err := filepath.Glob(filepath.Join(fixtures, pattern))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, paths...)
	}
	if len(files) != 31 {
		t.Fatal("expected 31 files")
	}
	sort.Strings(files)
	for _, path := range files {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stage := "decode"
		m, err := DecodeModule(b, api.CoreFeaturesV2, wasm.MemoryLimitPages, false, false, false)
		if err == nil {
			stage = "validate"
			err = m.Validate(api.CoreFeaturesV2)
			if err == nil {
				stage = "accepted-by-front-end"
			}
		}
		fmt.Printf("RFC\t%s\t%d\t%s\t%v\n", strings.TrimPrefix(path, fixtures+"/"), len(b), stage, err)
	}
}
