package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kyleking/aragonite/hermetic"

	"github.com/kyleking/taime-keeper/internal/scenario"
)

func TestMain(m *testing.M) {
	hermetic.Main(m, hermetic.App("taime-keeper"), hermetic.Shared("tk.db*"))
}

func TestRun(t *testing.T) {
	t.Parallel()

	db := filepath.Join(t.TempDir(), "nested", "tk.db")
	exec := func(args ...string) (string, error) {
		var out bytes.Buffer

		err := run(context.Background(), args, &out, &bytes.Buffer{})

		return out.String(), err
	}

	out, err := exec("-list")
	if err != nil {
		t.Fatal(err)
	}

	for _, sc := range scenario.All() {
		if !strings.Contains(out, sc.Name) {
			t.Errorf("-list omits %s:\n%s", sc.Name, out)
		}
	}

	out, err = exec("-db", db, "busy")
	if err != nil {
		t.Fatal(err)
	}

	if want := "export TK_DB='" + db + "'\nexport TK_PROJECT=" + scenario.ProjectKey + "\n"; out != want {
		t.Errorf("exports = %q, want %q", out, want)
	}

	if _, err := exec("-db", db, "busy"); err == nil || !strings.Contains(err.Error(), "-force") {
		t.Errorf("reseeding an existing database: err = %v, want a -force hint", err)
	}

	if _, err := exec("-force", "-db", db, "empty"); err != nil {
		t.Errorf("-force reseed: %v", err)
	}

	if _, err := exec("-db", filepath.Join(t.TempDir(), "x.db"), "no-such"); err == nil {
		t.Error("unknown scenario succeeded")
	}
}
