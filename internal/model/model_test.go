package model

import "testing"

func TestPriorityRename(t *testing.T) {
	for _, s := range []string{"priority", "inner"} { // "inner" is the old name, still accepted
		if got, err := ParseTier(s); err != nil || got != TierPriority {
			t.Errorf("ParseTier(%q) = %v, %v; want priority", s, got, err)
		}
	}
	if TierPriority.String() != "priority" {
		t.Errorf("TierPriority.String() = %q", TierPriority.String())
	}
}
