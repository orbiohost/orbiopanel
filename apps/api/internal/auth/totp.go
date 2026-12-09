package auth

import (
	"crypto/subtle"
	"errors"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	totpPeriod = 30
	totpSkew   = 1 // accept the previous and next 30 s step
	totpDigits = otp.DigitsSix
)

// ErrTOTPInvalid is returned for a wrong or malformed code.
var ErrTOTPInvalid = errors.New("invalid_code")

// TOTPKey is a freshly generated secret.
type TOTPKey struct {
	Secret string // base32
	URL    string // otpauth:// URI for QR codes
}

// GenerateTOTP creates a new 160-bit TOTP secret for account.
func GenerateTOTP(issuer, account string) (TOTPKey, error) {
	k, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: account,
		Period:      totpPeriod,
		Digits:      totpDigits,
		Algorithm:   otp.AlgorithmSHA1, // the only algorithm every authenticator app supports
		SecretSize:  20,
	})
	if err != nil {
		return TOTPKey{}, err
	}
	return TOTPKey{Secret: k.Secret(), URL: k.URL()}, nil
}

// MatchTOTP checks code against secret at time now and returns the matched
// time step. The caller must persist the step and reject any step <= the last
// one used (see ConsumeTOTPStep), which makes every code single-use.
func MatchTOTP(secret, code string, now time.Time) (int64, error) {
	if len(code) != 6 {
		return 0, ErrTOTPInvalid
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, ErrTOTPInvalid
		}
	}
	opts := totp.ValidateOpts{Period: totpPeriod, Digits: totpDigits, Algorithm: otp.AlgorithmSHA1}
	base := now.Unix() / totpPeriod
	matched := int64(-1)
	// Check every window without early exit so timing does not reveal which step matched.
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		step := base + d
		want, err := totp.GenerateCodeCustom(secret, time.Unix(step*totpPeriod, 0), opts)
		if err != nil {
			return 0, ErrTOTPInvalid
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && matched < 0 {
			matched = step
		}
	}
	if matched < 0 {
		return 0, ErrTOTPInvalid
	}
	return matched, nil
}
