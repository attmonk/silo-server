package matrixchat

import (
	"strconv"
	"strings"
)

// Private staging images supply semicolon-separated Silo ID and Matrix ID pairs via -ldflags
// -X .../matrixchat.pilotPair=123,@tester:example.org. This can only restrict
// the administrator's settings. A malformed restriction denies all access.
var pilotPair string

func PilotAllows(userID int, mxid string) bool {
	return allowsPair(pilotPair, userID, mxid)
}

func allowsPair(pair string, userID int, mxid string) bool {
	if pair == "" {
		return true
	}
	ids := make(map[int]string)
	seen := make(map[string]bool)
	for _, entry := range strings.Split(pair, ";") {
		id, expected, ok := strings.Cut(entry, ",")
		uid, err := strconv.Atoi(id)
		_, server, hasServer := strings.Cut(expected, ":")
		if !ok || err != nil || uid <= 0 || strconv.Itoa(uid) != id || !hasServer || server == "" || !validUserID(expected, server) || ids[uid] != "" || seen[expected] {
			return false
		}
		ids[uid] = expected
		seen[expected] = true
	}
	expected, ok := ids[userID]
	return ok && (mxid == "" || expected == mxid)
}
