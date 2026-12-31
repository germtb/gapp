package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"e2eapp/generated"
	"github.com/coder/websocket"
	"github.com/germtb/gapp"
)

type userRecord struct {
	id         string
	username   string
	password   string
	isGuest    bool
	scrap      uint32
	collection map[string]uint32
	finishes   map[string]*generated.FinishCounts
	decks      map[string]*generated.SavedDeck
}

type appState struct {
	mu       sync.Mutex
	nextUser int
	nextTok  int
	users    map[string]*userRecord // userID -> record
	byName   map[string]string      // username -> userID
	tokens   map[string]string      // token -> userID
	observed []string
}

func newAppState() *appState {
	return &appState{
		users:  make(map[string]*userRecord),
		byName: make(map[string]string),
		tokens: make(map[string]string),
	}
}

type authUserKey struct{}

func (s *appState) issueTokenLocked(userID string) string {
	s.nextTok++
	tok := fmt.Sprintf("tok-%s-%d", userID, s.nextTok)
	s.tokens[tok] = userID
	return tok
}

func (s *appState) profileLocked(u *userRecord) *generated.Profile {
	coll := make(map[string]uint32, len(u.collection))
	for k, v := range u.collection {
		coll[k] = v
	}
	fin := make(map[string]*generated.FinishCounts, len(u.finishes))
	for k, v := range u.finishes {
		fin[k] = &generated.FinishCounts{Foil: v.Foil, Prismatic: v.Prismatic}
	}
	return &generated.Profile{
		Scrap:       u.scrap,
		RatingDelta: -2147483648,
		UpdatedAt:   9007199254740991,
		HighScore:   9007199254740991,
		Collection:  coll,
		Finishes:    fin,
	}
}

func (s *appState) requireUserLocked(ctx context.Context) (*userRecord, string, error) {
	v, ok := ctx.Value(authUserKey{}).([2]string)
	if !ok || v[0] == "" {
		return nil, "", gapp.ErrUnauthenticated("authentication required")
	}
	u, ok := s.users[v[0]]
	if !ok {
		return nil, "", gapp.ErrUnauthenticated("unknown session")
	}
	return u, v[1], nil
}

func validateDeckData(d *generated.Deck) (string, map[string]string) {
	if strings.TrimSpace(d.GetName()) == "" {
		return "deck name is required", map[string]string{"field": "name"}
	}
	if strings.TrimSpace(d.GetConduit()) == "" {
		return "conduit is required", map[string]string{"field": "conduit"}
	}
	for _, c := range d.GetCards() {
		if c.GetCount() == 0 || c.GetCount() > 4 {
			return "card count must be 1..4", map[string]string{"field": "cards", "card_id": c.GetCardId()}
		}
	}
	return "", nil
}

