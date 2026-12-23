package capability

import "testing"

const (
	use Set = 1 << iota
	read
	operate
)

func TestHasRequiresEveryWantedCapability(t *testing.T) {
	for _, test := range []struct {
		name   string
		set    Set
		wanted Set
		has    bool
	}{
		{name: "a held capability", set: use | operate, wanted: operate, has: true},
		{name: "every one of several held capabilities", set: use | operate, wanted: use | operate, has: true},
		{name: "a capability that is not held", set: use | operate, wanted: read},
		{name: "only some of the wanted capabilities", set: use, wanted: use | operate},
		{name: "the empty set holds nothing", set: 0, wanted: use},
		{name: "nothing wanted", set: use, wanted: 0, has: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.set.Has(test.wanted); got != test.has {
				t.Fatalf("Set(%b).Has(%b) = %v, want %v", test.set, test.wanted, got, test.has)
			}
		})
	}
}
