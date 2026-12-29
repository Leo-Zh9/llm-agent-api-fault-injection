// Package pgenv manages throwaway PostgreSQL databases. Every replay runs on
// a fresh clone of a template database, so runs never see each other's rows.
package pgenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Server is where PostgreSQL listens and who to connect as. Host is a unix
// socket directory or a TCP host.
type Server struct {
	Host     string
	Port     string
	User     string
	Password string
}

func (s Server) socket() bool { return strings.HasPrefix(s.Host, "/") }

// DSN is a libpq keyword string over the configured transport.
func (s Server) DSN(db string) string {
	pw := ""
	if s.Password != "" {
		pw = " password=" + quoteDSN(s.Password)
	}
	return fmt.Sprintf("host=%s port=%s user=%s%s dbname=%s sslmode=disable", quoteDSN(s.Host), s.Port, quoteDSN(s.User), pw, db)
}

func quoteDSN(v string) string {
	if v != "" && !strings.ContainsAny(v, " \t\n'\\") {
		return v
	}
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

func (s Server) userinfo() string {
	if s.Password != "" {
		return url.UserPassword(s.User, s.Password).String()
	}
	return url.User(s.User).String()
}

// URL is a postgres:// URL over TCP, for drivers and ORMs that only take URLs
// (Prisma, postgres.js). A server known by its socket directory is reached on
// 127.0.0.1.
func (s Server) URL(db string) string {
	host := s.Host
	if s.socket() {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("postgres://%s@%s/%s?sslmode=disable", s.userinfo(), net.JoinHostPort(host, s.Port), db)
}

// SocketURL is a postgres:// URL over the unix socket, or URL for a server
// reached over TCP. Services that open many short-lived connections should use
// a socket: on TCP, killed processes leave thousands of TIME_WAIT sockets and
// exhaust ephemeral ports.
func (s Server) SocketURL(db string) string {
	if !s.socket() {
		return s.URL(db)
	}
	dir := strings.NewReplacer("%", "%25", " ", "%20", "&", "%26", "#", "%23").Replace(s.Host)
	return fmt.Sprintf("postgres://%s@/%s?host=%s&port=%s&sslmode=disable", s.userinfo(), db, dir, s.Port)
}

type Env struct {
	Server
	admin    *pgxpool.Pool
	counter  atomic.Int64
	prefix   string
	strategy string // how CREATE DATABASE copies the template
}

// URLVar names the server to use, as a postgres:// URL. It holds a password,
// so it is never passed on to the code under test (see package target).
const URLVar = "STUTTER_DATABASE_URL"

// serverFromURL reads a postgres:// URL into the server and the database to
// run CREATE DATABASE from. Errors never repeat the URL, which may hold a
// password.
func serverFromURL(raw string) (Server, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return Server{}, "", fmt.Errorf("%s must be a postgres://user:password@host:port/database URL", URLVar)
	}
	switch u.Query().Get("sslmode") {
	case "require", "verify-ca", "verify-full":
		return Server{}, "", fmt.Errorf("%s: stutter connects without TLS, because its commit proxy reads the wire protocol; use a local server with sslmode=disable", URLVar)
	}
	c, err := pgx.ParseConfig(raw)
	if err != nil {
		return Server{}, "", fmt.Errorf("%s: cannot parse the URL", URLVar)
	}
	db := c.Database
	if db == "" {
		db = "postgres"
	}
	return Server{Host: c.Host, Port: strconv.Itoa(int(c.Port)), User: c.User, Password: c.Password}, db, nil
}

// FromRepo connects to the server named by STUTTER_DATABASE_URL, or else
// finds the socket started by scripts/bootstrap.sh under root. STUTTER_PGHOST
// overrides that socket; use 127.0.0.1 for a local TCP-only cluster.
func FromRepo(root string) (*Env, error) {
	if raw := os.Getenv(URLVar); raw != "" {
		s, db, err := serverFromURL(raw)
		if err != nil {
			return nil, err
		}
		e, err := connect(s, db)
		if err != nil {
			return nil, fmt.Errorf("postgres not reachable with %s (%s port %s): %w\nCheck the URL, or unset it, run `make pg` in a stutter checkout and export what it prints.", URLVar, s.Host, s.Port, err)
		}
		return e, nil
	}
	host := os.Getenv("STUTTER_PGHOST")
	if host == "" {
		host = filepath.Join(root, ".pgsock")
	}
	port := os.Getenv("STUTTER_PGPORT")
	if port == "" {
		if b, err := os.ReadFile(filepath.Join(root, ".pgport")); err == nil {
			port = strings.TrimSpace(string(b))
		}
	}
	if port == "" {
		port = "5432"
	}
	e, err := connect(Server{Host: host, Port: port, User: "postgres"}, "postgres")
	if err != nil {
		return nil, fmt.Errorf("postgres not reachable at %s: %w\nEither set %s=postgres://user:password@localhost:5432/postgres to a PostgreSQL 15 or newer server that stutter may create and drop databases on,\nor run `make pg` in a stutter checkout and export what it prints.", host, err, URLVar)
	}
	return e, nil
}

func connect(s Server, adminDB string) (*Env, error) {
	// Containers that share a server also share process ids, and a killed run
	// leaves its databases behind, so the pid alone is not unique.
	var id [4]byte
	rand.Read(id[:])
	e := &Env{Server: s, prefix: fmt.Sprintf("r%d_%x_", os.Getpid(), id)}
	cfg, err := pgxpool.ParseConfig(e.DSN(quoteDSN(adminDB)))
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 16
	e.admin, err = pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	var version int
	var fsync string
	if err := e.admin.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int, current_setting('fsync')`).Scan(&version, &fsync); err != nil {
		e.admin.Close()
		return nil, err
	}
	if version < 150000 {
		e.admin.Close()
		return nil, fmt.Errorf("stutter needs PostgreSQL 15 or newer, this server is %d", version/10000)
	}
	// FILE_COPY is faster than WAL_LOG for small templates with fsync off,
	// and much slower with it on, as it checkpoints around every copy.
	e.strategy = "FILE_COPY"
	if fsync == "on" {
		e.strategy = "WAL_LOG"
	}
	return e, nil
}

func (e *Env) Admin() *pgxpool.Pool { return e.admin }

// CreateTemplate (re)creates a template database from schema SQL.
func (e *Env) CreateTemplate(ctx context.Context, name, schema string) error {
	if _, err := e.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		return err
	}
	if _, err := e.admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, e.DSN(name))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if strings.TrimSpace(schema) == "" {
		return nil
	}
	_, err = conn.Exec(ctx, schema)
	return err
}

// ExecIn runs SQL in the named database.
func (e *Env) ExecIn(ctx context.Context, db, sql string) error {
	conn, err := pgx.Connect(ctx, e.DSN(db))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, sql)
	return err
}

// Clone copies the template into a new database and returns its name.
func (e *Env) Clone(ctx context.Context, template string) (string, error) {
	name := fmt.Sprintf("%s%d", e.prefix, e.counter.Add(1))
	_, err := e.admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s STRATEGY %s",
		pgx.Identifier{name}.Sanitize(), pgx.Identifier{template}.Sanitize(), e.strategy))
	return name, err
}

func (e *Env) Drop(ctx context.Context, name string) error {
	_, err := e.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	return err
}

func (e *Env) Close() { e.admin.Close() }

// Band is the numeric range one sequence mints into. Giving every sequence
// its own range lets stutter tell a minted id from any other number, and
// tell whose id it is.
type Band struct {
	Seq    string `json:"sequence"` // schema.name
	Type   string `json:"type"`     // bigint | integer
	Start  int64  `json:"start"`
	Width  int64  `json:"width"`
	Offset int64  `json:"offset"` // shift used by the inference baseline
}

func (b Band) Contains(v int64) bool { return v >= b.Start && v < b.Start+b.Width }

// ApplyBands moves every sequence in the given schemas to the start of its
// own band and returns the bands, plus sequences left out (smallint, or no
// room for a band below max_value). Sequence k (sorted by name) gets:
//
//	bigint:  start (k+1)*10^12, width 10^12, inference offset (k+1)*10^6
//	integer: start (k+1)*10^7,  width 10^7,  inference offset (k+1)*10^5
func (e *Env) ApplyBands(ctx context.Context, db string, schemas []string) ([]Band, []string, error) {
	conn, err := pgx.Connect(ctx, e.DSN(db))
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT schemaname || '.' || sequencename, data_type::text, max_value
		FROM pg_sequences WHERE schemaname = ANY($1) ORDER BY 1`, schemas)
	if err != nil {
		return nil, nil, err
	}
	type seq struct {
		name, typ string
		max       int64
	}
	var seqs []seq
	for rows.Next() {
		var s seq
		if err := rows.Scan(&s.name, &s.typ, &s.max); err != nil {
			return nil, nil, err
		}
		seqs = append(seqs, s)
	}
	rows.Close()
	var bands []Band
	var skipped []string
	ib, bb := int64(0), int64(0)
	for _, s := range seqs {
		var b Band
		switch s.typ {
		case "bigint":
			bb++
			b = Band{Seq: s.name, Type: s.typ, Start: bb * 1e12, Width: 1e12, Offset: bb * 1e6}
		case "integer":
			ib++
			b = Band{Seq: s.name, Type: s.typ, Start: ib * 1e7, Width: 1e7, Offset: ib * 1e5}
		default:
			skipped = append(skipped, s.name+" ("+s.typ+")")
			continue
		}
		if b.Start+b.Width > s.max {
			skipped = append(skipped, s.name+" (no room below max_value)")
			continue
		}
		if _, err := conn.Exec(ctx, `SELECT setval($1::regclass, $2, false)`, s.name, b.Start); err != nil {
			return nil, nil, err
		}
		bands = append(bands, b)
	}
	return bands, skipped, nil
}

// ShiftBands advances each banded sequence by its inference offset.
func (e *Env) ShiftBands(ctx context.Context, db string, bands []Band) error {
	conn, err := pgx.Connect(ctx, e.DSN(db))
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	for _, b := range bands {
		if _, err := conn.Exec(ctx, `SELECT setval($1::regclass, $2, false)`, b.Seq, b.Start+b.Offset); err != nil {
			return err
		}
	}
	return nil
}