// AccountService
func (s *appState) Bootstrap(_ context.Context, req *generated.Device) (*generated.Session, error) {
	if strings.TrimSpace(req.GetDeviceLabel()) == "" {
		return nil, gapp.ErrValidation("device_label required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextUser++
	uid := fmt.Sprintf("u-%d", s.nextUser)
	u := &userRecord{
		id:         uid,
		username:   fmt.Sprintf("guest-%d", s.nextUser),
		isGuest:    true,
		scrap:      1000,
		collection: map[string]uint32{"brass_bolt": 2},
		finishes:   map[string]*generated.FinishCounts{"brass_bolt": {Foil: 1, Prismatic: 0}},
		decks:      make(map[string]*generated.SavedDeck),
	}
	s.users[uid] = u
	tok := s.issueTokenLocked(uid)
	return &generated.Session{
		UserId:   u.id,
		Username: u.username,
		IsGuest:  u.isGuest,
		Token:    tok,
		Profile:  s.profileLocked(u),
	}, nil
}

func (s *appState) Register(ctx context.Context, req *generated.Credentials) (*generated.Session, error) {
	if len(req.GetUsername()) < 3 || len(req.GetPassword()) < 4 {
		return nil, gapp.ErrValidation("invalid credentials").WithDetails(map[string]string{"field": "credentials"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.byName[req.GetUsername()]; taken {
		return nil, gapp.ErrAlreadyExists("username already exists")
	}
	u, _, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	u.username = req.GetUsername()
	u.password = req.GetPassword()
	u.isGuest = false
	s.byName[u.username] = u.id
	tok := s.issueTokenLocked(u.id)
	return &generated.Session{
		UserId:   u.id,
		Username: u.username,
		IsGuest:  false,
		Token:    tok,
		Profile:  s.profileLocked(u),
	}, nil
}

func (s *appState) Login(_ context.Context, req *generated.Credentials) (*generated.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid, ok := s.byName[req.GetUsername()]
	if !ok {
		return nil, gapp.ErrUnauthenticated("invalid username or password")
	}
	u := s.users[uid]
	if u.password != req.GetPassword() {
		return nil, gapp.ErrUnauthenticated("invalid username or password")
	}
	tok := s.issueTokenLocked(u.id)
	return &generated.Session{
		UserId:   u.id,
		Username: u.username,
		IsGuest:  u.isGuest,
		Token:    tok,
		Profile:  s.profileLocked(u),
	}, nil
}

func (s *appState) Logout(ctx context.Context, _ *generated.Empty) (*generated.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, tok, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	delete(s.tokens, tok)
	return &generated.Empty{}, nil
}

func (s *appState) Slow(ctx context.Context, req *generated.SlowRequest) (*generated.Empty, error) {
	d := time.Duration(req.GetDelayMs()) * time.Millisecond
	select {
	case <-time.After(d):
		return &generated.Empty{}, nil
	case <-ctx.Done():
		return nil, gapp.ErrInternal("cancelled")
	}
}

// DecksService
func (s *appState) ListDecks(ctx context.Context, _ *generated.Empty) (*generated.DeckList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(u.decks))
	for id := range u.decks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list := make([]*generated.SavedDeck, 0, len(ids))
	for _, id := range ids {
		list = append(list, u.decks[id])
	}
	return &generated.DeckList{Decks: list}, nil
}

func (s *appState) SaveDeck(ctx context.Context, req *generated.Deck) (*generated.SavedDeck, error) {
	if msg, details := validateDeckData(req); msg != "" {
		return nil, gapp.ErrValidation(msg).WithDetails(details)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	saved := &generated.SavedDeck{
		Deck:      req,
		UpdatedAt: 9007199254740991,
	}
	u.decks[req.GetId()] = saved
	return saved, nil
}

func (s *appState) DeleteDeck(ctx context.Context, req *generated.DeckId) (*generated.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := u.decks[req.GetId()]; !ok {
		return nil, gapp.ErrNotFound("deck not found")
	}
	delete(u.decks, req.GetId())
	return &generated.Empty{}, nil
}

func (s *appState) ValidateDeck(ctx context.Context, req *generated.Deck) (*generated.DeckValidation, error) {
	s.mu.Lock()
	_, _, err := s.requireUserLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if msg, _ := validateDeckData(req); msg != "" {
		return &generated.DeckValidation{Valid: false, Error: &msg}, nil
	}
	return &generated.DeckValidation{Valid: true}, nil
}

// CollectionService
func (s *appState) Craft(ctx context.Context, req *generated.CraftRequest) (*generated.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, _, err := s.requireUserLocked(ctx)
	if err != nil {
		return nil, err
	}
	switch order := req.Order.(type) {
	case *generated.CraftRequest_CardId:
		const cost uint32 = 100
		if u.scrap < cost {
			return nil, gapp.ErrValidation("insufficient scrap")
		}
		u.scrap -= cost
		u.collection[order.CardId] += 1
	case *generated.CraftRequest_Deck:
		var total uint32
		for _, n := range order.Deck.GetCounts() {
			total += n * 100
		}
		if total != order.Deck.GetExpectedCost() {
			return nil, gapp.ErrValidation("cost mismatch")
		}
		if u.scrap < total {
			return nil, gapp.ErrValidation("insufficient scrap")
		}
		u.scrap -= total
		for cid, n := range order.Deck.GetCounts() {
			u.collection[cid] += n
		}
	default:
		return nil, gapp.ErrValidation("missing craft order")
	}
	return s.profileLocked(u), nil
}

// LeagueService & SealedService (identical method name GetActive!)
type leagueSvc struct{ s *appState }

func (l *leagueSvc) GetActive(ctx context.Context, _ *generated.Empty) (*generated.LeagueRun, error) {
	l.s.mu.Lock()
	_, _, err := l.s.requireUserLocked(ctx)
	l.s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &generated.LeagueRun{RunId: "league-42", Wins: 4294967295}, nil
}

type sealedSvc struct{ s *appState }

func (se *sealedSvc) GetActive(ctx context.Context, _ *generated.Empty) (*generated.SealedRun, error) {
	se.s.mu.Lock()
	_, _, err := se.s.requireUserLocked(ctx)
	se.s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &generated.SealedRun{RunId: "sealed-99", PoolCount: 6}, nil
}

// MatchStreamServer (generated bidi + server-streaming WebSocket RPCs)
func (s *appState) Connect(ctx context.Context, conn *gapp.WsConn[generated.MatchClientEvent, *generated.MatchServerEvent, *generated.MatchClientEvent]) {
	// Push an unsolicited server-first binary frame immediately after HTTP 101
	if err := conn.Send(ctx, &generated.MatchServerEvent{
		Payload: &generated.MatchServerEvent_PongTs{PongTs: 1},
	}); err != nil {
		return
	}
	for {
		msg, err := conn.Recv(ctx)
		if err != nil {
			return
		}
		switch p := msg.Payload.(type) {
		case *generated.MatchClientEvent_PingTs:
			_ = conn.Send(ctx, &generated.MatchServerEvent{
				Payload: &generated.MatchServerEvent_PongTs{PongTs: p.PingTs},
			})
		case *generated.MatchClientEvent_PlayCardId:
			s.mu.Lock()
			u, _, uErr := s.requireUserLocked(ctx)
			var prof *generated.Profile
			if uErr == nil {
				u.scrap += 50
				prof = s.profileLocked(u)
			}
			s.mu.Unlock()
			if prof != nil {
				_ = conn.Send(ctx, &generated.MatchServerEvent{
					Payload: &generated.MatchServerEvent_Reward{
						Reward: &generated.MatchReward{Won: true, Profile: prof},
					},
				})
			}
		}
	}
}

func (s *appState) Watch(ctx context.Context, _ *generated.Empty, conn *gapp.WsConn[generated.Empty, *generated.MatchServerEvent, *generated.Empty]) {
	_ = conn.Send(ctx, &generated.MatchServerEvent{Payload: &generated.MatchServerEvent_PongTs{PongTs: 101}})
	_ = conn.Send(ctx, &generated.MatchServerEvent{Payload: &generated.MatchServerEvent_PongTs{PongTs: 202}})
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

func main() {
	state := newAppState()
	d := gapp.NewDispatcher()
	d.Observe(func(_ context.Context, ev gapp.RpcEvent) {
		state.mu.Lock()
		state.observed = append(state.observed, ev.Method)
		state.mu.Unlock()
	})
	d.Use(func(next gapp.Handler) gapp.Handler {
		return func(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, error) {
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
				tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
				state.mu.Lock()
				uid := state.tokens[tok]
				state.mu.Unlock()
				if uid != "" {
					r = r.WithContext(context.WithValue(r.Context(), authUserKey{}, [2]string{uid, tok}))
				}
			}
			return next(w, r, body)
		}
	})

	generated.RegisterAccount(d, state)
	generated.RegisterDecks(d, state)
	generated.RegisterCollection(d, state)
	generated.RegisterLeague(d, &leagueSvc{state})
	generated.RegisterSealed(d, &sealedSvc{state})

	wsCfg := gapp.WsConfig{
		Auth: func(r *http.Request) (context.Context, error) {
			tok := gapp.WsBearerToken(r)
			if tok == "" {
				return nil, gapp.ErrUnauthenticated("missing websocket token")
			}
			state.mu.Lock()
			uid := state.tokens[tok]
			state.mu.Unlock()
			if uid == "" {
				return nil, gapp.ErrUnauthenticated("invalid websocket token")
			}
			return context.WithValue(r.Context(), authUserKey{}, [2]string{uid, tok}), nil
		},
	}

	mux := http.NewServeMux()
	mux.Handle("/rpc", d)
	mux.Handle("/rpc/", d)
	mux.Handle("/ws/Match/", generated.MatchStreams(wsCfg, state))
	mux.HandleFunc("/debug/observed", func(w http.ResponseWriter, _ *http.Request) {
		state.mu.Lock()
		out := append([]string(nil), state.observed...)
		state.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	addr := os.Getenv("E2E_ADDR")
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	fmt.Printf("READY http://%s\n", ln.Addr().String())
	if err := http.Serve(ln, mux); err != nil {
		panic(err)
	}
}
