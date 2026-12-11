package jobs

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/orbiopanel/orbiopanel/apps/api/internal/db/sqlc"
)

func TestBuildVhostsGroupsDomainsPerSite(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	php := "8.4"
	got := buildVhosts([]sqlc.ListVhostRowsRow{
		{SiteID: a, DocRoot: "sites/a.example/public", PhpVersion: &php, Name: "a.example"},
		{SiteID: a, DocRoot: "sites/a.example/public", PhpVersion: &php, Name: "www.a.example"},
		{SiteID: b, DocRoot: "static", Name: "b.example"},
	})
	if len(got) != 2 {
		t.Fatalf("got %d vhosts", len(got))
	}
	if got[0].GetId() != a.String() || got[0].GetPhpVersion() != "8.4" || got[0].GetDocRoot() != "sites/a.example/public" ||
		!slices.Equal(got[0].GetDomains(), []string{"a.example", "www.a.example"}) {
		t.Errorf("first vhost = %v", got[0])
	}
	if got[1].GetId() != b.String() || got[1].GetPhpVersion() != "" || !slices.Equal(got[1].GetDomains(), []string{"b.example"}) {
		t.Errorf("second vhost = %v", got[1])
	}
	if buildVhosts(nil) != nil {
		t.Error("no rows should give no vhosts")
	}
}
