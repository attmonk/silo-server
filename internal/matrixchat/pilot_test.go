package matrixchat

import "testing"

func TestPrivatePilot(t *testing.T) {
	const pair = "42,@alice:example.org"
	for _, tc := range []struct {
		restriction string
		user        int
		identity    string
		want        bool
	}{
		{"", 0, "", true}, {pair, 0, "", false}, {pair, 42, "", true}, {pair, 42, "@alice:example.org", true}, {pair, 42, "@bob:example.org", false}, {pair, 43, "@alice:example.org", false}, {"42,", 42, "", false}, {"42,alice", 42, "", false}, {"bad", 42, "", false},
	} {
		if allowsPair(tc.restriction, tc.user, tc.identity) != tc.want {
			t.Errorf("unexpected access decision for %+v", tc)
		}
	}
}

func TestPilotPairIsolation(t *testing.T) {
	const roster = "42,@alice:example.org;43,@bob:example.org"
	for id, expected := range map[int]string{42: "@alice:example.org", 43: "@bob:example.org"} {
		if !allowsPair(roster, id, "") || !allowsPair(roster, id, expected) {
			t.Fatal("missing enrolled account")
		}
	}
	if allowsPair(roster, 42, "@bob:example.org") || allowsPair(roster, 43, "@alice:example.org") || allowsPair(roster, 44, "") {
		t.Fatal("cross-account access")
	}
	for _, suffix := range []string{";", ";44,@alice:example.org", ";43,@other:example.org", ";044,@other:example.org", ";garbage"} {
		if allowsPair(roster+suffix, 42, "") {
			t.Fatal("invalid roster accepted")
		}
	}
}
