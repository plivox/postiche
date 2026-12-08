package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// resetFlags puts every flag back to its default: cobra keeps the values of
// the previous run.
func resetFlags(cmd *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if v, ok := f.Value.(pflag.SliceValue); ok {
			_ = v.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}

		f.Changed = false
	}

	cmd.Flags().VisitAll(reset)
	cmd.PersistentFlags().VisitAll(reset)

	for _, c := range cmd.Commands() {
		resetFlags(c)
	}
}

type cli struct {
	t   *testing.T
	url string
}

func (c *cli) run(stdin string, args ...string) (string, error) {
	c.t.Helper()
	resetFlags(rootCmd)

	var out bytes.Buffer

	rootCmd.SetIn(strings.NewReader(stdin))
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(append(args, "--api-url", c.url, "--log-level", "error"))

	err := rootCmd.ExecuteContext(context.Background())

	return out.String(), err
}

func (c *cli) ok(want string, args ...string) string {
	c.t.Helper()

	out, err := c.run("", args...)
	if err != nil {
		c.t.Fatalf("%v: %v\n%s", args, err, out)
	}

	if !strings.Contains(out, want) {
		c.t.Fatalf("%v: output does not contain %q:\n%s", args, want, out)
	}

	return out
}

func TestCommands(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := httptest.NewServer(api.Handler(st, "secret"))
	defer srv.Close()

	t.Setenv("POSTICHE_API_TOKEN", "secret")

	c := &cli{t: t, url: srv.URL}

	_, err = st.Receive(context.Background(), store.Envelope{
		From: "app@dev.test",
		To:   []string{"bob@dev.test"},
		Raw: []byte("From: App <app@dev.test>\r\nSubject: Welcome\r\n\r\n" +
			"Hello Bob\r\n"),
	})
	if err != nil {
		t.Fatal(err)
	}

	c.ok("pending", "queue", "list")

	out, err := c.run("pw\n", "account", "add", "*@dev.test")
	if err != nil || !strings.Contains(out, "with 1 queued message") {
		t.Fatalf("account add: %v\n%s", err, out)
	}

	c.ok("delivered to *@dev.test", "queue", "show", "1")
	c.ok("Welcome", "mail", "list", "*@dev.test")
	c.ok("Hello Bob", "mail", "fetch", "*@dev.test")
	c.ok("No new mail.", "mail", "fetch", "*@dev.test")
	c.ok(`\Seen`, "mail", "show", "*@dev.test", "1")
	c.ok("Subject: Welcome", "mail", "raw", "*@dev.test", "1")

	out = c.ok("", "account", "list", "--json")

	var accounts []store.Account
	if err := json.Unmarshal([]byte(out), &accounts); err != nil ||
		len(accounts) != 1 || !accounts[0].CatchAll {
		t.Fatalf("account list --json: %v\n%s", err, out)
	}

	c.ok("INBOX", "account", "show", "*@dev.test")
	c.ok("deleted", "mail", "rm", "*@dev.test", "1")
	c.ok("No messages in INBOX.", "mail", "list", "*@dev.test")
	c.ok("deleted", "account", "rm", "*@dev.test")
	c.ok("1 message deleted.", "queue", "purge")

	if _, err := c.run("", "account", "show", "nobody@dev.test"); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Errorf("unknown account: %v", err)
	}

	if _, err := c.run("", "account", "add", "x@dev.test"); err == nil {
		t.Error("account add without a password")
	}

	unreachable := &cli{t: t, url: "http://127.0.0.1:1"}
	if _, err := unreachable.run("", "queue", "list"); err == nil ||
		!strings.Contains(err.Error(), "postiche serve") {
		t.Errorf("unreachable API: %v", err)
	}
}

func TestEnsureAccounts(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()

	saved, savedFlags := cfg, flagAccounts

	t.Cleanup(func() { cfg, flagAccounts = saved, savedFlags })

	cfg = &config.Config{Accounts: []config.AccountConfig{
		{Address: "*", Password: "ecopro"},
	}}
	flagAccounts = []string{"bob@dev.test:pw"}

	// Twice: the second run changes nothing.
	for range 2 {
		if err := ensureAccounts(ctx, st); err != nil {
			t.Fatal(err)
		}
	}

	accounts, err := st.Accounts(ctx)
	if err != nil || len(accounts) != 2 {
		t.Fatalf("accounts: %+v, %v", accounts, err)
	}

	if _, err := st.Authenticate(ctx, "anyone@dev.test", "ecopro"); err != nil {
		t.Errorf("catch-all login: %v", err)
	}

	flagAccounts = []string{"no-password"}

	if err := ensureAccounts(ctx, st); err == nil {
		t.Error("invalid --account accepted")
	}
}
