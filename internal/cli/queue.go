package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/plivox/postiche/internal/store"
	"github.com/spf13/cobra"
)

var queueCmd = &cobra.Command{
	Use:   "queue",
	Short: "Look at the messages received over SMTP",
	Long: `Look at the messages received over SMTP.

Every message received goes to the queue. It is delivered at once to the
recipients that have an account, or a catch-all; the others stay pending
until an account gets their address.`,
}

var (
	flagStatus string
	flagLimit  int
)

var queueListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the queue, most recent first",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		messages, err := newClient().Queue(cmd.Context(), store.QueueFilter{
			Status: flagStatus,
			Limit:  flagLimit,
		})
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, messages)
		}

		if len(messages) == 0 {
			fmt.Fprintln(w, "The queue is empty.")

			return nil
		}

		t := newTable(w)
		fmt.Fprintln(t, "ID\tRECEIVED\tFROM\tTO\tSUBJECT\tSTATUS")

		for _, m := range messages {
			to := make([]string, len(m.Recipients))
			for i, r := range m.Recipients {
				to[i] = r.Address
			}

			fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\n", m.ID,
				formatTime(m.ReceivedAt), truncate(orDash(m.MailFrom), 30),
				truncate(strings.Join(to, ", "), 40),
				truncate(orDash(m.Subject), 40), m.Status)
		}

		return t.Flush()
	},
}

var queueShowCmd = &cobra.Command{
	Use:   "show <id>",
	Short: "Show a queued message",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := parseID(args[0])
		if err != nil {
			return err
		}

		m, err := newClient().QueueMessage(cmd.Context(), id)
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, m)
		}

		header := [][2]string{
			{"ID", strconv.FormatInt(m.ID, 10)},
			{"Received", formatTime(m.ReceivedAt) + " from " + m.Remote},
			{"Status", m.Status},
			{"Mail from", orDash(m.MailFrom)},
		}

		for _, r := range m.Recipients {
			status := "pending"
			if r.DeliveredAt != nil {
				status = "delivered to " + r.DeliveredTo
			}

			header = append(header,
				[2]string{"Rcpt to", r.Address + " (" + status + ")"})
		}

		header = append(header, [2]string{"Size", formatSize(m.Size)})

		return printMessage(w, header, m.Content)
	},
}

var queueRawCmd = &cobra.Command{
	Use:   "raw <id>",
	Short: "Print a queued message as received",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := parseID(args[0])
		if err != nil {
			return err
		}

		raw, err := newClient().QueueRaw(cmd.Context(), id)
		if err != nil {
			return err
		}

		_, err = cmd.OutOrStdout().Write(raw)

		return err
	},
}

var queueRmCmd = &cobra.Command{
	Use:     "rm <id>...",
	Aliases: []string{"delete"},
	Short:   "Delete queued messages, and from the mailboxes",
	Args:    cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c := newClient()

		for _, arg := range args {
			id, err := parseID(arg)
			if err != nil {
				return err
			}

			if err := c.DeleteQueueMessage(cmd.Context(), id); err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Message %d deleted.\n", id)
		}

		return nil
	},
}

var queuePurgeCmd = &cobra.Command{
	Use:   "purge",
	Short: "Delete every queued message, and from the mailboxes",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		n, err := newClient().PurgeQueue(cmd.Context())
		if err != nil {
			return err
		}

		if n == 1 {
			fmt.Fprintln(cmd.OutOrStdout(), "1 message deleted.")
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "%d messages deleted.\n", n)
		}

		return nil
	},
}

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid message id %q", s)
	}

	return id, nil
}

func init() {
	addClientFlags(queueCmd)

	queueListCmd.Flags().StringVar(&flagStatus, "status", "",
		"only the pending or delivered messages")
	queueListCmd.Flags().IntVarP(&flagLimit, "limit", "n", 100,
		"maximum number of messages")

	queueCmd.AddCommand(queueListCmd, queueShowCmd, queueRawCmd, queueRmCmd,
		queuePurgeCmd)
}
