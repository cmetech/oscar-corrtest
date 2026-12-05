package scenario

import "testing"

func TestPreferNotifierReplacesMissingDefault(t *testing.T) {
	got := PreferNotifier(Builtin("parent_child"), []string{"ops-webhook"})
	for _, item := range got.Cases {
		if len(item.TagForNotifiers) != 1 || item.TagForNotifiers[0] != "ops-webhook" {
			t.Fatalf("case %s tags %v", item.Name, item.TagForNotifiers)
		}
	}
	if Builtin("parent_child").Cases[0].TagForNotifiers[0] != "email" {
		t.Fatal("builtin mutated")
	}
	for _, available := range [][]string{nil, {}, {"x", "email"}} {
		if PreferNotifier(Builtin("parent_child"), available).Cases[0].TagForNotifiers[0] != "email" {
			t.Fatalf("available %v replaced email", available)
		}
	}
}
