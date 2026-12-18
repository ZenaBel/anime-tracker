package clipboard

import (
	"reflect"
	"testing"
)

func TestCommandsPicksInstalledToolsInOrder(t *testing.T) {
	have := func(names ...string) func(string) bool {
		return func(b string) bool {
			for _, n := range names {
				if n == b {
					return true
				}
			}
			return false
		}
	}
	got := commands("linux", have("xsel", "wl-paste"))
	want := [][]string{{"wl-paste", "--no-newline"}, {"xsel", "--clipboard", "--output"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("linux = %v, want %v", got, want)
	}
	if got := commands("linux", have()); len(got) != 0 {
		t.Errorf("no tools installed should give no commands, got %v", got)
	}
	if got := commands("darwin", have("pbpaste")); len(got) != 1 || got[0][0] != "pbpaste" {
		t.Errorf("darwin = %v", got)
	}
	if got := commands("windows", have("powershell")); len(got) != 1 {
		t.Errorf("windows = %v", got)
	}
}
