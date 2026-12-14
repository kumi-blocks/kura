package domain

import "testing"

func TestApplyChangesReportsWhetherSomethingChanged(t *testing.T) {
	holder := Holder{Name: "a", Status: HolderStatusActive, Metadata: map[string]string{"k": "v"}}
	same, name := "a", "b"
	active, inactive := HolderStatusActive, HolderStatusInactive
	cases := map[string]struct {
		changes HolderChanges
		want    bool
	}{
		"same name":      {HolderChanges{Name: &same}, false},
		"same status":    {HolderChanges{Status: &active}, false},
		"same metadata":  {HolderChanges{Metadata: map[string]string{"k": "v"}}, false},
		"new name":       {HolderChanges{Name: &name}, true},
		"deactivated":    {HolderChanges{Status: &inactive}, true},
		"new metadata":   {HolderChanges{Metadata: map[string]string{"k": "w"}}, true},
		"empty metadata": {HolderChanges{Metadata: map[string]string{}}, true},
	}
	for label, tc := range cases {
		if _, changed := holder.ApplyChanges(tc.changes); changed != tc.want {
			t.Errorf("%s: changed = %v", label, changed)
		}
	}
}
