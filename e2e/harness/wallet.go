package harness

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func TapAmulet(walletURL, user, devToken, amount string) error {
	token, err := signAs(user, devToken)
	if err != nil {
		return err
	}
	wallet := Ledger{URL: walletURL, Token: token}
	return wallet.call(http.MethodPost, "/api/validator/v0/wallet/tap",
		map[string]string{"amount": amount, "command_id": rand.Text()}, &struct{}{})
}

func signAs(user, devToken string) (string, error) {
	parts := strings.Split(devToken, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	claims := map[string]any{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", err
	}
	claims["sub"] = user
	if payload, err = json.Marshal(claims); err != nil {
		return "", err
	}
	signed := parts[0] + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte("unsafe"))
	mac.Write([]byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
