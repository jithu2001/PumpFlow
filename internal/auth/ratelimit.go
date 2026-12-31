package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"time"
)

const rateWindow = 15 * time.Minute
const rateUserLimit = 10
const rateIPLimit = 50

type rateBucket struct {
	key      string
	limit    int
	started  time.Time
	attempts int
}
type rateTicket struct{ buckets []rateBucket }

func rateKey(scope, kind, value string) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + kind + "\x00" + value))
	return hex.EncodeToString(digest[:])
}

// reserveAttempt counts a request atomically across all app instances. Successful
// attempts later release only their own reservation, never other failed attempts.
func (s *Service) reserveAttempt(ctx context.Context, scope, ip, username string) (rateTicket, bool, error) {
	ticket := rateTicket{buckets: []rateBucket{{key: rateKey(scope, "ip", ip), limit: rateIPLimit}, {key: rateKey(scope, "user", strings.ToLower(username)), limit: rateUserLimit}}}
	sort.Slice(ticket.buckets, func(i, j int) bool { return ticket.buckets[i].key < ticket.buckets[j].key })
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return rateTicket{}, false, err
	}
	defer tx.Rollback(ctx)
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return rateTicket{}, false, err
	}
	for _, b := range ticket.buckets {
		if _, err = tx.Exec(ctx, `INSERT INTO auth_rate_limits(bucket_key,window_started,attempts) VALUES($1,$2,0) ON CONFLICT DO NOTHING`, b.key, now); err != nil {
			return rateTicket{}, false, err
		}
	}
	for i := range ticket.buckets {
		b := &ticket.buckets[i]
		if err = tx.QueryRow(ctx, `SELECT window_started,attempts FROM auth_rate_limits WHERE bucket_key=$1 FOR UPDATE`, b.key).Scan(&b.started, &b.attempts); err != nil {
			return rateTicket{}, false, err
		}
		if !b.started.After(now.Add(-rateWindow)) {
			b.started = now
			b.attempts = 0
		}
		if b.attempts >= b.limit {
			return rateTicket{}, false, nil
		}
	}
	for i := range ticket.buckets {
		b := &ticket.buckets[i]
		if _, err = tx.Exec(ctx, `UPDATE auth_rate_limits SET window_started=$2,attempts=$3 WHERE bucket_key=$1`, b.key, b.started, b.attempts+1); err != nil {
			return rateTicket{}, false, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return rateTicket{}, false, err
	}
	return ticket, true, nil
}
func (s *Service) releaseAttempt(ctx context.Context, ticket rateTicket) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, b := range ticket.buckets {
		if _, err = tx.Exec(ctx, `UPDATE auth_rate_limits SET attempts=greatest(attempts-1,0) WHERE bucket_key=$1 AND window_started=$2`, b.key, b.started); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
