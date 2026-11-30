//go:build !windows

package audit

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/envelope"
)

// The benchmarks compare the full scan, which is what the writer did before
// the end index, with the index, on two day files of DEVSY_AUDIT_BENCH_MIB MiB
// each (default 100). Run them with a fixed -benchtime=Nx, because each run
// builds the files again, in a temp directory that is removed afterwards.
const benchDay = "2026-11-22"

func benchMiB() int {
	if n, err := strconv.Atoi(os.Getenv("DEVSY_AUDIT_BENCH_MIB")); err == nil && n > 0 {
		return n
	}
	return 100
}

func writeBenchDay(b *testing.B, dir, day string, mib int) {
	b.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(day+fileExt, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode)
	if err != nil {
		b.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	pad := strings.Repeat("x", 250)
	for written, n := 0, 0; written < mib<<20; n++ {
		line := fmt.Sprintf(
			`{"id":"%s-%d","type":"egress.allow_summary","session":"p-bench","data":{"pad":"%s"}}`,
			day,
			n,
			pad,
		)
		if n%200 == 0 {
			line = fmt.Sprintf(
				`{"id":"%s-end-%d","type":"session.end","session":"p-bench-%d"}`,
				day,
				n,
				n,
			)
		}
		_, _ = w.WriteString(line + "\n")
		written += len(line) + 1
	}
	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	// Without this the first timed append pays for flushing the whole file.
	if err := f.Sync(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
}

func benchStore(b *testing.B) *Store {
	b.Helper()
	b.StopTimer()
	dir := filepath.Join(b.TempDir(), "audit")
	if err := os.MkdirAll(dir, dirMode); err != nil {
		b.Fatal(err)
	}
	for _, day := range []string{"2026-11-21", benchDay} {
		writeBenchDay(b, dir, day, benchMiB())
	}
	clock := WithClock(func() time.Time { return time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC) })
	st, err := Open(dir, clock)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	return st
}

// benchEnd ends one new session the way the writer does for a session.end.
func benchEnd(st *Store, indexed bool, n int) error {
	id, session := "bench-end-"+strconv.Itoa(n), "p-bench-new-"+strconv.Itoa(n)
	rec := endRecord(id, session)
	if indexed {
		return st.AppendUniqueEnd(rec, id, session, "2026-11-21")
	}
	e := Event{ID: id, Type: envelope.AuditSessionEnd, Session: session}
	return st.AppendUnique(rec, func(r []byte) bool {
		return bytes.Contains(r, []byte(id)) && matchesEvent(r, e)
	}, "2026-11-21")
}

var benchModes = []struct {
	name    string
	indexed bool
}{{"full_scan", false}, {"indexed", true}}

// reportIndex shows whether the index answered or the full scan did.
func reportIndex(b *testing.B, st *Store) {
	b.Helper()
	stats := st.EndIndexStats()
	b.ReportMetric(float64(stats.Fallbacks), "fallbacks")
	b.ReportMetric(float64(stats.Rebuilds), "rebuilds")
	b.ReportMetric(float64(stats.TailScans), "tail-scans")
}

func BenchmarkEndAppend(b *testing.B) {
	for _, mode := range benchModes {
		b.Run(mode.name, func(b *testing.B) {
			st := benchStore(b)
			var slowest time.Duration
			b.StartTimer()
			for i := range b.N {
				began := time.Now()
				if err := benchEnd(st, mode.indexed, i); err != nil {
					b.Fatal(err)
				}
				slowest = max(slowest, time.Since(began))
			}
			b.ReportMetric(float64(slowest.Milliseconds()), "slowest-end-ms")
			reportIndex(b, st)
		})
	}
}

func BenchmarkEndAppendConcurrent12(b *testing.B) {
	for _, mode := range benchModes {
		b.Run(mode.name, func(b *testing.B) {
			st := benchStore(b)
			var refused atomic.Int64
			var slowest atomic.Int64
			b.StartTimer()
			for i := range b.N {
				var wg sync.WaitGroup
				for g := range 12 {
					wg.Go(func() {
						began := time.Now()
						if err := benchEnd(st, mode.indexed, i*12+g); err != nil {
							refused.Add(1)
						}
						for d := time.Since(began).Nanoseconds(); d > slowest.Load(); {
							if slowest.CompareAndSwap(slowest.Load(), d) {
								break
							}
						}
					})
				}
				wg.Wait()
			}
			b.ReportMetric(float64(refused.Load())/float64(b.N), "refused/op")
			b.ReportMetric(float64(slowest.Load())/1e6, "slowest-end-ms")
			reportIndex(b, st)
		})
	}
}

func BenchmarkEndIndexRebuild(b *testing.B) {
	st := benchStore(b)
	clock := WithClock(func() time.Time { return time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC) })
	b.StartTimer()
	for range b.N {
		if _, err := Open(st.dir, clock); err != nil {
			b.Fatal(err)
		}
	}
}
