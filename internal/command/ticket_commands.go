package command

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
)

type ticketRuntime interface {
	FindTicketCase(context.Context, string, oscar.CaseLookup, time.Duration) (oscar.TicketCase, error)
}

func (a *App) runTicket(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] != "case" {
		return a.commandUsageError("ticket", "usage: oscar-corrtest ticket case --target <id> (--ticket-id <id> | --fingerprint <fp>)")
	}
	flags := flag.NewFlagSet("ticket case", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	target := flags.String("target", "", "target ID")
	ticketID := flags.String("ticket-id", "", "OSCAR ticket ID (Kibana case ID)")
	fingerprint := flags.String("fingerprint", "", "alert fingerprint in the case title or description")
	wait := flags.Duration("wait", 30*time.Second, "how long to poll for the case")
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *target == "" || (*ticketID == "") == (*fingerprint == "") || *wait < 0 || !validOutput(*output) {
		fmt.Fprintln(a.stderr, "usage: oscar-corrtest ticket case --target <id> (--ticket-id <id> | --fingerprint <fp>) [--wait 30s] [--output human|json]")
		return 2
	}
	runtime, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer runtime.Close()
	tickets, ok := runtime.(ticketRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "ticket lookup is unavailable")
		return 1
	}
	found, err := tickets.FindTicketCase(ctx, *target, oscar.CaseLookup{TicketID: *ticketID, Fingerprint: *fingerprint}, *wait)
	var notFound *oscar.CaseNotFoundError
	if errors.As(err, &notFound) {
		if *output == "json" {
			_ = a.writeJSON(struct {
				Found     bool   `json:"found"`
				LastQuery string `json:"lastQuery"`
			}{false, notFound.LastQuery})
		} else {
			fmt.Fprintf(a.stdout, "Case not found within %s\nLast query: %s\n", *wait, notFound.LastQuery)
		}
		return 4
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "ticket case: %v\n", err)
		return 3
	}
	if *output == "json" {
		return a.writeJSON(found)
	}
	fmt.Fprintf(a.stdout, "Case: %s\nTitle: %s\nStatus: %s\nSeverity: %s\nCreated: %s\nUpdated: %s\nComments: %d\n", found.ID, found.Title, found.Status, found.Severity, found.CreatedAt, found.UpdatedAt, len(found.Comments))
	for _, comment := range found.Comments {
		fmt.Fprintf(a.stdout, "  %s %s: %s\n", comment.CreatedAt, comment.CreatedBy, comment.Comment)
	}
	return 0
}
