// ABOUTME: Tests of the CountTokens latency measurement: the percentile it reports, the calls it makes
// ABOUTME: through the hop's own client, and that a failed count ends it.
// SPDX-License-Identifier: Apache-2.0
package hop

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peopleforrester/guard-proxy-agenticburn/internal/hop/hoptest"
)

func TestPercentileIsTheNearestRankOfTheWarmCalls(t *testing.T) {
	var l Latency
	for i := 1; i <= 19; i++ {
		l.Warm = append(l.Warm, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[int]time.Duration{50: 10 * time.Millisecond, 95: 19 * time.Millisecond, 100: 19 * time.Millisecond, 1: time.Millisecond} {
		if got := l.Percentile(p); got != want {
			t.Errorf("p%d of 1..19 ms = %v, want %v", p, got, want)
		}
	}
}

func measureConfig(t *testing.T, fake *hoptest.Fake) Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hop.yaml")
	if err := os.WriteFile(path, []byte(configYAML(fake.URL, filepath.Join(dir, "budget.db"), 1, "")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestMeasureCountCountsTheGivenRequestAsTheBaseModel(t *testing.T) {
	fake := hoptest.New(9_527)
	defer fake.Close()
	var progress bytes.Buffer
	request := []byte(`{"messages":[{"role":"user","content":[{"text":"hi"}]}],"system":[{"text":"A long system prompt."}]}`)
	got, err := MeasureCount(context.Background(), measureConfig(t, fake), testCredentials(), haikuProfile, request, 4, &progress)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseModel != haiku || got.InputTokens != 9_527 || got.Cold <= 0 || len(got.Warm) != 3 {
		t.Fatalf("measurement %+v", got)
	}
	counts := fake.Calls("count-tokens")
	if len(counts) != 4 || len(fake.ModelCalls()) != 0 {
		t.Fatalf("%d counts and %d model calls", len(counts), len(fake.ModelCalls()))
	}
	if converse := counts[0].Body["input"].(map[string]any)["converse"].(map[string]any); converse["system"] == nil {
		t.Fatalf("the request's system prompt was not counted: %v", counts[0].Body)
	}
	if lines := strings.Count(progress.String(), "\n"); lines != 4 || !strings.HasPrefix(progress.String(), "[1/4] cold ") {
		t.Fatalf("progress:\n%s", progress.String())
	}
}

func TestMeasureCountStopsAtTheFirstFailedCount(t *testing.T) {
	fake := hoptest.New(30)
	defer fake.Close()
	fake.CountStatus = 500
	_, err := MeasureCount(context.Background(), measureConfig(t, fake), testCredentials(), haiku, nil, 5, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "call 1 of 5") {
		t.Fatalf("error %v", err)
	}
	if n := len(fake.Calls("count-tokens")); n != 1 {
		t.Fatalf("%d counts after a failure", n)
	}
}
