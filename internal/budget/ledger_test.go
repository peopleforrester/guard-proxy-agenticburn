// ABOUTME: Tests of the budget ledger: a reservation is capped to what the cap leaves or refused, a
// ABOUTME: settlement replaces it with the reply's usage, and spend and open reservations outlive a restart.
// SPDX-License-Identifier: Apache-2.0
package budget

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// haiku is $0.001 per 1,000 input tokens and $0.005 per 1,000 output tokens.
var haiku = Prices{In: 1_000, Out: 5_000}

func open(t *testing.T, path string, capUSD float64) *Ledger {
	t.Helper()
	limit, err := FromUSD(capUSD)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Open(path, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func storePath(t *testing.T) string { return filepath.Join(t.TempDir(), "budget.db") }

func TestPricesPer1KAreWholeNanoDollarsPerToken(t *testing.T) {
	p, err := PricesPer1K(0.001, 0.005)
	if err != nil || p != haiku {
		t.Fatalf("PricesPer1K(0.001, 0.005) = %+v, %v; want %+v", p, err, haiku)
	}
	if p, err := PricesPer1K(0.000035, 0.00014); err != nil || p != (Prices{In: 35, Out: 140}) {
		t.Fatalf("Nova Micro's prices = %+v, %v", p, err)
	}
	for _, bad := range [][2]float64{{0, 0.005}, {0.001, 0}, {-0.001, 0.005}, {0.0000000001, 0.005}} {
		if _, err := PricesPer1K(bad[0], bad[1]); err == nil {
			t.Errorf("PricesPer1K(%v, %v) was accepted", bad[0], bad[1])
		}
	}
}

func TestAReservationUnderTheCapIsTheCountedInputPlusMaxTokens(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	r, err := l.Reserve(2_000, 1_000, haiku)
	if err != nil {
		t.Fatal(err)
	}
	// 2,000 in at $0.001/1k is $0.002; 1,000 out at $0.005/1k is $0.005.
	if r.MaxTokens != 1_000 || r.Amount != 7_000_000 {
		t.Fatalf("reservation = %+v, want 1,000 max tokens for 7,000,000 nano-dollars", r)
	}
	if s := l.State(); s.Reserved != 7_000_000 || s.Spent != 0 {
		t.Fatalf("state = %+v", s)
	}
}

func TestAReservationIsCappedToWhatTheBudgetLeaves(t *testing.T) {
	l := open(t, storePath(t), 0.01)
	// $0.002 of input leaves $0.008, which buys 1,600 output tokens at $0.005/1k.
	r, err := l.Reserve(2_000, 100_000, haiku)
	if err != nil {
		t.Fatal(err)
	}
	if r.MaxTokens != 1_600 || r.Amount != 10_000_000 {
		t.Fatalf("reservation = %+v, want 1,600 max tokens for the whole $0.01", r)
	}
	// Nothing is left, so the next request is refused whatever it asks for.
	if _, err := l.Reserve(1, 1, haiku); !errors.Is(err, ErrOverCap) {
		t.Fatalf("second reservation: %v, want ErrOverCap", err)
	}
}

func TestARequestWhoseInputAloneWouldPassTheCapIsRefused(t *testing.T) {
	l := open(t, storePath(t), 0.01)
	if _, err := l.Reserve(10_000, 100, haiku); !errors.Is(err, ErrOverCap) {
		t.Fatalf("got %v, want ErrOverCap: 10,000 input tokens are the whole $0.01, leaving no output", err)
	}
	if s := l.State(); s.Reserved != 0 || s.Spent != 0 {
		t.Fatalf("a refused request reserved something: %+v", s)
	}
}

func TestSettlingReplacesTheReservationWithTheReportedUsage(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	r, err := l.Reserve(2_000, 1_000, haiku)
	if err != nil {
		t.Fatal(err)
	}
	spent, over, err := l.Settle(r, Usage{In: 1_990, Out: 120}, haiku)
	if err != nil {
		t.Fatal(err)
	}
	// 1,990 in is $0.00199 and 120 out is $0.0006.
	if spent != 2_590_000 || over {
		t.Fatalf("settled %d (over %v), want 2,590,000 within the reservation", spent, over)
	}
	s := l.State()
	if s.Spent != 2_590_000 || s.Reserved != 0 || s.Requests != 1 || s.InputTokens != 1_990 || s.OutputTokens != 120 {
		t.Fatalf("state = %+v", s)
	}
}

func TestUsageAboveTheReservationIsRecordedAndReported(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	r, _ := l.Reserve(100, 10, haiku)
	spent, over, err := l.Settle(r, Usage{In: 150, Out: 10}, haiku)
	if err != nil {
		t.Fatal(err)
	}
	if !over || spent != 200_000 || l.State().Spent != 200_000 {
		t.Fatalf("spent %d, over %v: the reply's own usage is what was billed", spent, over)
	}
}

func TestReleasingAReservationSpendsNothing(t *testing.T) {
	l := open(t, storePath(t), 0.01)
	r, _ := l.Reserve(2_000, 100_000, haiku)
	if err := l.Release(r); err != nil {
		t.Fatal(err)
	}
	if s := l.State(); s.Spent != 0 || s.Reserved != 0 || s.Requests != 0 {
		t.Fatalf("state = %+v", s)
	}
	if _, err := l.Reserve(2_000, 100, haiku); err != nil {
		t.Fatalf("the released budget is not available again: %v", err)
	}
}

func TestForfeitingCountsTheWholeReservationAsSpent(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	r, _ := l.Reserve(2_000, 1_000, haiku)
	if err := l.Forfeit(r); err != nil {
		t.Fatal(err)
	}
	if s := l.State(); s.Spent != 7_000_000 || s.Reserved != 0 || s.Requests != 1 {
		t.Fatalf("state = %+v", s)
	}
}

func TestAReservationSettlesOnlyOnce(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	r, _ := l.Reserve(100, 10, haiku)
	if _, _, err := l.Settle(r, Usage{In: 100, Out: 10}, haiku); err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.Settle(r, Usage{In: 100, Out: 10}, haiku); err == nil {
		t.Fatal("a second settlement of the same reservation was accepted")
	}
	if err := l.Release(r); err == nil {
		t.Fatal("a settled reservation was released")
	}
}

func TestSettledSpendSurvivesARestart(t *testing.T) {
	path := storePath(t)
	l := open(t, path, 1.00)
	r, _ := l.Reserve(2_000, 1_000, haiku)
	if _, _, err := l.Settle(r, Usage{In: 2_000, Out: 400}, haiku); err != nil {
		t.Fatal(err)
	}
	before := l.State()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	again := open(t, path, 1.00)
	if got := again.State(); got != before {
		t.Fatalf("after a restart the state is %+v, want %+v", got, before)
	}
	if again.Recovered() != 0 {
		t.Fatalf("recovered %d from a clean stop", again.Recovered())
	}
}

func TestAReservationOpenAtAStopCountsInFullAfterARestart(t *testing.T) {
	path := storePath(t)
	l := open(t, path, 0.01)
	if _, err := l.Reserve(2_000, 100_000, haiku); err != nil {
		t.Fatal(err)
	}
	// The process stops with the model call in flight: nobody settles the reservation.
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	again := open(t, path, 0.01)
	s := again.State()
	if s.Spent != 10_000_000 || s.Reserved != 0 {
		t.Fatalf("state = %+v, want the whole $0.01 reservation counted as spent", s)
	}
	if again.Recovered() != 10_000_000 {
		t.Fatalf("recovered %d", again.Recovered())
	}
	if _, err := again.Reserve(1, 1, haiku); !errors.Is(err, ErrOverCap) {
		t.Fatalf("a restart reopened a spent budget: %v", err)
	}
	// The recovery is itself committed: a third start finds the same spend and nothing more to recover.
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	third := open(t, path, 0.01)
	if third.State().Spent != 10_000_000 || third.Recovered() != 0 {
		t.Fatalf("third start: %+v, recovered %d", third.State(), third.Recovered())
	}
}

func TestARaisedCapAppliesToStoredSpend(t *testing.T) {
	path := storePath(t)
	l := open(t, path, 0.01)
	r, _ := l.Reserve(2_000, 100_000, haiku)
	if err := l.Forfeit(r); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	raised := open(t, path, 0.02)
	got, err := raised.Reserve(2_000, 100_000, haiku)
	if err != nil || got.MaxTokens != 1_600 {
		t.Fatalf("reservation under the raised cap = %+v, %v", got, err)
	}
}

func TestAStoreHeldByAnotherProcessIsRefused(t *testing.T) {
	path := storePath(t)
	open(t, path, 1.00)
	if _, err := Open(path, 1_000_000_000); err == nil || !strings.Contains(err.Error(), "held by another process") {
		t.Fatalf("second open: %v", err)
	}
}

func TestAnUnusableStorePathIsRefused(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "missing", "budget.db"), 1_000_000_000); err == nil {
		t.Fatal("a store in a missing directory was opened")
	}
	if _, err := Open(storePath(t), 0); err == nil {
		t.Fatal("a ledger with no cap was opened")
	}
}

