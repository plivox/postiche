package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func load(t *testing.T, yaml string) (*Config, error) {
	t.Helper()

	path := ""

	if yaml != "" {
		path = filepath.Join(t.TempDir(), "postiche.yml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// No postiche.yml from the current directory.
	t.Chdir(t.TempDir())

	return Load(path, pflag.NewFlagSet("test", pflag.ContinueOnError))
}

func TestAccounts(t *testing.T) {
	for _, tt := range []struct {
		name, env, yaml string
		want            []AccountConfig
	}{
		{name: "none"},
		{
			name: "env",
			env:  "*:ecopro, bob@dev.test:p:w\n alice@dev.test:x,",
			want: []AccountConfig{
				{"*", "ecopro"},
				{"bob@dev.test", "p:w"},
				{"alice@dev.test", "x"},
			},
		},
		{
			name: "yaml list",
			yaml: "accounts:\n" +
				"  - address: '*@dev.test'\n    password: secret\n" +
				"  - bob@dev.test:pw\n",
			want: []AccountConfig{{"*@dev.test", "secret"}, {"bob@dev.test", "pw"}},
		},
		{
			name: "yaml string",
			yaml: "accounts: '*:secret'\n",
			want: []AccountConfig{{"*", "secret"}},
		},
		{
			name: "env over yaml",
			env:  "*:fromenv",
			yaml: "accounts:\n  - address: '*'\n    password: fromyaml\n",
			want: []AccountConfig{{"*", "fromenv"}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.env != "" {
				t.Setenv("POSTICHE_ACCOUNTS", tt.env)
			}

			cfg, err := load(t, tt.yaml)
			if err != nil {
				t.Fatal(err)
			}

			if len(cfg.Accounts) != 0 || len(tt.want) != 0 {
				if !reflect.DeepEqual(cfg.Accounts, tt.want) {
					t.Errorf("got %+v, want %+v", cfg.Accounts, tt.want)
				}
			}
		})
	}
}

func TestAccountsInvalid(t *testing.T) {
	for _, env := range []string{"*", "*:", ":secret"} {
		t.Setenv("POSTICHE_ACCOUNTS", env)

		_, err := load(t, "")
		if err == nil {
			t.Errorf("%q: no error", env)

			continue
		}

		if strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: the error shows the password: %v", env, err)
		}
	}
}

func TestClientURL(t *testing.T) {
	for address, want := range map[string]string{
		"127.0.0.1:8025": "http://127.0.0.1:8025",
		"0.0.0.0:8025":   "http://127.0.0.1:8025",
		":8025":          "http://127.0.0.1:8025",
		"[::]:8025":      "http://127.0.0.1:8025",
		"mail:8025":      "http://mail:8025",
	} {
		if got := (APIConfig{Address: address}).ClientURL(); got != want {
			t.Errorf("%s: got %s, want %s", address, got, want)
		}
	}

	if got := (APIConfig{Address: ":8025", URL: "http://x"}).ClientURL(); got != "http://x" {
		t.Errorf("url: got %s", got)
	}
}
