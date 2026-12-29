// Command wallet is the service the end-to-end test hunts: top-ups behind a
// bearer token, deduplicated by Idempotency-Key. With BUG=1 the key is saved
// after the money has been committed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var db *pgxpool.Pool

func main() {
	port := flag.String("port", "", "listen port")
	flag.Parse()
	ctx := context.Background()
	// Every form of the database address must reach the server.
	forms := map[string]string{
		"dsn": os.Getenv("DB_DSN"), "url": os.Getenv("DB_URL"), "socket": os.Getenv("DB_SOCKET"),
		"noscheme": "postgres://" + os.Getenv("DB_NOSCHEME"),
	}
	for name, v := range forms {
		c, err := pgx.Connect(ctx, v)
		if err != nil {
			log.Fatalf("%s: %v", name, err)
		}
		c.Close(ctx)
	}
	var err error
	if db, err = pgxpool.New(ctx, forms[os.Getenv("DB_USE")]); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /wallets/{wallet}/topups", topup)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+*port, mux))
}

func topup(w http.ResponseWriter, r *http.Request) {
	ctx, key := r.Context(), r.Header.Get("Idempotency-Key")
	var in struct{ Amount int }
	switch {
	case r.Header.Get("Authorization") != "Bearer test-token":
		w.WriteHeader(401)
		return
	case key == "" || json.NewDecoder(r.Body).Decode(&in) != nil:
		w.WriteHeader(400)
		return
	}
	buggy := os.Getenv("BUG") == "1"
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if buggy {
			var saved string
			if err := tx.QueryRow(ctx, "SELECT key FROM keys WHERE key=$1", key).Scan(&saved); !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		} else if tag, err := tx.Exec(ctx, "INSERT INTO keys VALUES ($1) ON CONFLICT DO NOTHING", key); err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE wallets SET balance=balance+$1 WHERE id=$2", strconv.Itoa(in.Amount), r.PathValue("wallet"))
		return err
	})
	if err == nil && buggy {
		// Widens the window so that two curls in repro.sh, which has no lock
		// barrier, hit it every time.
		time.Sleep(100 * time.Millisecond)
		_, err = db.Exec(ctx, "INSERT INTO keys VALUES ($1) ON CONFLICT DO NOTHING", key)
	}
	if err != nil {
		log.Print(err)
		w.WriteHeader(500)
		return
	}
	w.WriteHeader(201)
}
