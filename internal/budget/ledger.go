// ABOUTME: The budget ledger: a spend cap that a model call reserves against before it is made and
// ABOUTME: settles after, kept in a bbolt file so neither spend nor a call in flight is lost to a restart.
// SPDX-License-Identifier: Apache-2.0
package budget

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Nano is an amount of money in nano-dollars, a billionth of a US dollar. Every list price per token is
// a whole number of them, so the cap is compared with integers and no rounding can carry spend past it.
type Nano int64

const nanoPerUSD = 1_000_000_000

// USD is n in dollars, for a log line or a reply.
func (n Nano) USD() float64 { return float64(n) / nanoPerUSD }

// FromUSD is usd in nano-dollars. usd must be a finite amount of at least one nano-dollar.
func FromUSD(usd float64) (Nano, error) {
	n := math.Round(usd * nanoPerUSD)
	if math.IsNaN(n) || n < 1 || n > math.MaxInt64/2 {
		return 0, fmt.Errorf("%v is not an amount in US dollars above 0", usd)
	}
	return Nano(n), nil
}

// Prices is what one input token and one output token cost.
type Prices struct{ In, Out Nano }

// PricesPer1K reads list prices written in USD per 1,000 tokens, as Bedrock publishes them. Each must be
// above 0 and a whole number of nano-dollars per token: a price that is not would be rounded, and a
// rounded price is an estimate of the bill.
func PricesPer1K(inUSD, outUSD float64) (Prices, error) {
	in, err := perToken(inUSD)
	if err != nil {
		return Prices{}, fmt.Errorf("input price: %w", err)
	}
	out, err := perToken(outUSD)
	if err != nil {
		return Prices{}, fmt.Errorf("output price: %w", err)
	}
	return Prices{In: in, Out: out}, nil
}

func perToken(usdPer1K float64) (Nano, error) {
	exact := usdPer1K * nanoPerUSD / 1000
	n := math.Round(exact)
	if math.IsNaN(exact) || n < 1 || n > 1e12 || math.Abs(exact-n) > 1e-6 {
		return 0, fmt.Errorf("$%v per 1,000 tokens is not a whole number of nano-dollars per token above 0", usdPer1K)
	}
	return Nano(n), nil
}

// Cost is what in input tokens and out output tokens cost at p.
func (p Prices) Cost(in, out int64) Nano { return Nano(in)*p.In + Nano(out)*p.Out }

// Usage is the token counts one reply reports.
type Usage struct{ In, Out int64 }

// ErrOverCap refuses a reservation the cap has no room for.
var ErrOverCap = errors.New("the budget cap leaves no room for this request")

// lockWait bounds how long Open waits for another process to let go of the file. Two processes
// reserving against one file would each overwrite the other's spend, so a held lock fails startup.
const lockWait = 2 * time.Second

var (
	ledgerBucket = []byte("ledger")
	openBucket   = []byte("open")
	totalsKey    = []byte("totals")
)

// totals is the settled spend, as stored.
type totals struct {
	Requests     int64
	InputTokens  int64
	OutputTokens int64
	Spent        Nano
}

// State is a snapshot of the ledger. Spent plus Reserved never passes Cap through a reservation.
type State struct {
	Cap, Spent, Reserved                Nano
	Requests, InputTokens, OutputTokens int64
}

// Reservation is the part of the budget one model call holds until it is settled. MaxTokens is the most
// output the call may ask the model for.
type Reservation struct {
	ID        uint64
	MaxTokens int64
	Amount    Nano
}

// Ledger is the spend cap and what has been spent and reserved against it. Every change is one bbolt
// transaction, which fsyncs on commit, made under the ledger's lock. Safe for concurrent use.
type Ledger struct {
	limit Nano
	db    *bolt.DB

	mu        sync.Mutex
	totals    totals
	open      map[uint64]Nano
	reserved  Nano
	nextID    uint64
	recovered Nano
}

// Open opens the ledger at path under a cap of limit, creating the file when it is absent. A path that
// cannot be opened for writing, or a file another process holds, is an error: spend is never kept in
// memory alone. A reservation the file still holds belonged to a call in flight when the last process
// stopped. Whether Bedrock billed that call is unknown, so its whole amount is counted as spent.
func Open(path string, limit Nano) (*Ledger, error) {
	if limit < 1 {
		return nil, errors.New("budget ledger: the cap must be above 0")
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: lockWait})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, fmt.Errorf("budget ledger %s: held by another process", path)
	}
	if err != nil {
		return nil, fmt.Errorf("budget ledger %s: %w", path, err)
	}
	l := &Ledger{limit: limit, db: db, open: map[uint64]Nano{}}
	err = db.Update(func(tx *bolt.Tx) error {
		ledger, err := tx.CreateBucketIfNotExists(ledgerBucket)
		if err != nil {
			return err
		}
		if raw := ledger.Get(totalsKey); raw != nil {
			if err := json.Unmarshal(raw, &l.totals); err != nil {
				return fmt.Errorf("totals: %w", err)
			}
		}
		if held := tx.Bucket(openBucket); held != nil {
			err := held.ForEach(func(k, v []byte) error {
				if len(k) != 8 || len(v) != 8 {
					return fmt.Errorf("open reservation of %d and %d bytes", len(k), len(v))
				}
				l.recovered += Nano(binary.BigEndian.Uint64(v))
				l.totals.Requests++
				return nil
			})
			if err != nil {
				return err
			}
			if err := tx.DeleteBucket(openBucket); err != nil {
				return err
			}
		}
		if _, err := tx.CreateBucket(openBucket); err != nil {
			return err
		}
		l.totals.Spent += l.recovered
		return putTotals(ledger, l.totals)
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("budget ledger %s: %w", path, err)
	}
	return l, nil
}

