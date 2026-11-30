package omgwords

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"

	"connectrpc.com/connect"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	"github.com/woogles-io/liwords/rpc/api/proto/omgwords_service"
)

// editorRequest is one board editor call, as the API logs it
// ("editor-api-request"), without the game and user IDs.
type editorRequest struct {
	Op          string                   `json:"op"`
	EventNumber uint32                   `json:"event_number"`
	Amendment   bool                     `json:"amendment"`
	Racks       [][]byte                 `json:"racks"`
	Player      int                      `json:"player"`
	Event       *ipc.ClientGameplayEvent `json:"event"`
}

// rackLetters renders English machine letters, sorted, with ? for a blank.
func rackLetters(b []byte) string {
	s := []byte{}
	for _, t := range b {
		if t == 0 {
			s = append(s, '?')
		} else {
			s = append(s, 'A'+t-1)
		}
	}
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return string(s)
}

// TestEditorReplayKeepsTypedRacks plays back every board editor request an
// annotator made for one game (#2397). They typed AEIINTY and later AEIINOT,
// corrected the moves played from them, inserted a challenge earlier on,
// then typed both racks again. Each correction of a move used to lose an I.
func TestEditorReplayKeepsTypedRacks(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	c := make(chan *entity.EventWrapper, 1000)
	svc.SetEventChannel(c)
	go func() {
		for range c {
		}
	}()
	apikey, err := svc.userStore.GetAPIKey(context.Background(), "someuser")
	is.NoErr(err)
	ctx := apiserver.StoreAPIKeyInContext(ctxForTests(), apikey)

	r, err := svc.CreateAnnotatedGame(ctx, connect.NewRequest(&omgwords_service.CreateAnnotatedGameRequest{
		PlayersInfo: []*ipc.PlayerInfo{
			{Nickname: "first", FullName: "First", First: true},
			{Nickname: "second", FullName: "Second"},
		},
		Lexicon:       "CSW24",
		Rules:         &ipc.GameRules{BoardLayoutName: "CrosswordGame", LetterDistributionName: "english", VariantName: "classic"},
		ChallengeRule: ipc.ChallengeRule_ChallengeRule_FIVE_POINT,
	}))
	is.NoErr(err)
	gid := r.Msg.GameId
	users := []string{"internal-first", "internal-second"}

	f, err := os.Open("testdata/editor_requests_2397.jsonl")
	is.NoErr(err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		var req editorRequest
		is.NoErr(json.Unmarshal(sc.Bytes(), &req))
		switch req.Op {
		case "set_racks":
			_, err = svc.SetRacks(ctx, connect.NewRequest(&omgwords_service.SetRacksEvent{
				GameId: gid, Racks: req.Racks, EventNumber: req.EventNumber, Amendment: req.Amendment,
			}))
		case "send_game_event":
			req.Event.GameId = gid
			_, err = svc.SendGameEvent(ctx, connect.NewRequest(&omgwords_service.AnnotatedGameEvent{
				Event: req.Event, UserId: users[req.Player], EventNumber: req.EventNumber, Amendment: req.Amendment,
			}))
		default:
			t.Fatalf("request %d: unknown op %q", n, req.Op)
		}
		// Request 54 typed TRTOLLG, with no T left to give; the annotator
		// typed REROLLG next.
		if refused := n == 54; (err != nil) != refused {
			t.Fatalf("request %d (%s, event %d): refused %v, want %v: %v", n, req.Op, req.EventNumber, err != nil, refused, err)
		}
	}
	is.NoErr(sc.Err())

	doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
	is.NoErr(err)
	got := []string{}
	for i, e := range doc.Msg.Events {
		got = append(got, fmt.Sprintf("%d %s %s", i, e.Type, rackLetters(e.Rack)))
	}
	// The racks as saved before the fix, but for events 17 and 19, which had
	// lost an I (AEINTY and AEINOT).
	want := []string{
		"0 TILE_PLACEMENT_MOVE DDIO",
		"1 TILE_PLACEMENT_MOVE AACEETX",
		"2 TILE_PLACEMENT_MOVE EHY",
		"3 TILE_PLACEMENT_MOVE AACCEIT",
		"4 PHONY_TILES_RETURNED AACCEIT",
		"5 TILE_PLACEMENT_MOVE EFZ",
		"6 TILE_PLACEMENT_MOVE AACCEIT",
		"7 TILE_PLACEMENT_MOVE PRT",
		"8 TILE_PLACEMENT_MOVE ?ACEIOT",
		"9 CHALLENGE_BONUS ",
		"10 TILE_PLACEMENT_MOVE FST",
		"11 TILE_PLACEMENT_MOVE ADGLPST",
		"12 TILE_PLACEMENT_MOVE EJ",
		"13 TILE_PLACEMENT_MOVE AEEINPT",
		"14 TILE_PLACEMENT_MOVE TUU",
		"15 TILE_PLACEMENT_MOVE AAEEINT",
		"16 TILE_PLACEMENT_MOVE GORW",
		"17 TILE_PLACEMENT_MOVE AEIINTY",
		"18 TILE_PLACEMENT_MOVE EN",
		"19 TILE_PLACEMENT_MOVE AEIINOT",
		"20 TILE_PLACEMENT_MOVE BRSUV",
		"21 TILE_PLACEMENT_MOVE EEIILNT",
		"22 TILE_PLACEMENT_MOVE EH",
		"23 TILE_PLACEMENT_MOVE ADEILNW",
		"24 TILE_PLACEMENT_MOVE BIO",
		"25 TILE_PLACEMENT_MOVE AEGLLOV",
		"26 TILE_PLACEMENT_MOVE AMT",
		"27 TILE_PLACEMENT_MOVE EGLLORR",
		"28 TILE_PLACEMENT_MOVE EKN",
		"29 TILE_PLACEMENT_MOVE ?GIMNNU",
		"30 PASS AIOQRS",
		"31 END_RACK_PTS AIOQRS",
	}
	is.Equal(got, want)
}

