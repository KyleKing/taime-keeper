package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kyleking/taime-keeper/internal/scenario"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "tkseed-test-")
	if err != nil {
		panic(err)
	}

	for k, v := range map[string]string{
		"HOME": root, "XDG_DATA_HOME": root + "/data", "XDG_CONFIG_HOME": root + "/config", "TMPDIR": root,
	} {
		if err := os.Setenv(k, v); err != nil {
			panic(err)
		}
	}

	code := m.Run()

	if err := os.RemoveAll(root); err != nil && code == 0 {
		code = 1
	}

	os.Exit(code)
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
