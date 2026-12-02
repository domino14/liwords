package xwordbridge

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	macondogame "github.com/domino14/macondo/game"
	macondomove "github.com/domino14/macondo/move"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// macondoParse is what gameplay.clientEventToMove does with a tile placement
// today: machine letters become a played-tiles string, and macondo parses it
// against its own board.
func macondoParse(g *macondogame.Game, cge *ipc.ClientGameplayEvent) (*macondomove.Move, error) {
	tiles := cge.Tiles
	if len(cge.MachineLetters) > 0 {
		tiles = tilemapping.FromByteArr(cge.MachineLetters).UserVisiblePlayedTiles(g.Alphabet())
	}
	return g.CreateAndScorePlacementMove(cge.PositionCoords, tiles, g.RackFor(g.PlayerOnTurn()).String(), false)
}

// spelled is m's tiles with every played-through square spelled out as the
// letter on the board, the way a client may send it.
func spelled(s *xwordgame.State, m *xwordgame.Move) tilemapping.MachineWord {
	out := slices.Clone(m.Tiles)
	for i, ml := range out {
		if ml != 0 {
			continue
		}
		r, c := m.Row, m.Col+i
		if m.Vertical {
			r, c = m.Row+i, m.Col
		}
		out[i] = s.TileAt(r, c)
	}
	return out
}

func bytesOf(mw tilemapping.MachineWord) []byte {
	b := make([]byte, len(mw))
	for i, ml := range mw {
		b[i] = byte(ml)
	}
	return b
}

