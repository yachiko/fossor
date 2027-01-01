package git

import (
	"errors"
	"testing"
	"time"
)

func TestKeepConfirmedDefault(t *testing.T) {
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	failure := errors.New("get status: failed")
	confirmed := RepoInfo{Path: "/repo", Branch: "old", DefaultBranch: "trunk", DefaultBranchCheckedAt: older, Ahead: 9, Status: StatusNonDefault}
	// local is a fresh read on branch trunk whose local detection says main.
	local := func(edit func(*RepoInfo)) RepoInfo {
		r := RepoInfo{Path: "/repo", Branch: "trunk", DefaultBranch: "main", Status: StatusNonDefault}
		if edit != nil {
			edit(&r)
		}
		return r
	}
	kept := func(status RepoStatus, edit func(*RepoInfo)) RepoInfo {
		r := local(edit)
		r.DefaultBranch, r.DefaultBranchCheckedAt, r.Status = "trunk", older, status
		return r
	}
	ahead := func(r *RepoInfo) { r.Ahead = 1 }
	behind := func(r *RepoInfo) { r.Behind = 1 }
	diverged := func(r *RepoInfo) { r.Ahead, r.Behind = 1, 1 }
	dirty := func(r *RepoInfo) { r.Changes = 1 }
	onMain := func(r *RepoInfo) { r.Branch, r.Status = "main", StatusUpToDate }
	failed := func(r *RepoInfo) { r.Branch, r.DefaultBranch, r.Status, r.Error = "", "", StatusError, failure }
	reconfirmed := func(r *RepoInfo) { r.DefaultBranch, r.DefaultBranchCheckedAt = "develop", newer }

	for _, tc := range []struct {
		name     string
		fresh    RepoInfo
		previous RepoInfo
		want     RepoInfo
	}{
		{"kept, up to date", local(nil), confirmed, kept(StatusUpToDate, nil)},
		{"kept, ahead", local(ahead), confirmed, kept(StatusAhead, ahead)},
		{"kept, behind", local(behind), confirmed, kept(StatusBehind, behind)},
		{"kept, diverged", local(diverged), confirmed, kept(StatusDiverged, diverged)},
		{"kept, dirty", local(dirty), confirmed, kept(StatusDirty, dirty)},
		{"kept, on the stale default", local(onMain), confirmed, kept(StatusNonDefault, onMain)},
		{"error row stays an error", local(failed), confirmed, kept(StatusError, failed)},
		{"unconfirmed previous", local(nil), RepoInfo{Path: "/repo", DefaultBranch: "trunk"}, local(nil)},
		{"confirmation without a branch", local(nil), RepoInfo{Path: "/repo", DefaultBranchCheckedAt: older}, local(nil)},
		{"no previous row", local(nil), RepoInfo{}, local(nil)},
		{"newer confirmation wins", local(reconfirmed), confirmed, local(reconfirmed)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.fresh.KeepConfirmedDefault(tc.previous); got != tc.want {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}

	stale := confirmed
	stale.DefaultBranchCheckedAt = older.Add(-time.Hour)
	if got := kept(StatusUpToDate, nil).KeepConfirmedDefault(stale); !got.DefaultBranchCheckedAt.Equal(older) {
		t.Errorf("older confirmation replaced a newer one: %+v", got)
	}
}
