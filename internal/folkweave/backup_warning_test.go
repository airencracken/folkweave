// SPDX-License-Identifier: AGPL-3.0-or-later

package folkweave

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/airencracken/comfylib/autobackup"
	"github.com/airencracken/comfylib/autobackup/autobackuptest"
)

// Owners learn that backups have stopped from the page they open first.
// Members never do.
func TestOwnersAreWarnedWhenBackupsStop(t *testing.T) {
	s, a, owner := webFixture(t)
	testMember(t, s, "member")
	owner.signIn(t, "owner")
	member := &testClient{app: a, cookies: map[string]*http.Cookie{}}
	member.signIn(t, "member")
	autobackuptest.CheckWarning(t, autobackuptest.App{
		Name: "folkweave", Front: []string{"/"}, Settings: []string{"/settings", "/admin/metrics"},
		Use: func(r *autobackup.Runner) { a.Backups = r },
		Get: func(isOwner bool, path string) string {
			c := member
			if isOwner {
				c = owner
			}
			return c.request("GET", path, nil, nil).Body.String()
		},
	})
}

func TestSnapshotOverItsLimitSaysSo(t *testing.T) {
	s := testStore(t)
	err := s.Snapshot(t.Context(), filepath.Join(t.TempDir(), "small"), 4096)
	var over *autobackup.LimitError
	if !errors.As(err, &over) || over.Limit != 4096 || over.Need <= 4096 || over.Archive {
		t.Fatal(err)
	}
}
