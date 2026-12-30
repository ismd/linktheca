package radar

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// On a processor the judge takes some nine seconds per article.
func TestTakeTurn(t *testing.T) {
	// read works through articles for one turn and returns how many it read.
	read := func(length time.Duration, articles int) (done int, more bool) {
		more, err := takeTurn(length, func() (bool, error) {
			if done == articles {
				return false, nil
			}
			time.Sleep(9 * time.Second)
			done++
			return true, nil
		})
		require.NoError(t, err)
		return done, more
	}

	synctest.Test(t, func(t *testing.T) {
		done, more := read(topicTurn, 5)
		require.Equal(t, 2, done, "topics take turns")
		require.True(t, more)

		done, more = read(draftTurn, 5)
		require.Equal(t, 5, done, "somebody waits for a draft")
		require.False(t, more)

		done, more = read(draftTurn, 100)
		require.Equal(t, 7, done, "but others may wait for theirs, too")
		require.True(t, more)
	})
}
