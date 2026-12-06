package command

import (
	"context"
	"flag"
	"fmt"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/kitpack"
)

type kitRuntime interface {
	VerifyKit(context.Context, string, kitpack.Lock) (kitpack.Receipt, error)
}

// runKit verifies a kit installed as a standard OSCAR project pack (OSC-499).
func (a *App) runKit(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] != "verify" {
		return a.commandUsageError("kit", "kit requires verify")
	}
	flags := flag.NewFlagSet("kit verify", flag.ContinueOnError)
	flags.SetOutput(a.stderr)
	configPath, dataDir := commonConfigFlags(flags)
	archive := flags.String("archive", "", "kit pack archive (.tar.gz)")
	digest := flags.String("sha256", "", "trusted archive SHA256")
	target := flags.String("target", "", "stored API target ID")
	output := flags.String("output", "human", "human or json")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *archive == "" || *digest == "" || *target == "" || !validOutput(*output) {
		return a.commandUsageError("kit verify", "kit verify requires --archive, --sha256 and --target")
	}
	lock, err := kitpack.ReadArchive(*archive, *digest)
	if err != nil {
		fmt.Fprintf(a.stderr, "kit: %v\n", err)
		return 3
	}
	application, code := a.openRuntime(ctx, config.Overrides{ConfigPath: *configPath, DataDir: *dataDir})
	if code != 0 {
		return code
	}
	defer application.Close()
	verifier, ok := application.(kitRuntime)
	if !ok {
		fmt.Fprintln(a.stderr, "kit verification unavailable")
		return 3
	}
	receipt, err := verifier.VerifyKit(ctx, *target, lock)
	if err != nil {
		fmt.Fprintf(a.stderr, "kit verify: %v\n", err)
		return 3
	}
	if *output == "json" {
		return a.writeJSON(receipt)
	}
	fmt.Fprintf(a.stdout, "Pack: %s %s\nArchive SHA256: %s\nContent hash: %s\nLoad: %s\n", lock.PackID, lock.Version, lock.ArchiveSHA256, lock.ContentHash, receipt.LoadID)
	for _, item := range receipt.Items {
		fmt.Fprintf(a.stdout, "  %s %v id=%s %s %s\n", item.Type, item.Identity, item.ExternalID, item.Result, item.AppliedHash)
	}
	return 0
}
