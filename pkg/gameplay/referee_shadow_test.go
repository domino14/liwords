package gameplay_test

import (
	"testing"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/gameplay"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// The rest of the package's tests run with the referee shadow on (TestMain)
// and fail on any mismatch. These cover the paths none of them reach.

// A player who runs out of time forfeits: xwordgame's ApplyTimeout, the
// time penalty and the final result are compared.
func TestRefereeShadowTimeoutForfeit(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()
	ctx := ctxForTests()
	before := gameplay.RefereeShadowPeek("time/")

	gs.nower.Sleep(26 * 60000) // past the 25 minutes on the clock
	is.NoErr(gameplay.TimedOut(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", gs.g.GameID()))
	g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(g.GameEndReason, pb.GameEndReason_TIME)

	gameplay.WaitRefereeShadow()
	after := gameplay.RefereeShadowPeek("time/")
	is.Equal(after[0]-before[0], int64(1)) // compared, and agreed
	is.Equal(after[1], before[1])          // no mismatch
	gs.cancel()
	<-gs.donechan
	teardownGame(gs)
}

// Running out of time after the opponent went out is the final pass, not a
// forfeit; the shadow decides it with ApplyTimeout.
func TestRefereeShadowTimeoutDuringFinalPass(t *testing.T) {
	is := is.New(t)
	gs := loadGameForTest("game3", t)
	ctx := ctxForTests()
	before := gameplay.RefereeShadowPeek("timeout-pass/")

	gs.nower.Sleep(3750)
	_, err := gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo", &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "1A",
		MachineLetters: []byte{18, 9, 16, 21, 18, 9 | 0x80, 1, 0}, // RIPURiA(N), going out
	})
	is.NoErr(err)

	gs.nower.Sleep(30 * 24 * 3600 * 1000) // far past any clock
	is.NoErr(gameplay.TimedOut(ctx, gs.stores, "qUQkST8CendYA3baHNoPjk", gs.g.GameID()))
	g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(g.GameEndReason, pb.GameEndReason_STANDARD) // ended by the pass, not on time

	gameplay.WaitRefereeShadow()
	after := gameplay.RefereeShadowPeek("timeout-pass/")
	is.Equal(after[0]-before[0], int64(1))
	is.Equal(after[1], before[1])
	gs.cancel()
	<-gs.donechan
	teardownGame(gs)
}

// A player can resign during their opponent's turn; the shadow's
// ApplyResignation must make the same player the winner.
func TestRefereeShadowResignNotOnTurn(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()
	ctx := ctxForTests()
	before := gameplay.RefereeShadowPeek("resigned/")

	is.Equal(gs.g.PlayerOnTurn(), 0) // jesse
	const cesar = "xjCWug7EZtDxDHX5fRZTLo"
	_, err := gameplay.HandleEvent(ctx, gs.stores, cesar, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_RESIGN, GameId: gs.g.GameID(),
	})
	is.NoErr(err)
	g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(g.GameEndReason, pb.GameEndReason_RESIGNED)
	is.Equal(g.WinnerIdx, 0) // jesse, who was on turn

	gameplay.WaitRefereeShadow()
	after := gameplay.RefereeShadowPeek("resigned/")
	is.Equal(after[0]-before[0], int64(1))
	is.Equal(after[1], before[1])
	gs.cancel()
	<-gs.donechan
	teardownGame(gs)
}
