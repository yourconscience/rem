package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

type threadTokens struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning"`
}

func (t *threadTokens) add(o threadTokens) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Reasoning += o.Reasoning
}

// atuinThread is the part of an `atuin threads list --style json` item the stats read.
type atuinThread struct {
	Harness      string       `json:"harness"`
	Cwd          string       `json:"cwd"`
	Model        string       `json:"model"`
	MessageCount int64        `json:"message_count"`
	Tokens       threadTokens `json:"tokens"`
}

type threadStat struct {
	Key      string       `json:"key"`
	Threads  int          `json:"threads"`
	Messages int64        `json:"messages"`
	Tokens   threadTokens `json:"tokens"`
}

// cmdThreadsStats sums thread, message and token counts from Atuin Threads by
// harness, model and project (the cwd's last element). Subagent threads count too.
func cmdThreadsStats(args []string) error {
	fs := flag.NewFlagSet("threads-stats", flag.ContinueOnError)
	since := fs.String("since", "30d", "threads active since this many days (30d), a duration (12h) or an RFC 3339 time")
	asJSON := fs.Bool("json", false, "print JSON instead of tables")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	from, err := parseSince(*since, time.Now())
	if err != nil {
		return err
	}
	bin := atuinBinary()
	if bin == "" {
		return fmt.Errorf("atuin not found on PATH (set ATUIN_BIN)")
	}
	cmd := exec.Command(bin, "threads", "list", "--style", "json", "--since", from.UTC().Format(time.RFC3339))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("atuin threads list: %w", err)
	}
	var threads []atuinThread
	if err := json.Unmarshal(out, &threads); err != nil {
		return fmt.Errorf("atuin threads list output: %w", err)
	}

	total := threadStat{Key: "total"}
	for _, t := range threads {
		total.Threads++
		total.Messages += t.MessageCount
		total.Tokens.add(t.Tokens)
	}
	groups := []struct {
		Name  string
		Stats []threadStat
	}{
		{"harness", groupThreads(threads, func(t atuinThread) string { return t.Harness })},
		{"model", groupThreads(threads, func(t atuinThread) string { return t.Model })},
		{"project", groupThreads(threads, func(t atuinThread) string {
			if t.Cwd == "" {
				return ""
			}
			return filepath.Base(t.Cwd)
		})},
	}

	if *asJSON {
		report := map[string]any{"since": from.UTC().Format(time.RFC3339), "total": total}
		for _, g := range groups {
			report["by_"+g.Name] = g.Stats
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	fmt.Printf("%d threads, %d messages since %s (subagent threads included)\n",
		total.Threads, total.Messages, from.Local().Format("2006-01-02 15:04 -0700"))
	for _, g := range groups {
		fmt.Printf("\nby %s\n", g.Name)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, strings.ToUpper(g.Name)+"\tTHREADS\tMESSAGES\tINPUT\tOUTPUT\tCACHE_READ\tCACHE_WRITE\tREASONING")
		for _, s := range append(g.Stats, total) {
			fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", s.Key, s.Threads, s.Messages,
				s.Tokens.Input, s.Tokens.Output, s.Tokens.CacheRead, s.Tokens.CacheWrite, s.Tokens.Reasoning)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	return nil
}

// groupThreads sums threads by key, most threads first; an empty key shows as "(none)".
func groupThreads(threads []atuinThread, key func(atuinThread) string) []threadStat {
	byKey := map[string]*threadStat{}
	for _, t := range threads {
		k := key(t)
		if k == "" {
			k = "(none)"
		}
		s := byKey[k]
		if s == nil {
			s = &threadStat{Key: k}
			byKey[k] = s
		}
		s.Threads++
		s.Messages += t.MessageCount
		s.Tokens.add(t.Tokens)
	}
	out := make([]threadStat, 0, len(byKey))
	for _, s := range byKey {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Threads != out[j].Threads {
			return out[i].Threads > out[j].Threads
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// parseSince reads "30d", a Go duration such as "12h", or an RFC 3339 time.
func parseSince(s string, now time.Time) (time.Time, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if days, err := strconv.Atoi(n); err == nil && days >= 0 {
			return now.AddDate(0, 0, -days), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("--since %q: want a day count (30d), a duration (12h) or an RFC 3339 time", s)
}

// atuinBinary mirrors atuin_binary() in lib/basic_memory.py.
func atuinBinary() string {
	if bin := strings.TrimSpace(os.Getenv("ATUIN_BIN")); bin != "" {
		return bin
	}
	if bin, err := exec.LookPath("atuin"); err == nil {
		return bin
	}
	for _, bin := range []string{"/opt/homebrew/bin/atuin", filepath.Join(homeDir(), ".local", "bin", "atuin")} {
		if _, err := os.Stat(bin); err == nil {
			return bin
		}
	}
	return ""
}
