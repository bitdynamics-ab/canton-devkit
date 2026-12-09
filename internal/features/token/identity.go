package token

import "github.com/bitdynamics-ab/canton-devkit/internal/platform/splice"

const DefaultRole = string(splice.RoleAppProvider)

func Roles() []string {
	return []string{
		string(splice.RoleAppProvider),
		string(splice.RoleAppUser),
		string(splice.RoleSV),
	}
}

func ValidRole(role string) bool {
	for _, r := range Roles() {
		if r == role {
			return true
		}
	}
	return false
}
