package rerate

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores/config"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func profileRatings(t *testing.T, pool *pgxpool.Pool, userID int) map[entity.VariantKey]entity.SingleRating {
	t.Helper()
	var r entity.Ratings
	if err := pool.QueryRow(context.Background(), `SELECT ratings FROM profiles WHERE user_id = $1`, userID).Scan(&r); err != nil {
		t.Fatal(err)
	}
	return r.Data
}

func TestSwitch(t *testing.T) {
	is := is.New(t)
	pool, ctx := setupDB(t)
	settings := config.NewDBStore(pool)
	// HastyBot's floating v1 rating goes; the puzzle ratings stay.
	_, err := pool.Exec(ctx, `INSERT INTO profiles (user_id, first_name, ratings) VALUES
		(3, '', '{"Data": {"NWL18.classic.regular": {"r": 1900, "rd": 60, "v": 0.06, "ts": 5}, "NWL18.puzzle.corres": {"r": 1700, "rd": 80, "v": 0.06, "ts": 5}}}')`)
	is.NoErr(err)
	insertGame(t, pool, 1, snakeRated, int(pb.GameEndReason_STANDARD), 0, "ua", "ub", 400, 350, "2024-02-01T00:00:00Z")
	insertGame(t, pool, 2, snakeRated, int(pb.GameEndReason_RESIGNED), 1, "ub", "uh", 100, 200, "2024-02-02T00:00:00Z")
	d, err := Extract(ctx, pool, nil, ExtractOptions{})
	is.NoErr(err)

	// A game that ends after the extract, before the switch.
	insertGame(t, pool, 3, snakeRated, int(pb.GameEndReason_STANDARD), 1, "ua", "ub", 380, 420, "2024-02-03T00:00:00Z")

	dry, err := Switch(ctx, pool, d, SwitchOptions{DryRun: true})
	is.NoErr(err)
	is.Equal(dry.Replay.Rated, 3)
	is.Equal(dry.Written, int64(2)) // alice, bob
	is.Equal(dry.Cleared, int64(1)) // HastyBot
	is.Equal(dry.NoProfile, int64(0))
	setting, err := settings.RatingSystemSetting(ctx)
	is.NoErr(err)
	is.Equal(setting, "1")
	is.Equal(profileRatings(t, pool, 1)["NWL18.classic.regular"].Rating, 1600.0) // unchanged

	var settingDuring string
	res, err := Switch(ctx, pool, d, SwitchOptions{Settle: time.Millisecond, afterSwitch: func() {
		// Games that ended while ratings were paused, after the last read:
		// one wasn't rated, and one was rated as it ended (it has ratings in
		// its quickdata), so the switch leaves it alone.
		insertGame(t, pool, 4, snakeRated, int(pb.GameEndReason_STANDARD), 0, "ua", "ub", 450, 300, "2024-02-04T00:00:00Z")
		insertGame(t, pool, 5, snakeRated, int(pb.GameEndReason_STANDARD), 0, "ua", "ub", 450, 300, "2024-02-05T00:00:00Z")
		_, err := pool.Exec(ctx, `UPDATE games SET quickdata = quickdata || '{"NewRatings": [1, 2]}' WHERE id = 5`)
		is.NoErr(err)
		settingDuring, err = settings.RatingSystemSetting(ctx)
		is.NoErr(err)
	}})
	is.NoErr(err)
	is.Equal(settingDuring, "2")
	is.Equal(res.Written, int64(2))
	is.Equal(res.Cleared, int64(1))
	is.Equal(res.GapRated, 1)
	setting, err = settings.RatingSystemSetting(ctx)
	is.NoErr(err)
	is.Equal(setting, "2")

	// The profiles hold the replay of games 1-4.
	d4, err := Extract(ctx, pool, nil, ExtractOptions{})
	is.NoErr(err)
	d4.Games = d4.Games[:4]
	want := Replay(gameplay.RatingSystemV2, d4, ReplayOptions{})
	alice := profileRatings(t, pool, 1)
	is.Equal(alice["NWL18.classic.regular"], want.Ratings[1]["NWL18.classic.regular"])
	is.Equal(alice["NWL18.puzzle.corres"].Rating, 1400.0)
	is.Equal(len(alice), 2)
	is.Equal(profileRatings(t, pool, 2), want.Ratings[2])
	hasty := profileRatings(t, pool, 3)
	is.Equal(len(hasty), 1)
	is.Equal(hasty["NWL18.puzzle.corres"].Rating, 1700.0)

	// Once switched, it won't run again.
	_, err = Switch(ctx, pool, d, SwitchOptions{Settle: time.Millisecond})
	is.True(err != nil)
}
