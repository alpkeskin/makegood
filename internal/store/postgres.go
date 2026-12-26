package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

//go:embed schema_postgres.sql
var postgresSchema string // version 3; a new database is upgraded from there

//go:embed v4_postgres.sql
var postgresV4 string

const postgresVersion = schemaVersion

// lockClass is the first half of the advisory lock's key; the second is the
// schema, so that one makegood runs per schema.
const lockClass = 0x6d676f64 // "mgod"

var ErrFenced = errors.New("another makegood process took over the database")

// openPostgres connects, takes the lock for this process and raises the epoch.
func openPostgres(dsn string) (*Store, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, errors.New("the database URL cannot be read")
	}
	// Removed by hand: encoding the query again would turn spaces into +, which
	// pgx does not read back.
	allowAsync, keep := false, []string{}
	for part := range strings.SplitSeq(u.RawQuery, "&") {
		if name, value, _ := strings.Cut(part, "="); name == "makegood_allow_async_commit" {
			allowAsync = value == "1"
		} else if part != "" {
			keep = append(keep, part)
		}
	}
	u.RawQuery = strings.Join(keep, "&")
	where := u.Scheme + "://" + u.Host + u.Path // the rest can hold a password

	db, err := sql.Open("pgx", u.String())
	if err != nil {
		return nil, err
	}
	s := &Store{db: conn{db, postgres}, lost: make(chan struct{}), stop: make(chan struct{})}
	if err := s.initPostgres(allowAsync); err != nil {
		s.Close()
		return nil, fmt.Errorf("open %s: %w", where, err)
	}
	go s.watchLock()
	return s, nil
}

func (s *Store) initPostgres(allowAsync bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var commit string
	if err := s.db.QueryRowContext(ctx, "SHOW synchronous_commit").Scan(&commit); err != nil {
		return err
	}
	if commit == "off" && !allowAsync {
		return errors.New("synchronous_commit is off, so a crash of Postgres can lose writes that makegood already acted on; turn it on")
	}
	lock, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	s.lock = lock
	var ok bool
	if err := lock.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1, hashtext(current_schema()))`, lockClass).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("the database is already in use by another makegood process")
	}

	var table sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass('makegood_meta')::text`).Scan(&table); err != nil {
		return err
	}
	if !table.Valid {
		if _, err := s.db.ExecContext(ctx, "BEGIN;"+postgresSchema+"COMMIT;"); err != nil {
			return err
		}
	}
	var v int
	if err := s.db.QueryRowContext(ctx, `UPDATE makegood_meta SET epoch = epoch + 1 RETURNING version, epoch`).Scan(&v, &s.epoch); err != nil {
		return err
	}
	switch v {
	case postgresVersion:
		return nil
	case 3:
		return s.upgradePostgres(postgresV4 + v5)
	case 4:
		return s.upgradePostgres(v5)
	}
	return fmt.Errorf("the database has version %d, this makegood knows version %d", v, postgresVersion)
}

// upgradePostgres brings an older version to the current one, or changes nothing.
func (s *Store) upgradePostgres(steps string) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	if _, err := q.Exec(steps + fmt.Sprintf("UPDATE makegood_meta SET version = %d;", postgresVersion)); err != nil {
		return err
	}
	return q.Commit()
}

// watchLock notices when the connection that holds the lock dies.
func (s *Store) watchLock() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.lock.PingContext(ctx)
		cancel()
		if err != nil {
			s.lose()
			return
		}
	}
}

// fence makes sure this process still owns the database, and puts the writes
// in one line so that event numbers follow the order of commits.
func (s *Store) fence(q dbtx) error {
	var epoch int64
	if err := q.QueryRow(`SELECT epoch FROM makegood_meta WHERE one = 1 FOR UPDATE`).Scan(&epoch); err != nil {
		return err
	}
	if epoch != s.epoch {
		s.lose()
		return ErrFenced
	}
	return nil
}

func (s *Store) lose() { s.loseOnce.Do(func() { close(s.lost) }) }
