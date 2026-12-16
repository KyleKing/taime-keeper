package tui_test

import (
	"fmt"
	"testing"

	"github.com/kyleking/taime-keeper/internal/tui/tuitest"
)

type size struct{ w, h int }

func (s size) String() string { return fmt.Sprintf("%dx%d", s.w, s.h) }

var (
	small = size{80, 24}
	mid   = size{100, 30}
	large = size{120, 40}
)

// TestFrames pins what each scenario draws at the sizes a terminal opens at.
func TestFrames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		scenario string
		keys     []string
		size     size
	}{
		{"busy inbox", "busy", nil, small},
		{"busy inbox", "busy", nil, large},
		{"busy inbox question", "busy", []string{"j"}, large},
		{"busy inbox narrow detail", "busy", []string{"j", "enter"}, small},
		{"busy goals", "busy", []string{"2"}, small},
		{"busy goals", "busy", []string{"2"}, large},
		{"busy goal selected", "busy", []string{"2", "j"}, large},
		{"empty inbox", "empty", []string{"1"}, mid},
		{"empty goals", "empty", nil, mid},
		{"inbox answering", "inbox", []string{"j", "enter", "s", "h", "i", "p"}, large},
		{"inbox overview", "inbox", nil, mid},
		{"late goals", "late", []string{"2"}, large},
		{"long inbox", "long", nil, large},
		{"long goals", "long", []string{"2", "j"}, large},
		{"work placeholder", "busy", []string{"3"}, mid},
		{"legend", "busy", []string{"?"}, large},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %s", tt.name, tt.size), func(t *testing.T) {
			t.Parallel()

			f := open(t, tt.scenario)
			tuitest.AssertGolden(t, f.run(t, tt.size.w, tt.size.h, tt.keys...))
		})
	}
}
