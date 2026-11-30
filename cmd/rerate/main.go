// rerate replays every rated game under a rating system, from the first game
// on. See docs/ratings_plan.md.
//
//	rerate extract -out data.gob.gz [-from older.gob.gz]
//	    Reads finished rated games, users, moderator rating resets and saved
//	    ratings from the database (read-only). With -from, reads only what
//	    ended since that file was written. Uses the same DB_* settings as
//	    liwords-api.
//
//	rerate switch -from data.gob.gz [-dry-run] [-out after.gob.gz]
//	    Switches the site to rating system 2 with everyone's ratings
//	    replayed from the first game (docs/ratings_plan.md, step 5). Ratings
//	    pause for a few minutes; games carry on. -dry-run pauses nothing and
//	    writes nothing, and says how many profiles the switch would write.
//	    Needs a database login that can write, except with -dry-run.
//
//	rerate replay -in data.gob.gz [-system 2] [-report report.txt]
//	    Replays the games and writes a dry-run report comparing the result
//	    with the saved ratings. -since/-until (YYYY-MM-DD) limit the games;
//	    -games-tsv and -ratings-tsv write the games and the result for
//	    checking against another implementation.
//
// Only switch writes to the database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/rerate"
)

func main() {
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: rerate extract|replay|switch [flags]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "extract":
		err = extract(ctx, os.Args[2:])
	case "replay":
		err = replay(os.Args[2:])
	case "switch":
		err = switchSystem(ctx, os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		log.Fatal().Err(err).Msg("rerate")
	}
}

func extract(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("extract", flag.ExitOnError)
	out := fs.String("out", "", "file to write")
	from := fs.String("from", "", "earlier file to bring up to date")
	batch := fs.Int64("batch", 20000, "game ids per query")
	pause := fs.Duration("pause", 100*time.Millisecond, "pause between queries")
	fs.Parse(args)
	if *out == "" {
		return fmt.Errorf("-out is required")
	}
	var prev *rerate.Data
	if *from != "" {
		var err error
		if prev, err = rerate.Load(*from); err != nil {
			return err
		}
	}
	pool, err := openPool(ctx, true)
	if err != nil {
		return err
	}
	defer pool.Close()
	d, err := rerate.Extract(ctx, pool, prev, rerate.ExtractOptions{BatchSize: *batch, Pause: *pause})
	if err != nil {
		return err
	}
	log.Info().Int("games", len(d.Games)).Int("users", len(d.Users)).Int("unfinished", len(d.Unfinished)).
		Interface("skipped", d.Skipped).Msg("extracted")
	return d.Save(*out)
}

// openPool connects with the same DB_* settings as liwords-api.
func openPool(ctx context.Context, readOnly bool) (*pgxpool.Pool, error) {
	cfg := &config.Config{}
	cfg.Load(nil)
	poolCfg, err := pgxpool.ParseConfig(cfg.DBConnUri)
	if err != nil {
		return nil, err
	}
	poolCfg.MaxConns = 2
	poolCfg.ConnConfig.RuntimeParams["statement_timeout"] = "300000"
	if readOnly {
		poolCfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	}
	return pgxpool.NewWithConfig(ctx, poolCfg)
}

func switchSystem(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("switch", flag.ExitOnError)
	from := fs.String("from", "", "a recent file written by extract")
	dryRun := fs.Bool("dry-run", false, "say what the switch would write, and change nothing")
	out := fs.String("out", "", "write the caught-up data here (for loading v2 history later)")
	settle := fs.Duration("settle", 10*time.Second, "wait after pausing and after switching")
	fs.Parse(args)
	if *from == "" {
		return fmt.Errorf("-from is required")
	}
	prev, err := rerate.Load(*from)
	if err != nil {
		return err
	}
	// A dry run writes only a temporary table, which a read-only
	// transaction doesn't allow, so it can't use one.
	pool, err := openPool(ctx, false)
	if err != nil {
		return err
	}
	defer pool.Close()
	res, err := rerate.Switch(ctx, pool, prev, rerate.SwitchOptions{DryRun: *dryRun, Settle: *settle,
		Extract: rerate.ExtractOptions{BatchSize: 20000}})
	if res != nil {
		ev := log.Info().Bool("dry-run", *dryRun).Int64("profiles-written", res.Written).
			Int64("profiles-cleared", res.Cleared).Int64("players-without-profile", res.NoProfile).
			Int("games-rated-after-switch", res.GapRated)
		if res.Replay != nil {
			ev = ev.Int("games-replayed", res.Replay.Rated).Interface("skipped", res.Replay.Skipped)
		}
		if !res.SwitchedAt.IsZero() {
			ev = ev.Str("switched-at", res.SwitchedAt.UTC().Format(time.RFC3339Nano))
		}
		ev.Msg("switch")
		if *out != "" && res.Data != nil {
			if serr := res.Data.Save(*out); serr != nil {
				err = errors.Join(err, serr)
			}
		}
	}
	return err
}

func replay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	in := fs.String("in", "", "file written by extract")
	system := fs.Int("system", 2, "rating system: 1 or 2")
	since := fs.String("since", "", "replay games that ended on or after this date (YYYY-MM-DD), starting everyone from scratch")
	until := fs.String("until", "", "replay games that ended before this date (YYYY-MM-DD)")
	reportPath := fs.String("report", "", "dry-run report to write")
	gamesTSV := fs.String("games-tsv", "", "write the replayed games here")
	ratingsTSV := fs.String("ratings-tsv", "", "write the resulting ratings here")
	fs.Parse(args)
	if *in == "" {
		return fmt.Errorf("-in is required")
	}
	d, err := rerate.Load(*in)
	if err != nil {
		return err
	}
	sys := gameplay.RatingSystemV2
	if *system == 1 {
		sys = gameplay.RatingSystemV1
	}
	s, err := parseDate(*since)
	if err != nil {
		return err
	}
	u, err := parseDate(*until)
	if err != nil {
		return err
	}
	start := time.Now()
	res := rerate.Replay(sys, d, rerate.ReplayOptions{Since: s, Until: u})
	log.Info().Int("rated", res.Rated).Interface("skipped", res.Skipped).Dur("took", time.Since(start)).Msg("replayed")

	write := func(path string, f func(*os.File) error) error {
		if path == "" {
			return nil
		}
		fh, err := os.Create(path)
		if err != nil {
			return err
		}
		defer fh.Close()
		return f(fh)
	}
	if err := write(*reportPath, func(f *os.File) error {
		return rerate.WriteReport(f, sys, d, nil, res, rerate.ReportOptions{TopPools: []entity.VariantKey{
			"CSW19.classic.regular", "NWL18.classic.regular", "CSW19.classic.corres", "NWL18.classic.corres",
			"CSW19.classic.blitz", "NWL18.classic.blitz"}})
	}); err != nil {
		return err
	}
	if err := write(*gamesTSV, func(f *os.File) error { return rerate.WriteGamesTSV(f, d, s, u) }); err != nil {
		return err
	}
	return write(*ratingsTSV, func(f *os.File) error { return rerate.WriteRatingsTSV(f, res) })
}

func parseDate(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return 0, err
	}
	return t.Unix(), nil
}