// Correcting a move of an imported GCG keeps the rack the GCG wrote out, but
// forgets an opponent's rack that only held the tiles of the move.
func TestImportedRacksSurviveCorrections(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	c := make(chan *entity.EventWrapper, 100)
	svc.SetEventChannel(c)
	go func() {
		for range c {
		}
	}()
	apikey, err := svc.userStore.GetAPIKey(context.Background(), "someuser")
	is.NoErr(err)
	ctx := apiserver.StoreAPIKeyInContext(ctxForTests(), apikey)

	gcg := "#character-encoding UTF-8\n" +
		"#player1 first First\n" +
		"#player2 second Second\n" +
		">first: AEIINTY 8F TIN +6 6\n" +
		">second: X G7 X. +17 17\n"
	r, err := svc.ImportGCG(ctx, connect.NewRequest(&omgwords_service.ImportGCGRequest{
		Gcg:           gcg,
		Lexicon:       "CSW24",
		Rules:         &ipc.GameRules{BoardLayoutName: "CrosswordGame", LetterDistributionName: "english", VariantName: "classic"},
		ChallengeRule: ipc.ChallengeRule_ChallengeRule_FIVE_POINT,
	}))
	is.NoErr(err)
	gid := r.Msg.GameId

	correct := func(evtNumber uint32, user, pos string, tiles []byte) []string {
		_, err := svc.SendGameEvent(ctx, connect.NewRequest(&omgwords_service.AnnotatedGameEvent{
			Event: &ipc.ClientGameplayEvent{
				Type: ipc.ClientGameplayEvent_TILE_PLACEMENT, GameId: gid, PositionCoords: pos, MachineLetters: tiles,
			},
			UserId: user, EventNumber: evtNumber, Amendment: true,
		}))
		is.NoErr(err)
		doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
		is.NoErr(err)
		racks := []string{}
		for _, e := range doc.Msg.Events {
			racks = append(racks, rackLetters(e.Rack))
		}
		return racks
	}

	is.Equal(correct(0, "internal-first", "8F", []byte{25, 9, 14}), []string{"AEIINTY", "X"}) // YIN
	is.Equal(correct(1, "internal-second", "G7", []byte{17, 0}), []string{"AEIINTY", "Q"})    // Q.
}
