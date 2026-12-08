package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/client"
	"github.com/spf13/cobra"
)

var flagJSON bool

// addClientFlags adds the flags of the commands that use the API.
func addClientFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().String("api-url", "",
		"API URL (default: http:// and api.address)")
	cmd.PersistentFlags().BoolVar(&flagJSON, "json", false,
		"print the API's JSON")
}

func newClient() *client.Client {
	return client.New(cfg.API.ClientURL(), cfg.API.Token)
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	return enc.Encode(v)
}

func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}

	return t.Local().Format("2006-01-02 15:04")
}

func formatSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/1024/1024)
	}
}

// truncate shortens s to n runes for a table cell.
func truncate(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}

	return string(r[:n-1]) + "…"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

// printMessage prints header lines, then the message content.
func printMessage(w io.Writer, header [][2]string, c *api.Content) error {
	if c != nil {
		header = append(header,
			[2]string{"From", orDash(strings.Join(c.From, ", "))},
			[2]string{"To", orDash(strings.Join(c.To, ", "))},
		)

		if len(c.Cc) > 0 {
			header = append(header, [2]string{"Cc", strings.Join(c.Cc, ", ")})
		}

		header = append(header, [2]string{"Subject", orDash(c.Subject)})

		if c.Date != nil {
			header = append(header, [2]string{"Date", formatTime(*c.Date)})
		}

		for _, a := range c.Attachments {
			header = append(header, [2]string{"Attachment", fmt.Sprintf(
				"%s (%s, %s)", orDash(a.Filename), a.ContentType,
				formatSize(int64(a.Size)))})
		}
	}

	t := newTable(w)
	for _, h := range header {
		fmt.Fprintf(t, "%s:\t%s\n", h[0], h[1])
	}

	if err := t.Flush(); err != nil {
		return err
	}

	if c == nil {
		return nil
	}

	switch {
	case c.Text != "":
		_, err := fmt.Fprintf(w, "\n%s\n", strings.TrimRight(c.Text, "\r\n"))

		return err
	case c.HTML != "":
		_, err := fmt.Fprintf(w,
			"\n(HTML only, %s: see --json or the raw message)\n",
			formatSize(int64(len(c.HTML))))

		return err
	}

	return nil
}
