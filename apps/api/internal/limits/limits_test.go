package limits

import "testing"

func TestLimits(t *testing.T) {
	for _, raw := range []string{"", "{}", "null", "broken", `{"sites":"x"}`} {
		l := Parse([]byte(raw))
		if l.MaxSites() != MaxSites || l.MaxDatabases() != MaxDatabases || l.MaxMailboxes() != MaxMailboxes || l.MaxApps() != DefaultApps || l.Disk() != 0 {
			t.Errorf("%q: %+v", raw, l)
		}
	}
	// 0 is none, and no package goes past the server's maximum.
	l := Parse([]byte(`{"sites":0,"databases":3,"mailboxes":9999,"apps":30,"disk_mb":500}`))
	if l.MaxSites() != 0 || l.MaxDatabases() != 3 || l.MaxMailboxes() != MaxMailboxes || l.MaxApps() != 30 || l.Disk() != 500 {
		t.Errorf("%+v", l)
	}
	if again := Parse(l.JSON()); again.MaxSites() != 0 || again.Disk() != 500 || again.MemoryMB != nil {
		t.Errorf("round trip %+v", again)
	}
	mem := int64(512)
	other := l
	if n := int64(1); true {
		other.Sites = &n
	}
	if !l.SameResources(other) {
		t.Error("a count is not a resource")
	}
	if other.MemoryMB = &mem; l.SameResources(other) {
		t.Error("memory is a resource")
	}
}