// Every way a client can write a play must parse to the same move macondo
// parses it to, on real positions with tiles to play through.
func TestMoveFromClientMatchesMacondo(t *testing.T) {
	for _, pc := range []parityConfig{parityConfigs[0], englishSuper()} {
		t.Run(pc.name, func(t *testing.T) {
			compared, throughs := 0, 0
			for seed := range 6 {
				rng := rand.New(rand.NewPCG(uint64(seed), 7))
				g, s, r := newGamePair(t, pc, seed)
				alph := r.LetterDistribution.TileMapping()
				maxLtr := maxTile(r.LetterDistribution)

				for turn := 0; turn < 40 && s.PlayState == xwordgame.Playing; turn++ {
					m := randomLegalMove(s, r, rng, maxLtr)

					// Parse the play about to be made every way a client can
					// send it. It is legal, so macondo parses it too.
					if m.Type == xwordgame.MoveTypePlay {
						through := m.TilesPlayed() < len(m.Tiles)
						coords := macondomove.ToBoardGameCoords(m.Row, m.Col, m.Vertical)
						for _, cge := range []*ipc.ClientGameplayEvent{
							{PositionCoords: coords, Tiles: m.Tiles.UserVisiblePlayedTiles(alph)},
							{PositionCoords: coords, Tiles: spelled(s, m).UserVisiblePlayedTiles(alph)},
							{PositionCoords: coords, MachineLetters: bytesOf(m.Tiles)},
							{PositionCoords: strings.ToLower(coords), MachineLetters: bytesOf(spelled(s, m))},
						} {
							ours, err := MoveFromClient(s, cge, alph)
							if err != nil {
								t.Fatalf("seed %d turn %d: %+v: ours failed: %v", seed, turn, cge, err)
							}
							theirs, err := macondoParse(g, cge)
							if err != nil {
								t.Fatalf("seed %d turn %d: %+v: macondo failed: %v", seed, turn, cge, err)
							}
							row, col, vertical := theirs.CoordsAndVertical()
							if ours.Row != row || ours.Col != col || ours.Vertical != vertical ||
								!slices.Equal(ours.Tiles, theirs.Tiles()) {
								t.Fatalf("seed %d turn %d: %+v: ours %d,%d,%v %v; macondo %d,%d,%v %v",
									seed, turn, cge, ours.Row, ours.Col, ours.Vertical, ours.Tiles,
									row, col, vertical, theirs.Tiles())
							}
							compared++
							if through {
								throughs++
							}
						}
					}

					// Then make it, in both engines.
					mm, err := macondoMove(g, s, m, alph, r.LetterDistribution)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.ApplyMove(r, rng, m); err != nil {
						t.Fatal(err)
					}
					if err := g.PlayMove(mm, true, 0); err != nil {
						t.Fatal(err)
					}
					// The engines draw differently; take macondo's racks, as
					// the parity test does.
					theirs, err := StateFromGame(g)
					if err != nil {
						t.Fatal(err)
					}
					for p := range xwordgame.MaxPlayers {
						if err := s.AssignRack(p, theirs.Rack(p)); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			t.Logf("%d client events compared, %d of them playing through tiles", compared, throughs)
			if throughs < 20 {
				t.Errorf("only %d events played through a tile; the spelled-out forms are barely tested", throughs)
			}
		})
	}
}

func englishSuper() parityConfig {
	for _, pc := range parityConfigs {
		if pc.name == "super-english" {
			return pc
		}
	}
	panic("no super-english parity config")
}

func TestMoveFromClientRefuses(t *testing.T) {
	_, s, r := newGamePair(t, parityConfigs[0], 1)
	alph := r.LetterDistribution.TileMapping()
	// Put a word on the board to play through.
	is := func(cond bool, msg string) {
		t.Helper()
		if !cond {
			t.Error(msg)
		}
	}
	if err := s.AssignRack(0, mustWord(t, alph, "CATSXYZ")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyMove(r, nil, xwordgame.NewPlacementMove(7, 7, false, mustWord(t, alph, "CAT"))); err != nil {
		t.Fatal(err)
	}

	parse := func(coords, tiles string) error {
		_, err := MoveFromClient(s, &ipc.ClientGameplayEvent{PositionCoords: coords, Tiles: tiles}, alph)
		return err
	}
	is(parse("8H", "CATS") == nil, "spelling out the board's letters")
	is(parse("8H", "...S") == nil, "played-through markers")
	is(parse("8H", "COTS") != nil, "a spelled-out letter that is not the one on the board")
	is(parse("8O", "SS") != nil, "a play running off the board")
	for _, coords := range []string{"", "8", "H", "88", "HH", "0H", "H0", "8H8", "-1H", "8 H"} {
		is(parse(coords, "AB") != nil, "coordinates "+coords)
	}
	both := &ipc.ClientGameplayEvent{PositionCoords: "8H", Tiles: "...S", MachineLetters: []byte{0, 0, 0, 19}}
	_, err := MoveFromClient(s, both, alph)
	is(err == errBothTileForms, "letters and machine letters together")
	_, err = MoveFromClient(s, &ipc.ClientGameplayEvent{Type: ipc.ClientGameplayEvent_EXCHANGE}, alph)
	is(err == errEmptyExchange, "an exchange of nothing")
	_, err = MoveFromClient(s, &ipc.ClientGameplayEvent{Type: ipc.ClientGameplayEvent_RESIGN}, alph)
	is(err != nil, "a resignation is not a move")
}

func TestParseCoords(t *testing.T) {
	for _, c := range []struct {
		in       string
		row, col int
		vertical bool
	}{
		{"8H", 7, 7, false}, {"H8", 7, 7, true}, {"1A", 0, 0, false}, {"a1", 0, 0, true},
		{"15O", 14, 14, false}, {"U21", 20, 20, true}, {"08h", 7, 7, false},
	} {
		row, col, vertical, err := ParseCoords(c.in)
		if err != nil || row != c.row || col != c.col || vertical != c.vertical {
			t.Errorf("%q: got %d,%d,%v,%v", c.in, row, col, vertical, err)
		}
		// And macondo reads it the same way.
		mr, mc, mv := macondomove.FromBoardGameCoords(c.in, false)
		if mr != row || mc != col || mv != vertical {
			t.Errorf("%q: macondo reads %d,%d,%v", c.in, mr, mc, mv)
		}
	}
}

func mustWord(t *testing.T, alph *tilemapping.TileMapping, s string) tilemapping.MachineWord {
	t.Helper()
	w, err := tilemapping.ToMachineWord(s, alph)
	if err != nil {
		t.Fatal(err)
	}
	return w
}
