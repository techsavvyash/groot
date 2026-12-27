package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/techsavvyash/groot/internal/upgrade"
)

const upgradeUsage = `Usage: groot upgrade [--check | --dry-run] [--json]

Update the running Groot executable to the latest stable release.
This works with curl, go install, release downloads and source installations.
The new CLI uses the standalone binary for this platform.
Service runtimes stay pinned. Use "groot runtime update" inside a service to update its runtime.

  --check, --dry-run  Show the version and path without downloading a binary
  --json              Print machine-readable status`

func runUpgrade(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Println(upgradeUsage)
		return nil
	}
	checkOnly, asJSON := false, false
	for _, arg := range args {
		switch {
		case (arg == "--check" || arg == "--dry-run") && !checkOnly:
			checkOnly = true
		case arg == "--json" && !asJSON:
			asJSON = true
		default:
			return errors.New(upgradeUsage)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := upgrade.Run(ctx, checkOnly)
	if err != nil {
		return err
	}
	if asJSON {
		return writeConfigJSON(result)
	}
	fmt.Println(upgradeMessage(result))
	return nil
}

func upgradeMessage(result upgrade.Result) string {
	switch result.Status {
	case upgrade.Available:
		if strings.HasPrefix(result.CurrentVersion, "0.0.0") {
			return fmt.Sprintf("Run groot upgrade to switch the source build %s at %s to stable %s.", result.CurrentVersion, result.Path, result.LatestVersion)
		}
		return fmt.Sprintf("Groot %s is available. Run groot upgrade to update %s at %s.", result.LatestVersion, result.CurrentVersion, result.Path)
	case upgrade.Upgraded:
		return fmt.Sprintf("Updated Groot from %s to %s at %s.", result.PreviousVersion, result.CurrentVersion, result.Path)
	case upgrade.Ahead:
		return fmt.Sprintf("Groot %s at %s is newer than stable %s. No change.", result.CurrentVersion, result.Path, result.LatestVersion)
	default:
		return fmt.Sprintf("Groot %s is already up to date at %s.", result.CurrentVersion, result.Path)
	}
}
