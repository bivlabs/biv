package core

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

type timedDeltaFile struct {
	*os.File
	syncs []time.Duration
}

func (f *timedDeltaFile) Sync() error {
	start := time.Now()
	err := f.File.Sync()
	f.syncs = append(f.syncs, time.Since(start))
	return err
}

func BenchmarkDeltaDurability(b *testing.B) {
	const count = 2000
	for _, mode := range []string{"paced", "unpaced"} {
		b.Run(mode, func(b *testing.B) {
			j, err := openJournal(filepath.Join(b.TempDir(), "delta.jsonl"))
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() {
				if err := j.close(); err != nil {
					b.Error(err)
				}
			})
			if err := j.append(Event{Kind: "state", Run: &Run{ID: "delta", State: Running}}); err != nil {
				b.Fatal(err)
			}
			var service, delivery []time.Duration
			var elapsed time.Duration
			file := &timedDeltaFile{File: j.file}
			j.log, err = recordlog.Open(file, nil)
			if err != nil {
				b.Fatal(err)
			}
			j.commits = new(CommitFeed)
			timer := time.NewTimer(0)
			defer timer.Stop()
			for b.Loop() {
				base := j.log.Count()
				start := time.Now()
				observed := make(chan []time.Duration, 1)
				go func() {
					var samples []time.Duration
					for seen := base; seen < base+count; {
						marks, wake := j.commits.Drain()
						now := time.Now()
						for through := marks["delta"].Through; seen < through; seen++ {
							due := start.Add(time.Duration(seen-base) * (time.Second / count))
							if mode == "paced" {
								samples = append(samples, now.Sub(due))
							}
						}
						if seen < base+count {
							select {
							case <-wake:
							case <-b.Context().Done():
								return
							}
						}
					}
					observed <- samples
				}()
				for i := range count {
					due := start.Add(time.Duration(i) * (time.Second / count))
					if wait := time.Until(due); mode == "paced" && wait > 0 {
						timer.Reset(wait)
						<-timer.C
					}
					begin := time.Now()
					if err := j.stageDelta("text_delta", "text"); err != nil {
						b.Fatal(err)
					}
					end := time.Now()
					service = append(service, end.Sub(begin))
				}
				if err := j.flush(); err != nil {
					b.Fatal(err)
				}
				delivery = append(delivery, (<-observed)...)
				elapsed += time.Since(start)
			}
			if j.log.Count() != uint64(len(service))+1 {
				b.Fatal("journal count differs from the number of successful appends")
			}
			report := func(name string, samples []time.Duration) {
				slices.Sort(samples)
				for _, p := range []struct {
					percent int
					label   string
				}{{50, "p50"}, {99, "p99"}} {
					d := samples[(len(samples)*p.percent+99)/100-1]
					b.ReportMetric(float64(d)/float64(time.Microsecond), name+"-"+p.label+"-us")
				}
			}
			report("append", service)
			report("sync", file.syncs)
			b.ReportMetric(float64(len(file.syncs))/float64(b.N), "syncs/op")
			if len(delivery) != 0 {
				report("scheduled", delivery)
			}
			b.ReportMetric(float64(len(service))/elapsed.Seconds(), "deltas/s")
		})
	}
}
