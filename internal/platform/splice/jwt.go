package splice

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Four independent locations in the upstream Splice tree
// (canton-network/splice → cluster/compose/localnet/) all use the
// literal "unsafe" — no quoting variations, no whitespace, no encoding.
//
//  1. env/common.env:
//     SPLICE_APP_UI_UNSAFE_SECRET=${SPLICE_APP_UI_UNSAFE_SECRET:-unsafe}
//
//  2. conf/canton/{sv,app-provider,app-user}/app-auth.conf:
//     type   = unsafe-jwt-hmac-256
//     secret = "unsafe"
//
//  3. conf/splice/{sv,app-provider,app-user}/app-auth.conf:
//     algorithm = "hs-256-unsafe"
//     secret    = "unsafe"
//
//  4. docker/console/entrypoint.sh:
//     jwt-cli encode hs256 --s unsafe --p '{"sub": "..", "aud": ".."}'
//
// The Splice config labels "unsafe-jwt-hmac-256" and "hs-256-unsafe"
// are just internal naming — the wire algorithm is plain HS256
// (HMAC-SHA-256).
const localNetUnsafeDevOnlySecret = "unsafe"

const DevSecretWarning = "warning: signing JWTs with Splice LocalNet's hardcoded " +
	`"unsafe" dev secret. Tokens are valid ONLY against a LocalNet ` +
	"instance — never reuse this signer for production."

type Role string

const (
	RoleSV          Role = "sv"
	RoleAppProvider Role = "app-provider"
	RoleAppUser     Role = "app-user"
)

func AllRoles() []Role { return []Role{RoleSV, RoleAppProvider, RoleAppUser} }

func AllRoleNames() []string {
	roles := AllRoles()
	out := make([]string, len(roles))
	for i, r := range roles {
		out[i] = string(r)
	}
	return out
}

type CredentialInputs struct {
	Role     Role
	User     string
	Audience string
}

func LoadCredentialInputs(projectDir string) ([]CredentialInputs, error) {
	var out []CredentialInputs
	for _, r := range AllRoles() {
		envFile := filepath.Join(projectDir, "env", string(r)+"-auth-on.env")
		raw, err := readEnvMap(envFile)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", envFile, err)
		}
		user := authVar(raw, r, "VALIDATOR_USER_NAME")
		aud := authVar(raw, r, "AUDIENCE")
		if user == "" || aud == "" {
			return nil, fmt.Errorf("%s: missing AUTH_<role>_VALIDATOR_USER_NAME or AUTH_<role>_AUDIENCE", envFile)
		}
		out = append(out, CredentialInputs{Role: r, User: user, Audience: aud})
	}
	return out, nil
}

func SignToken(in CredentialInputs) (string, error) {
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	payload := map[string]interface{}{
		"sub": in.User,
		"aud": in.Audience,
	}
	hBytes, _ := json.Marshal(header)
	pBytes, _ := json.Marshal(payload)
	h64 := base64.RawURLEncoding.EncodeToString(hBytes)
	p64 := base64.RawURLEncoding.EncodeToString(pBytes)

	signingInput := h64 + "." + p64
	mac := hmac.New(sha256.New, []byte(localNetUnsafeDevOnlySecret))
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

func authVar(m map[string]string, role Role, suffix string) string {
	key := "AUTH_" + strings.ReplaceAll(strings.ToUpper(string(role)), "-", "_") + "_" + suffix
	return m[key]
}

func readEnvMap(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	out := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := stripInlineComment(line[eq+1:])
		val = stripQuotes(strings.TrimSpace(val))
		out[key] = expand(val, out)
	}
	return out, scanner.Err()
}