func TestBadReservationsAreRefused(t *testing.T) {
	l := open(t, storePath(t), 1.00)
	for _, c := range [][2]int64{{-1, 10}, {10, 0}, {10, -5}} {
		if _, err := l.Reserve(c[0], c[1], haiku); err == nil || errors.Is(err, ErrOverCap) {
			t.Errorf("Reserve(%d, %d) = %v, want an argument error", c[0], c[1], err)
		}
	}
}

// Every call spends the most its reservation allows, from many goroutines at once: spend plus what is
// reserved never passes the cap, and the calls the cap had no room for are refused.
func TestConcurrentWorstCaseCallsNeverPassTheCap(t *testing.T) {
	l := open(t, storePath(t), 0.05)
	limit := l.State().Cap
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused, served := 0, 0
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := l.Reserve(1_000, 1_000, haiku)
			if s := l.State(); s.Spent+s.Reserved > limit {
				t.Errorf("spent %d plus reserved %d passes the cap %d", s.Spent, s.Reserved, limit)
			}
			mu.Lock()
			defer mu.Unlock()
			if errors.Is(err, ErrOverCap) {
				refused++
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			served++
			if _, _, err := l.Settle(r, Usage{In: 1_000, Out: r.MaxTokens}, haiku); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	s := l.State()
	if s.Spent > limit || s.Reserved != 0 {
		t.Fatalf("final state %+v passes the cap %d", s, limit)
	}
	// Uncapped, 40 calls at $0.006 each would spend $0.24 against a $0.05 cap.
	if refused == 0 || served == 0 || served+refused != 40 {
		t.Fatalf("served %d, refused %d", served, refused)
	}
}
