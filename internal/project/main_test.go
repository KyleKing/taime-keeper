package project_test

import (
	"testing"

	"github.com/kyleking/aragonite/hermetic"
)

func TestMain(m *testing.M) {
	hermetic.Main(m, hermetic.App("taime-keeper"), hermetic.Shared("tk.db*"))
}
