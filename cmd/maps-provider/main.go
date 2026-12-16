// Command maps-provider shows or changes which maps provider the CMS calls
// for ROAMING road distances. It is the only way to change it: there is no
// HTTP route. Running servers pick a change up within 30 seconds.
//
//	go run ./cmd/maps-provider show
//	go run ./cmd/maps-provider set -provider NAME [-quota N] -by "Your name" -reason "why"
//
// set first test-calls the new provider with one route (two fixed points in
// Kolkata) and changes nothing if that call fails. It needs DATABASE_URL and
// the provider's MAPS_<PROVIDER>_API_KEY (from .env or the environment).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/db"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/config"
	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/maps"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "maps-provider:", err)
		os.Exit(1)
	}
}

const usage = `usage:
  maps-provider show
  maps-provider set -provider NAME [-quota N] -by "Your name" -reason "why"`

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	mapsConfig, err := config.LoadMaps()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	database, sqlDB, err := db.Open(ctx, strings.TrimSpace(os.Getenv("DATABASE_URL")))
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	registry := maps.DefaultRegistry()

	switch args[0] {
	case "show":
		setting, err := maps.ReadSetting(database.WithContext(ctx))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Provider in use:   %s (setting version %d)\n", setting.Provider, setting.Version)
		fmt.Fprintf(out, "Monthly free quota: %s\n", quotaText(setting.MonthlyFreeQuota))
		fmt.Fprintf(out, "Last changed:      %s by %s\n", setting.ChangedAt.UTC().Format(time.RFC3339), setting.ChangedBy)
		fmt.Fprintf(out, "Built-in providers: %s\n", strings.Join(registry.Names(), ", "))
		if setting.Provider == maps.DummyProviderName {
			fmt.Fprintln(out, "WARNING: the dummy provider is live (straight line x 1.4 at 20 km/h): distances are not real road distances.")
		}
		rows, err := maps.RecentUsage(ctx, database, time.Now(), 3)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Usage (UTC months, lookups = matrix elements + single routes):")
		if len(rows) == 0 {
			fmt.Fprintln(out, "  none yet")
		}
		for _, row := range rows {
			alert := ""
			if row.AlertSentAt != nil {
				alert = "  (80% alert sent " + row.AlertSentAt.UTC().Format(time.RFC3339) + ")"
			}
			fmt.Fprintf(out, "  %s  %-12s lookups %d, calls %d, failed calls %d%s\n",
				row.Month.Format("2006-01"), row.Provider, row.Elements, row.Calls, row.FailedCalls, alert)
		}
		return nil
	case "set":
		flags := flag.NewFlagSet("set", flag.ContinueOnError)
		flags.SetOutput(out)
		provider := flags.String("provider", "", "provider name (see show)")
		quota := flags.Int("quota", 0, "monthly free lookups of this provider; leave out for none")
		by := flags.String("by", "", "who makes the change")
		reason := flags.String("reason", "", "why")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New(usage)
		}
		input := maps.ChangeInput{Provider: *provider, ChangedBy: *by, Reason: *reason}
		quotaSet := false
		flags.Visit(func(f *flag.Flag) { quotaSet = quotaSet || f.Name == "quota" })
		if quotaSet {
			input.MonthlyFreeQuota = quota
		}
		fmt.Fprintf(out, "Test-calling %q with one route ...\n", strings.ToLower(strings.TrimSpace(*provider)))
		result, err := maps.ChangeProvider(ctx, database, registry, mapsConfig.APIKeys, maps.NewHTTPClient(mapsConfig.RequestTimeout), input, time.Now().UTC())
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Test call answered %d m.\n", result.TestCallMeters)
		fmt.Fprintf(out, "Saved: %s (quota %s) -> %s (quota %s), setting version %d.\n",
			result.Old.Provider, quotaText(result.Old.MonthlyFreeQuota), result.New.Provider, quotaText(result.New.MonthlyFreeQuota), result.New.Version)
		fmt.Fprintf(out, "Running servers switch within %s. Quotes already made keep their provider.\n", maps.RefreshEvery)
		if result.New.Provider == maps.DummyProviderName {
			fmt.Fprintln(out, "WARNING: the dummy provider is now live: distances are not real road distances.")
		}
		return nil
	default:
		return errors.New(usage)
	}
}

func quotaText(quota *int) string {
	if quota == nil {
		return "none"
	}
	return fmt.Sprintf("%d per month", *quota)
}
