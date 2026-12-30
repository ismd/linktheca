package main

import (
	"testing"

	"github.com/ismd/linktheca/internal/radar/jobs"
	"github.com/stretchr/testify/require"
)

func TestParseArgs(t *testing.T) {
	opts, err := parseArgs(nil)
	require.NoError(t, err)
	require.Equal(t, &options{days: 7}, opts)

	opts, err = parseArgs([]string{"-days", "30", "-dry-run"})
	require.NoError(t, err)
	require.Equal(t, &options{days: 30, dryRun: true}, opts)

	_, err = parseArgs([]string{"-days", "0"})
	require.Error(t, err)
}

func TestJobArgs(t *testing.T) {
	got := jobArgs([]int64{1, 2})
	require.Len(t, got, 2)
	require.Equal(t, jobs.FetchFindingContentArgs{FindingID: 1}, got[0].Args)
	require.Equal(t, jobs.FetchFindingContentArgs{FindingID: 2}, got[1].Args)
}
