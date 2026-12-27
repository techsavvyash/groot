package cli

import (
	"strings"
	"testing"

	"github.com/techsavvyash/groot/internal/upgrade"
)

func TestUpgradeRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--check", "--dry-run"}, {"--check", "--check"}, {"--json", "--json"}, {"--help", "--json"},
		{"--target", "/tmp/groot"}, {"--version", "v0.0.1"}, {"runtime"}, {"--force"},
	} {
		if err := runUpgrade(args); err == nil || err.Error() != upgradeUsage {
			t.Errorf("%v: wanted help, got %v", args, err)
		}
	}
}
func TestUpgradeMessages(t *testing.T) {
	for _, tc := range []struct {
		result upgrade.Result
		text   string
	}{
		{upgrade.Result{Status: upgrade.Available, CurrentVersion: "v0.1.0", LatestVersion: "v0.2.0"}, "groot upgrade"},
		{upgrade.Result{Status: upgrade.Available, CurrentVersion: "0.0.0+abc", LatestVersion: "v0.2.0"}, "source build"},
		{upgrade.Result{Status: upgrade.Current, CurrentVersion: "v0.2.0", LatestVersion: "v0.2.0"}, "already up to date"},
		{upgrade.Result{Status: upgrade.Ahead, CurrentVersion: "v0.3.0", LatestVersion: "v0.2.0"}, "newer than stable"},
		{upgrade.Result{Status: upgrade.Upgraded, PreviousVersion: "v0.1.0", CurrentVersion: "v0.2.0", LatestVersion: "v0.2.0"}, "from v0.1.0 to v0.2.0"},
	} {
		tc.result.Path = "/test location/bin/groot"
		msg := upgradeMessage(tc.result)
		for _, fragment := range []string{tc.text, tc.result.CurrentVersion, tc.result.LatestVersion, tc.result.Path} {
			if !strings.Contains(msg, fragment) {
				t.Errorf("%q: missing %q", msg, fragment)
			}
		}
	}
}
