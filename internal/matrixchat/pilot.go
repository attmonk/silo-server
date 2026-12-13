package matrixchat

import (
	"strconv"
	"strings"
)

// Private staging images supply a single Silo ID and Matrix ID via -ldflags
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
	id, expected, ok := strings.Cut(pair, ",")
	_, server, hasServer := strings.Cut(expected, ":")
	return ok && userID > 0 && strconv.Itoa(userID) == id && hasServer && server != "" && validUserID(expected, server) && (mxid == "" || expected == mxid)
}
