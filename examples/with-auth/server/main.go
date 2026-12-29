package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	gapp "github.com/germtb/gapp"
	"github.com/germtb/siauth"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
	pb "with-auth/server/generated"
)

type App struct {
	mu     sync.Mutex
	items  []*pb.Item
	nextID int
}

func (a *App) GetItems(ctx context.Context, req *pb.GetItemsRequest) (*pb.GetItemsResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return &pb.GetItemsResponse{Items: a.items}, nil
}

func (a *App) CreateItem(ctx context.Context, req *pb.CreateItemRequest) (*pb.CreateItemResponse, error) {
	token, ok := gapp.AuthToken[*siauth.Token](ctx)
	if !ok {
		return nil, gapp.ErrUnauthenticated("authentication required")
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID++
	item := &pb.Item{
		Id:        fmt.Sprintf("%d", a.nextID),
		Title:     req.Title,
		CreatedBy: token.Username,
	}
	a.items = append(a.items, item)
	return &pb.CreateItemResponse{Item: item}, nil
}

func openAuthStore(dataRoot string) (siauth.Store, error) {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			return nil, err
		}
		return siauth.NewSQLStore(db, siauth.DialectPostgres)
	}
	db, err := sql.Open("sqlite", filepath.Join(dataRoot, "auth.db"))
	if err != nil {
		return nil, err
	}
	return siauth.NewSQLStore(db, siauth.DialectSQLite)
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	dataRoot := os.Getenv("DATA_ROOT")
	if dataRoot == "" {
		home, _ := os.UserHomeDir()
		dataRoot = filepath.Join(home, ".with-auth-example")
	}
	_ = os.MkdirAll(dataRoot, 0755)

	authStore, err := openAuthStore(dataRoot)
	if err != nil {
		slog.Error("Failed to initialize auth store", "error", err)
		os.Exit(1)
	}
	defer authStore.Close()

	pepper := loadOrCreatePepper(dataRoot)
	auth := siauth.New(pepper, authStore)

	authServer := &siauth.AuthRpcServer{
		Auth:          auth,
		SecureCookies: false, // set true behind HTTPS in production
	}

	app := &App{}
	dispatcher := gapp.NewDispatcher()

	// Auth middleware runs on both /rpc/* and server-side preloads.
	dispatcher.Use(gapp.AuthMiddleware(func(r *http.Request) any {
		token, _ := siauth.ValidateAuthToken(r, auth)
		return token
	}))

	pb.RegisterAppService(dispatcher, app)

	preload := gapp.NewPreloadEngine(gapp.PreloadEngineConfig{
		Routes:     pb.RoutePreloads,
		Dispatcher: dispatcher,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	mux.Handle("/assets/", http.StripPrefix("/assets/", gapp.StaticAssets("public/assets")))
	mux.Handle("/rpc/auth/", gapp.ProtectCSRF(http.HandlerFunc(authServer.HandleRpc)))
	mux.Handle("/rpc/", dispatcher)
	mux.HandleFunc("/__preload", preload.HandlePreloadEndpoint)
	mux.HandleFunc("/", preload.ServeHTML)

	addr := ":" + port
	slog.Info("Server starting", "url", "http://localhost:"+port)
	if err := gapp.ListenAndServe(addr, gapp.Compress(mux)); err != nil {
		slog.Error("Server error", "error", err)
		os.Exit(1)
	}
}

func loadOrCreatePepper(dataRoot string) [32]byte {
	pepperPath := filepath.Join(dataRoot, ".pepper")
	data, err := os.ReadFile(pepperPath)
	if err == nil && len(data) == 32 {
		var pepper [32]byte
		copy(pepper[:], data)
		return pepper
	}
	var pepper [32]byte
	_, _ = rand.Read(pepper[:])
	_ = os.WriteFile(pepperPath, pepper[:], 0600)
	return pepper
}
