package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/techsavvyash/groot/internal/migration"
	"github.com/techsavvyash/groot/internal/project"
)

func runMigration(args []string) error {
	if len(args) == 0 {
		return errors.New("expected migrate plan|status|apply|verify")
	}
	action := args[0]
	switch action {
	case "plan", "status", "apply", "verify":
	default:
		return errors.New("unknown migration action")
	}
	flags := flag.NewFlagSet("migrate "+action, flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "emit structured migration data")
	schema := flags.String("schema", "", "existing PostgreSQL target schema")
	expected := flags.String("expect", "", "expected migration plan identifier")
	allowDestructive := flags.Bool("allow-destructive", false, "apply reviewed non-additive migrations")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || action != "apply" && (*expected != "" || *allowDestructive) {
		return errors.New("invalid migration arguments")
	}
	if *allowDestructive && (*expected == "" || *schema == "") {
		return errors.New("--allow-destructive requires --schema and --expect")
	}
	manifest, err := project.Load(".")
	if err != nil {
		return err
	}
	if manifest.Legacy {
		return errors.New("database migrations require an explicit Groot project manifest name")
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	plan, err := migration.Build(root, manifest.Name, manifest.Language, *schema)
	if err != nil {
		return err
	}
	if action == "plan" {
		if *asJSON {
			return writeConfigJSON(plan)
		}
		fmt.Printf("Migration plan %s\n", plan.ID)
		for _, item := range plan.Migrations {
			label := ""
			if item.Destructive {
				label = " (requires destructive review)"
			}
			fmt.Printf("  %s  %s%s\n", item.File, item.SHA256, label)
		}
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	status, err := migration.PostgreSQL(ctx, plan, os.Getenv("GROOT_MIGRATION_DSN"), action == "apply", migration.ApplyOptions{Expected: *expected, AllowDestructive: *allowDestructive})
	if err != nil {
		return err
	}
	if *asJSON {
		if err := writeConfigJSON(status); err != nil {
			return err
		}
	} else {
		fmt.Printf("%s schema %s has %d applied and %d pending migrations\n", status.Project, status.Schema, len(status.Applied), len(status.Pending))
		for _, item := range status.Pending {
			fmt.Printf("  pending %s\n", item.File)
		}
	}
	if action == "verify" && len(status.Pending) > 0 {
		return errors.New("PostgreSQL migration history is behind the source plan")
	}
	return nil
}
