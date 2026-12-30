package radar

// How many of the articles closest to a draft the topic dialog shows. The judge
// reads all of them that are not too far, so it is also how long the author
// waits.
const (
	previewLimit = 10
	// previewFirst is how many are read before the author asks for more.
	previewFirst = 5
)

// visible drops the rows that are to be read only when the author asks for
// more. Those too far to be read cost nothing and stay.
func (d Draft) visible(rows []DraftRow) []DraftRow {
	if d.More {
		return rows
	}

	out, near := make([]DraftRow, 0, len(rows)), 0
	for _, r := range rows {
		if !r.far() {
			if near == previewFirst {
				continue
			}
			near++
		}
		out = append(out, r)
	}

	return out
}

// far reports whether a row is too far from the draft to be read. It would not
// be read for the saved topic either.
func (r DraftRow) far() bool { return r.Score < ReadCutoff }

// unread returns the question the judge has yet to answer about a row, 0 when
// there is none.
func (r DraftRow) unread(d Draft) int64 {
	switch {
	case r.far():
		return 0
	case r.Margin == nil:
		return d.QuestionID
	case d.ExceptID != 0 && r.ExceptMargin == nil && *r.Margin >= -maybeBand:
		return d.ExceptID
	default:
		return 0
	}
}

// standing says where a row would stand with the draft if its line were line.
func (r DraftRow) standing(d Draft, line float32) string {
	switch {
	case r.far():
		return StandingNo
	case r.unread(d) != 0:
		return StandingPending
	case *r.Margin < line-maybeBand:
		return StandingNo
	case r.ExceptMargin != nil && *r.ExceptMargin >= 0:
		return StandingExcepted
	case *r.Margin < line:
		return StandingMaybe
	default:
		return StandingMatch
	}
}
