package model

var roleTable = []struct {
	Name string
	Flag int
}{
	{"STAFF", RoleStaff},
	{"BOT", RoleBot},
	{"VERIFIED", RoleVerified},
}

// RolesFromValue returns the names of every role flag set in value.
func RolesFromValue(value int) []string {
	roles := []string{}
	for _, r := range roleTable {
		if value&r.Flag == r.Flag {
			roles = append(roles, r.Name)
		}
	}
	return roles
}

// ValueFromRoles combines role names into a bitmask. Unknown names are ignored.
func ValueFromRoles(names []string) int {
	value := 0
	for _, n := range names {
		for _, r := range roleTable {
			if r.Name == n {
				value |= r.Flag
			}
		}
	}
	return value
}