// Close releases the file.
func (l *Ledger) Close() error { return l.db.Close() }

// Recovered is what Open counted as spent for reservations the last process left open.
func (l *Ledger) Recovered() Nano { return l.recovered }

// State is a snapshot of the ledger.
func (l *Ledger) State() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return State{Cap: l.limit, Spent: l.totals.Spent, Reserved: l.reserved, Requests: l.totals.Requests,
		InputTokens: l.totals.InputTokens, OutputTokens: l.totals.OutputTokens}
}

// Reserve holds the cost of in input tokens plus up to maxOut output tokens at p. When the cap leaves
// less than that, the output is lowered to what the cap still buys, and the reservation's MaxTokens says
// how much that is. It returns ErrOverCap when the cap cannot buy the input and one output token. The
// reservation is committed to the file before Reserve returns, so the caller may then call the model.
func (l *Ledger) Reserve(in, maxOut int64, p Prices) (Reservation, error) {
	if in < 0 || maxOut < 1 || p.In < 1 || p.Out < 1 {
		return Reservation{}, fmt.Errorf("budget ledger: cannot reserve %d input and %d output tokens at %+v", in, maxOut, p)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	left := l.limit - l.totals.Spent - l.reserved
	// in is bounded here before it is multiplied, so a count no budget could hold cannot overflow.
	if left < p.Out || Nano(in) > (left-p.Out)/p.In {
		return Reservation{}, ErrOverCap
	}
	out := min(maxOut, int64((left-Nano(in)*p.In)/p.Out))
	r := Reservation{ID: l.nextID, MaxTokens: out, Amount: p.Cost(in, out)}
	err := l.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(openBucket).Put(idKey(r.ID), binary.BigEndian.AppendUint64(nil, uint64(r.Amount)))
	})
	if err != nil {
		return Reservation{}, fmt.Errorf("budget ledger: %w", err)
	}
	l.nextID++
	l.open[r.ID] = r.Amount
	l.reserved += r.Amount
	return r, nil
}

// Settle replaces r with what the reply's usage u cost at p, and returns that cost. over reports usage
// that cost more than r held: the reply's usage is what Bedrock bills, so it is recorded as it is.
func (l *Ledger) Settle(r Reservation, u Usage, p Prices) (spent Nano, over bool, err error) {
	if u.In < 0 || u.Out < 0 {
		return 0, false, fmt.Errorf("budget ledger: cannot settle a usage of %+v", u)
	}
	spent = p.Cost(u.In, u.Out)
	return spent, spent > r.Amount, l.close(r, spent, u, true)
}

// Forfeit counts all of r as spent. It is for a call that may have been billed and reported no usage: a
// reply cut off before its usage, or a call that failed after the request left.
func (l *Ledger) Forfeit(r Reservation) error { return l.close(r, r.Amount, Usage{}, true) }

// Release returns r to the budget. It is for a call Bedrock refused, which is not billed.
func (l *Ledger) Release(r Reservation) error { return l.close(r, 0, Usage{}, false) }

// close ends r, adding spent and u to the totals in the same commit that removes the open reservation.
// When the commit fails the totals in memory still count the spend, so the cap holds in this process,
// and the file still holds the reservation, which the next start counts in full: never less than spent,
// unless the usage passed the reservation.
func (l *Ledger) close(r Reservation, spent Nano, u Usage, counted bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	amount, held := l.open[r.ID]
	if !held || amount != r.Amount {
		return fmt.Errorf("budget ledger: reservation %d is not open", r.ID)
	}
	delete(l.open, r.ID)
	l.reserved -= amount
	if counted {
		l.totals.Requests++
	}
	l.totals.InputTokens += u.In
	l.totals.OutputTokens += u.Out
	l.totals.Spent += spent
	t := l.totals
	err := l.db.Update(func(tx *bolt.Tx) error {
		if err := putTotals(tx.Bucket(ledgerBucket), t); err != nil {
			return err
		}
		return tx.Bucket(openBucket).Delete(idKey(r.ID))
	})
	if err != nil {
		return fmt.Errorf("budget ledger: %w", err)
	}
	return nil
}

func putTotals(b *bolt.Bucket, t totals) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return b.Put(totalsKey, raw)
}

func idKey(id uint64) []byte { return binary.BigEndian.AppendUint64(nil, id) }
