package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/stretchr/testify/require"
)

func render(t *testing.T, rows ...scoredFinding) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, renderFindings(&buf, rows, nil))
	return buf.String()
}

func TestRenderFindings(t *testing.T) {
	found := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	out := render(t,
		scoredFinding{ID: 18, Title: new("BlackArch in Docker"), Found: found, HasPage: true, Score: 0.41,
			Margin: new(float32(2)), Standing: "match", Verdict: radar.VerdictRelevant},
		scoredFinding{ID: 7, Title: new("Docker for beginners"), Found: found, Score: 0.25,
			Margin: new(float32(1)), ExceptMargin: new(float32(0)), Standing: "hidden"},
		scoredFinding{ID: 452, Title: nil, Found: found, Score: 0.1},
	)

	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 5)
	require.Regexp(t, `^\s*score\s+judge\s+except\s+standing\s+found\s+id\s+src\s+title$`, lines[0])
	require.Regexp(t, `0\.4100\s+88%\s+–\s+match ✓\s+2026-12-27\s+18\s+page\s+BlackArch in Docker$`, lines[1])
	require.Regexp(t, `0\.2500\s+73%\s+50%\s+hidden\s+2026-12-27\s+7\s+feed\s+Docker for beginners$`, lines[2])
	require.Contains(t, lines[3], "not read below 0.19")
	require.Regexp(t, `0\.1000\s+–\s+–\s+–\s+2026-12-27\s+452\s+feed\s+\(no title\)$`, lines[4])
}

func TestRenderFindings_cutoffAboveEverything(t *testing.T) {
	out := render(t, scoredFinding{ID: 1, Title: new("below"), Score: 0.1}, scoredFinding{ID: 2, Title: new("further"), Score: 0})
	require.Less(t, strings.Index(out, "not read below"), strings.Index(out, "below\n"))
	require.Equal(t, 1, strings.Count(out, "not read below"))
}

func TestRenderFindings_noCutoffWhenEverythingIsClose(t *testing.T) {
	require.NotContains(t, render(t, scoredFinding{ID: 1, Title: new("above"), Score: 0.8}), "not read below")
}

func TestRenderFindings_truncatesLongTitles(t *testing.T) {
	out := render(t, scoredFinding{ID: 1, Title: new(strings.Repeat("я", 200)), Score: 0.5})
	require.Contains(t, out, "…")
	require.NotContains(t, out, strings.Repeat("я", titleWidth))
}

func TestRenderFindings_empty(t *testing.T) {
	require.Contains(t, render(t), "no findings with a vector")
}

func TestRenderTopics(t *testing.T) {
	var buf bytes.Buffer
	renderTopics(&buf, []topicRow{
		{ID: 3, OwnerEmail: "a@example.com", Name: "AI", Line: 1.2, Matches: 12, Maybes: 4, IsActive: true, HasVector: true, Checked: true},
		{ID: 4, OwnerEmail: "a@example.com", Name: "New", IsActive: true},
		{ID: 5, OwnerEmail: "a@example.com", Name: "Paused", HasVector: true},
	})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Regexp(t, `3\s+77%\s+12\s+4\s+AI\s+a@example\.com$`, lines[1])
	require.Regexp(t, `4\s+50%\s+0\s+0\s+New\s+a@example\.com\s+\[no vector yet\]\s+\[reading stored articles\]$`, lines[2])
	require.Regexp(t, `Paused\s+a@example\.com\s+\[inactive\]$`, lines[3])

	buf.Reset()
	renderTopics(&buf, nil)
	require.Contains(t, buf.String(), "no topics")
}

func TestRun_rejectsBadArgsBeforeTouchingTheDatabase(t *testing.T) {
	t.Setenv("LINKTHECA_DB_DSN", "postgres://nobody@127.0.0.1:1/none")

	err := run(context.Background(), []string{"-q", "text", "-limit", "0"}, io.Discard)
	require.ErrorContains(t, err, "limit")
}

func TestRun_requiresDSN(t *testing.T) {
	t.Setenv("LINKTHECA_DB_DSN", "")

	err := run(context.Background(), []string{"-topics"}, io.Discard)
	require.ErrorContains(t, err, "LINKTHECA_DB_DSN")
}

func TestRun_helpPrintsUsageAndSucceeds(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, run(context.Background(), []string{"-h"}, &buf))
	for _, want := range []string{"radar-sim", "-topic", "-subscribed", "-judge", "LINKTHECA_RADAR_MODELS_URL", "From 0.19 on"} {
		require.Contains(t, buf.String(), want)
	}

	_, err := parseArgs([]string{"-h"})
	require.ErrorIs(t, err, flag.ErrHelp)
}

func TestParseArgs(t *testing.T) {
	valid := map[string]options{
		"-q=webauthn passkeys":          {mode: modeQuery, query: "webauthn passkeys", limit: 20},
		"-q=Go -judge -limit=5":         {mode: modeQuery, query: "Go", judge: true, limit: 5},
		"-topic=7 -subscribed -limit=5": {mode: modeTopic, topicID: 7, subscribedOnly: true, limit: 5},
		"-topics":                       {mode: modeListTopics, limit: 20},
	}
	for line, want := range valid {
		got, err := parseArgs(splitFlags(line))
		require.NoError(t, err, line)
		require.Equal(t, &want, got, line)
	}

	invalid := map[string]string{
		"":                    "-q",
		"-q=text -topic=3":    "exactly one",
		"-q=text -limit=0":    "limit",
		"-q=text -subscribed": "-subscribed",
		"-topic=3 -judge":     "-judge",
	}
	for line, want := range invalid {
		_, err := parseArgs(splitFlags(line))
		require.ErrorContains(t, err, want, line)
	}
}

// splitFlags splits a command line before every flag, so values may have
// spaces.
func splitFlags(line string) []string {
	var out []string
	for i, part := range strings.Split(" "+line, " -") {
		if i > 0 {
			out = append(out, "-"+part)
		}
	}
	return out
}
