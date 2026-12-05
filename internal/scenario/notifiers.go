package scenario

import "slices"

// DefaultNotifier is the notifier name built-in scenarios use when the target's list is unknown.
const DefaultNotifier = "email"

// PreferNotifier swaps DefaultNotifier for the target's first notifier when the
// target's list is known, non-empty and lacks DefaultNotifier.
func PreferNotifier(document Scenario, available []string) Scenario {
	if len(available) == 0 || slices.Contains(available, DefaultNotifier) {
		return document
	}
	swap := func(names []string) []string {
		out := slices.Clone(names)
		for i, name := range out {
			if name == DefaultNotifier {
				out[i] = available[0]
			}
		}
		return out
	}
	document.Cases = slices.Clone(document.Cases)
	for i := range document.Cases {
		document.Cases[i].TagForNotifiers = swap(document.Cases[i].TagForNotifiers)
		document.Cases[i].SuppressForNotifiers = swap(document.Cases[i].SuppressForNotifiers)
	}
	return document
}
