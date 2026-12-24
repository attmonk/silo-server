package matrixchat

import (
	"context"
	"strconv"
	"strings"
)

// Access modes of the support configuration.
const (
	accessModeAll      = "all"
	accessModeSelected = "selected"
)

// Access is part of the encrypted, ETag-guarded support configuration.
// Keep the pre-roster pilot as the default for existing installations.
func (c Config) withDefaults() Config {
	if c.AccessMode != "" {
		return c
	}
	if pilotPair == "" {
		c.AccessMode = accessModeAll
		return c
	}
	c.AccessMode = accessModeSelected
	var ids []string
	for _, entry := range strings.Split(pilotPair, ";") {
		id, _, _ := strings.Cut(entry, ",")
		uid, _ := strconv.Atoi(id)
		if !allowsPair(pilotPair, uid, "") {
			c.Users = ""
			return c
		}
		ids = append(ids, id)
	}
	c.Users = strings.Join(ids, ",")
	return c
}

func parseIDs(value string) (map[int64]bool, error) {
	ids := map[int64]bool{}
	if value == "" {
		return ids, nil
	}
	for _, part := range strings.Split(value, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || ids[id] || len(ids) >= 500 {
			return nil, ErrInvalidConfig
		}
		ids[id] = true
	}
	return ids, nil
}

func (c Config) validateAccess() error {
	c = c.withDefaults()
	u, e := parseIDs(c.Users)
	if e != nil {
		return e
	}
	g, e := parseIDs(c.Groups)
	if e != nil {
		return e
	}
	if c.AccessMode != accessModeSelected && c.AccessMode != accessModeAll || c.Enabled && c.AccessMode == accessModeSelected && len(u)+len(g) == 0 {
		return ErrInvalidConfig
	}
	return nil
}

func (s *Service) allowed(ctx context.Context, c Config, id int, mxid string) bool {
	c = c.withDefaults()
	if !c.Enabled || c.validateAccess() != nil {
		return false
	}
	// Preserve the original pilot's explicit Matrix mappings for those accounts.
	if mxid != "" && pilotPair != "" && allowsPair(pilotPair, id, "") && !allowsPair(pilotPair, id, mxid) {
		return false
	}
	if c.AccessMode == accessModeAll {
		return true
	}
	users, _ := parseIDs(c.Users)
	if users[int64(id)] {
		return true
	}
	groups, _ := parseIDs(c.Groups)
	if len(groups) == 0 || s.store.pool == nil {
		return false
	}
	var group int64
	err := s.store.pool.QueryRow(ctx, "SELECT access_group_id FROM users WHERE id=$1 AND enabled", id).Scan(&group)
	return err == nil && groups[group]
}

func (s *Service) Visible(ctx context.Context, id int) (bool, error) {
	c, err := s.Configuration(ctx)
	if err != nil {
		return false, err
	}
	if id <= 0 {
		return false, nil
	}
	return s.allowed(ctx, c, id, "") && c.Revision != "" && c.validate() == nil, nil
}
