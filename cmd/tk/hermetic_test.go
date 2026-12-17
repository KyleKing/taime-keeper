package main_test

import (
	"path/filepath"
	"testing"

	"github.com/kyleking/aragonite/hermetic"
)

func TestEveryPackageIsHermetic(t *testing.T) {
	t.Parallel()

	hermetic.RequireEveryPackage(t, filepath.Join("..", ".."))
}
