package config

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/go-viper/mapstructure/v2"
)

// AccountConfig is an account that serve creates at startup, or whose
// password it updates.
type AccountConfig struct {
	Address  string `mapstructure:"address"`
	Password string `mapstructure:"password"`
}

// ParseAccounts parses accounts written "address:password", separated by
// commas or new lines, as in POSTICHE_ACCOUNTS="*:secret,bob@dev.test:pw".
// The password is what follows the first colon.
func ParseAccounts(s string) ([]AccountConfig, error) {
	var accounts []AccountConfig

	for entry := range strings.FieldsFuncSeq(s, func(r rune) bool {
		return r == ',' || r == '\n'
	}) {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}

		a, err := ParseAccount(entry)
		if err != nil {
			return nil, err
		}

		accounts = append(accounts, a)
	}

	return accounts, nil
}

// ParseAccount parses one account written "address:password".
func ParseAccount(s string) (AccountConfig, error) {
	address, password, ok := strings.Cut(strings.TrimSpace(s), ":")

	a := AccountConfig{
		Address:  strings.TrimSpace(address),
		Password: password,
	}

	if !ok || a.Address == "" || a.Password == "" {
		// The entry holds a password: do not print it.
		return a, fmt.Errorf("account %q: want address:password", a.Address)
	}

	return a, nil
}

var (
	accountType  = reflect.TypeFor[AccountConfig]()
	accountsType = reflect.TypeFor[[]AccountConfig]()
)

// accountsHook decodes the accounts from a string, such as the
// POSTICHE_ACCOUNTS variable, as well as from a YAML list.
func accountsHook() mapstructure.DecodeHookFuncType {
	return func(from, to reflect.Type, data any) (any, error) {
		s, ok := data.(string)
		if !ok || from.Kind() != reflect.String {
			return data, nil
		}

		switch to {
		case accountsType:
			return ParseAccounts(s)
		case accountType:
			return ParseAccount(s)
		}

		return data, nil
	}
}
